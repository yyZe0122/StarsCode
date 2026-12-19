package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

const (
	errNotGitRoot       = localipc.CommandError("not_git_root")
	errUnsafeRepository = localipc.CommandError("unsafe_repository")
	errGitUnavailable   = localipc.CommandError("git_unavailable")
	errGitFailed        = localipc.CommandError("git_failed")
	errDiffStale        = localipc.CommandError("diff_stale")
	diffFileLimit       = 8 << 20
	diffPageLimit       = min(512, localipc.MaxDiffEntries)
)

// WorkspaceDiff does not acquire an Engine, a session or a task workspace.
func (c *Core) WorkspaceDiff(ctx context.Context, p localipc.WorkspaceDiffParams) (localipc.WorkspaceDiffResult, error) {
	page, err := workspaceGitQuery(ctx, c, func(ctx context.Context) (localipc.WorkspaceDiffPage, error) {
		return c.readWorkspaceDiff(ctx, p)
	})
	return localipc.WorkspaceDiffResult{WorkspaceDiff: page}, err
}

// Each read, including all nested Git probes, shares one shutdown and timeout budget.
func workspaceGitQuery[T any](ctx context.Context, c *Core, read func(context.Context) (T, error)) (T, error) {
	var result T
	if c.ephemeral {
		return result, localipc.CommandError("unsupported_command")
	}
	if !c.beginActivity() {
		return result, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(c.life, cancel)
	defer stop()
	// waitGit also attaches the live Core shutdown cutoff. A timed-out
	// query must not start a fresh wait budget when killing a probe.
	deadline, _ := ctx.Deadline()
	ctx = proctree.WithTeardownDeadline(ctx, deadline)

	page, err := read(ctx)
	if c.life.Err() != nil {
		return result, errClosing
	}
	if ctx.Err() == context.DeadlineExceeded {
		return result, localipc.CommandError("deadline_exceeded")
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err != nil {
		return result, err
	}
	return page, nil
}

func (c *Core) readWorkspaceDiff(ctx context.Context, p localipc.WorkspaceDiffParams) (localipc.WorkspaceDiffPage, error) {
	page := localipc.WorkspaceDiffPage{Staged: []localipc.DiffEntry{}, Unstaged: []localipc.DiffEntry{}, Untracked: []string{}}
	if !localDiffPath(p.Workspace) || runtime.GOOS == "windows" && !directDiffDirectories(filepath.Clean(p.Workspace)) {
		return page, errInvalidWorkspace
	}
	root, info, id, err := resolveWorkspace(p.Workspace)
	if err != nil || !localDiffPath(root) {
		return page, errInvalidWorkspace
	}
	git, err := c.openDiffGit(ctx, root, id)
	if err != nil {
		return page, err
	}
	status, err := git.run(ctx, root, nil, "status", "--porcelain=v2", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=all")
	if err != nil && err != errDiffOutputLimit {
		return page, errGitFailed
	}
	page.Truncated = err == errDiffOutputLimit
	target, err := listDiffEntries(ctx, status, root, id, p.EntryID, &page)
	if err != nil {
		return page, err
	}
	if p.EntryID != "" {
		if target.path == "" {
			return page, errDiffStale
		}
		preview, err := git.preview(ctx, root, target)
		if err != nil {
			return page, err
		}
		preview.EntryID = p.EntryID
		page.Preview = &preview
	}
	if !workspaceMatches(p.Workspace, info, id) {
		return page, errInvalidWorkspace
	}
	return page, nil
}

type diffTarget struct {
	path    string
	staged  bool
	deleted bool
	oids    []string
}

// Both workspace Git queries use porcelain v2 with renames disabled.
// An empty name skips Git's directory record for a nested checkout.
func parseDiffRecord(record []byte) (name, x, y string, fields []string, err error) {
	switch {
	case bytes.HasPrefix(record, []byte("? ")):
		name = string(record[2:])
		if strings.HasSuffix(name, "/") {
			return "", "", "", nil, nil
		}
	case bytes.HasPrefix(record, []byte("u ")):
		fields = strings.SplitN(string(record), " ", 11)
		if len(fields) != 11 {
			return "", "", "", nil, errGitFailed
		}
		name, y = fields[10], "U"
	case bytes.HasPrefix(record, []byte("1 ")):
		fields = strings.SplitN(string(record), " ", 9)
		if len(fields) != 9 || len(fields[1]) != 2 || fields[1] == ".." ||
			!objectIDPattern.MatchString(fields[6]) || !objectIDPattern.MatchString(fields[7]) || len(fields[6]) != len(fields[7]) {
			return "", "", "", nil, errGitFailed
		}
		x, y, name = fields[1][:1], fields[1][1:], fields[8]
		if !strings.Contains(".AMDT", x) || !strings.Contains(".AMDT", y) {
			return "", "", "", nil, errGitFailed
		}
	default:
		return "", "", "", nil, errGitFailed
	}
	if !localipc.ValidDiffPath(name) {
		return "", "", "", nil, errUnsafeRepository
	}
	return name, x, y, fields, nil
}

// A porcelain record contributes zero, one or two rows. Keep both sides of
// a mixed record together even at the item, path or command output limit.
func listDiffEntries(ctx context.Context, raw []byte, root, workspaceID, wanted string, page *localipc.WorkspaceDiffPage) (diffTarget, error) {
	var selected diffTarget
	var pathBytes int
	for len(raw) > 0 {
		record, rest, complete := bytes.Cut(raw, []byte{0})
		if !complete {
			if page.Truncated {
				break
			}
			return selected, errGitFailed
		}
		raw = rest
		name, x, y, fields, err := parseDiffRecord(record)
		if err != nil {
			return selected, err
		}
		if name == "" {
			continue
		}
		count := 1
		if x != "" && x != "." && y != "." {
			count++
		}
		pathBytes += count * len(name)
		if pathBytes > localipc.MaxDiffPathBytes || len(page.Staged)+len(page.Unstaged)+len(page.Untracked)+count > diffPageLimit {
			page.Truncated = true
			break
		}
		// Staged-only entries, deletions and conflicts require no work file.
		missingOK := y == "." || y == "D" || y == "U"
		if err := checkDiffParents(ctx, root, name); err != nil && !(missingOK && err == errDiffStale) {
			return selected, err
		}
		if fields == nil {
			page.Untracked = append(page.Untracked, name)
			continue
		}
		if y == "U" {
			page.Unstaged = append(page.Unstaged, localipc.DiffEntry{Path: name, Status: y})
			continue
		}
		for side, status := range []string{x, y} {
			if status == "." {
				continue
			}
			group, entries := "staged", &page.Staged
			if side == 1 {
				group, entries = "unstaged", &page.Unstaged
			}
			entry := localipc.DiffEntry{Path: name, Status: status}
			if status != "T" && fields[2] == "N..." && diffBlobMode(fields[3+side]) && diffBlobMode(fields[4+side]) {
				sum := sha256.Sum256([]byte(workspaceID + "\x00" + group + "\x00" + string(record)))
				entry.EntryID = fmt.Sprintf("%x", sum)
				if entry.EntryID == wanted {
					if selected.path != "" {
						return selected, errDiffStale
					}
					selected = diffTarget{path: name, staged: side == 0, deleted: status == "D", oids: fields[6+side : 8]}
				}
			}
			*entries = append(*entries, entry)
		}
	}
	return selected, nil
}

func diffBlobMode(mode string) bool {
	return mode == "000000" || mode == "100644" || mode == "100755"
}

func (g diffGit) preview(ctx context.Context, root string, target diffTarget) (localipc.DiffPreview, error) {
	var v localipc.DiffPreview
	large, err := g.largeBlob(ctx, root, target.oids)
	if err != nil {
		return v, err
	}
	if !large && !target.staged {
		size, err := diffWorkFile(ctx, root, target)
		if err != nil {
			return v, err
		}
		large = size > diffFileLimit
	}
	if large {
		v.Kind = "too_large"
		return v, nil
	}

	args := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-color",
		"--no-renames", "--ignore-submodules=all", "--ita-invisible-in-index"}
	if target.staged {
		// With an unborn HEAD, --cached compares the index to the empty tree.
		args = append(args, "--cached")
	}
	stats, err := g.run(ctx, root, nil, append(args, "--numstat", "-z", "--", target.path)...)
	if err != nil {
		return v, errGitFailed
	}
	counts := bytes.SplitN(stats, []byte{'\t'}, 3)
	if len(counts) != 3 || string(counts[2]) != target.path+"\x00" {
		return v, errDiffStale
	}
	if string(counts[0]) == "-" && string(counts[1]) == "-" {
		v.Kind = "binary"
		return v, nil
	}
	for _, n := range counts[:2] {
		if _, err := strconv.ParseUint(string(n), 10, 64); err != nil {
			return v, errGitFailed
		}
	}
	patch, err := g.run(ctx, root, nil, append(args, "-U3", "--src-prefix=a/", "--dst-prefix=b/", "--", target.path)...)
	if err != nil && err != errDiffOutputLimit {
		return v, errGitFailed
	}
	switch {
	case err == errDiffOutputLimit || len(patch) > localipc.MaxDiffTextBytes:
		v.Kind = "too_large"
	case bytes.IndexByte(patch, 0) >= 0 || !utf8.Valid(patch):
		v.Kind = "binary"
	default:
		v.Kind = "metadata"
		if start := bytes.Index(patch, []byte("\n@@ ")); start >= 0 {
			v.Kind, v.Text = "text", string(patch[start+1:])
		}
	}
	return v, nil
}

// Read sizes only. The full OIDs come from this query's status, never the IPC caller.
func (g diffGit) largeBlob(ctx context.Context, root string, oids []string) (bool, error) {
	var names []string
	for _, oid := range oids {
		if strings.Trim(oid, "0") != "" {
			names = append(names, oid)
		}
	}
	if len(names) == 0 {
		return false, nil
	}
	raw, err := g.run(ctx, root, []byte(strings.Join(names, "\n")+"\n"), "cat-file", "--batch-check")
	if err != nil {
		return false, errGitFailed
	}
	large := false
	for _, oid := range names {
		line, rest, ok := bytes.Cut(raw, []byte{'\n'})
		size, match := strings.CutPrefix(string(line), oid+" blob ")
		n, err := strconv.ParseUint(size, 10, 64)
		if !ok || !match || err != nil {
			return false, errGitFailed
		}
		large = large || n > diffFileLimit
		raw = rest
	}
	if len(raw) != 0 {
		return false, errGitFailed
	}
	return large, nil
}

// A regular file replacing a directory makes the old descendants absent.
// Stop at that component instead of relying on OS-specific ENOTDIR errors.
func checkDiffParents(ctx context.Context, root, name string) error {
	path := root
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		part, rest, more := strings.Cut(name, "/")
		if !more {
			return nil
		}
		name = rest
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return errDiffStale
		}
		if err != nil {
			return errGitFailed
		}
		if diffRedirected(info) {
			return errUnsafeRepository
		}
		if info.Mode().IsRegular() {
			return errDiffStale
		}
		if !info.IsDir() || !diffPlainDirectory(path) {
			return errUnsafeRepository
		}
	}
}

func diffPlainDirectory(path string) bool {
	nested, err := existingEntry(filepath.Join(path, ".git"))
	return err == nil && !nested
}

func diffWorkFile(ctx context.Context, root string, target diffTarget) (int64, error) {
	if err := checkDiffParents(ctx, root, target.path); err != nil {
		if target.deleted && err == errDiffStale {
			return 0, nil
		}
		return 0, err
	}
	path := filepath.Join(root, target.path)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if target.deleted {
			return 0, nil
		}
		return 0, errDiffStale
	}
	if err != nil {
		return 0, errGitFailed
	}
	if diffRedirected(info) {
		return 0, errUnsafeRepository
	}
	if target.deleted && info.IsDir() && diffPlainDirectory(path) {
		return 0, nil
	}
	if !info.Mode().IsRegular() {
		return 0, errUnsafeRepository
	}
	if target.deleted {
		return 0, errDiffStale
	}
	return info.Size(), nil
}
