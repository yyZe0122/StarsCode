package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (c *Core) WorkspaceGitSummary(ctx context.Context, p localipc.WorkspaceGitSummaryParams) (localipc.WorkspaceGitSummaryResult, error) {
	page, err := workspaceGitQuery(ctx, c, func(ctx context.Context) (localipc.WorkspaceGitSummaryPage, error) {
		return c.readWorkspaceGitSummary(ctx, p.Workspace)
	})
	return localipc.WorkspaceGitSummaryResult{WorkspaceGitSummary: page}, err
}

func (c *Core) readWorkspaceGitSummary(ctx context.Context, path string) (localipc.WorkspaceGitSummaryPage, error) {
	page := localipc.WorkspaceGitSummaryPage{Subrepos: []localipc.GitSubrepo{}}
	if !localipc.ValidGitWorkspace(path) || !localDiffPath(path) || !directDiffDirectories(filepath.Clean(path)) {
		return page, errInvalidWorkspace
	}
	root, info, id, err := resolveWorkspace(path)
	if err != nil || !localDiffPath(root) {
		return page, errInvalidWorkspace
	}
	git, err := c.openDiffGit(ctx, root, id)
	if err != nil {
		return page, err
	}

	// Exclude candidates even if their registration is unsafe. The parent must
	// never account for a child as a directory full of untracked files.
	names, exclude := gitSubrepos(ctx, root, &page.GitSummary)
	if err := git.summary(ctx, root, exclude, &page.GitSummary); err != nil {
		return page, err
	}
	// Leave time inside the original teardown budget to reap the last child
	// and return the parent's statistics when scanning many repositories.
	deadline, _ := ctx.Deadline()
	scan, cancel := context.WithDeadline(ctx, deadline.Add(-200*time.Millisecond))
	defer cancel()
	for _, name := range names {
		if scan.Err() != nil {
			markGitIncomplete(&page.GitSummary, "truncated")
			break
		}
		dir := filepath.Join(root, name)
		childInfo, childID, err := directGitDirectory(dir)
		if err != nil {
			markGitIncomplete(&page.GitSummary, "unreadable")
			continue
		}
		child, err := c.openDiffGit(scan, dir, childID)
		if err != nil {
			markGitIncomplete(&page.GitSummary, "unreadable")
			continue
		}
		if child.commonID == git.commonID {
			continue // Another checkout of the parent is not an independent repository.
		}
		sub := localipc.GitSubrepo{Path: name}
		if child.summary(scan, dir, nil, &sub.GitSummary) != nil || !workspaceMatches(dir, childInfo, childID) {
			markGitIncomplete(&page.GitSummary, "unreadable")
			continue
		}
		page.Subrepos = append(page.Subrepos, sub)
	}
	if !workspaceMatches(path, info, id) {
		return page, errInvalidWorkspace
	}
	return page, nil
}

// Enumerate the filesystem, not Git's untracked list: ignored repositories
// are independent checkouts too. Only the project root is ever enumerated.
func gitSubrepos(ctx context.Context, root string, parent *localipc.GitSummary) (names, exclude []string) {
	size := 0
	complete := visitDiffDir(ctx, root, func(entry os.DirEntry) bool {
		name := entry.Name()
		if !entry.IsDir() || strings.EqualFold(name, ".git") || strings.EqualFold(name, "git~1") || !directDiffEntry(entry) {
			return true
		}
		valid := localipc.ValidGitSubrepo(name)
		if valid {
			found, err := existingEntry(filepath.Join(root, name, ".git"))
			if !found && err == nil {
				return true
			}
			valid = err == nil
		}
		spec := ":(top,exclude,literal)" + name
		size += len(spec) + 3
		if size > 24<<10 { // Bound the argument vector, including on Windows.
			return false
		}
		exclude = append(exclude, spec)
		if !valid {
			markGitIncomplete(parent, "unreadable")
			return true
		}
		names = append(names, name)
		return true
	})
	if !complete {
		// Discovery itself was partial. Only ask for HEAD metadata, never
		// descend into the unchecked remainder of the parent.
		exclude = []string{":(top,exclude,glob)**"}
		markGitIncomplete(parent, "unreadable")
	}
	slices.Sort(names)
	if len(names) > localipc.MaxGitSubrepos {
		names = names[:localipc.MaxGitSubrepos]
		markGitIncomplete(parent, "subrepo_limit")
	}
	return names, exclude
}

func markGitIncomplete(s *localipc.GitSummary, reason string) {
	s.Incomplete = true
	if !slices.Contains(s.IncompleteReasons, reason) {
		s.IncompleteReasons = append(s.IncompleteReasons, reason)
	}
}

// Git may exit successfully after warning that a directory was unreadable.
// Retain just the presence of diagnostics, never their contents.
type gitWarning bool

func (w *gitWarning) Write(p []byte) (int, error) {
	*w = true
	return len(p), nil
}

func (g diffGit) summary(ctx context.Context, root string, exclude []string, s *localipc.GitSummary) error {
	if s.IncompleteReasons == nil {
		s.IncompleteReasons = []string{}
	}
	var warning gitWarning
	args := []string{"status", "--porcelain=v2", "--branch", "--no-ahead-behind", "-z", "--no-renames",
		"--untracked-files=all", "--ignore-submodules=all", "--"}
	raw, err := g.runWithStderr(ctx, root, nil, &warning, append(args, exclude...)...)
	if err != nil && err != errDiffOutputLimit {
		return errGitFailed
	}
	if warning {
		markGitIncomplete(s, "unreadable")
	}
	base, err := parseGitStatus(ctx, root, raw, err == errDiffOutputLimit, s)
	if err != nil {
		return err
	}
	// Tracked entries precede untracked entries. If the tracked list was
	// cut off, do not diff work files whose paths we could not validate.
	if s.UntrackedCount == 0 && slices.Contains(s.IncompleteReasons, "truncated") {
		return nil
	}
	if s.HeadState == "unborn" {
		// No -w: Git knows its empty tree even before the first object is
		// stored, for both SHA-1 and SHA-256 repositories.
		oid, err := g.run(ctx, root, []byte{}, "hash-object", "-t", "tree", "--stdin")
		base = gitLine(oid)
		if err != nil || !objectIDPattern.MatchString(base) {
			return errGitFailed
		}
	}

	// One tree-to-worktree diff includes the index and working copy together.
	// Comparing the two sides of the index separately would double count edits.
	args = []string{"diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv",
		"--no-color", "--ignore-submodules=all", base, "--"}
	raw, err = g.runWithStderr(ctx, root, nil, &warning, append(args, exclude...)...)
	if err != nil && err != errDiffOutputLimit {
		markGitIncomplete(s, "unreadable")
		return nil
	}
	if warning {
		markGitIncomplete(s, "unreadable")
	}
	return parseGitNumstat(ctx, raw, err == errDiffOutputLimit, s)
}

func parseGitStatus(ctx context.Context, root string, raw []byte, truncated bool, s *localipc.GitSummary) (string, error) {
	var oid, head string
	for bytes.HasPrefix(raw, []byte("# ")) {
		record, rest, ok := bytes.Cut(raw, []byte{0})
		if !ok {
			break
		}
		raw = rest
		key, value, _ := strings.Cut(string(record[2:]), " ")
		switch key {
		case "branch.oid":
			oid = value
		case "branch.head":
			head = value
		}
	}
	switch {
	case head == "":
		return "", errGitFailed
	case oid == "(initial)":
		s.HeadState = "unborn"
	case !objectIDPattern.MatchString(oid):
		return "", errGitFailed
	case head == "(detached)":
		s.HeadState, s.ShortSHA = "detached", oid[:12]
	case localipc.ValidGitBranch(head):
		s.HeadState, s.Branch, s.ShortSHA = "branch", head, oid[:12]
	default:
		return "", errGitFailed
	}

	err := gitRecords(ctx, raw, truncated, s, func(record []byte) error {
		name, _, y, fields, err := parseDiffRecord(record)
		if err != nil || name == "" {
			return err
		}
		if fields == nil {
			s.UntrackedCount++
		} else if y == "U" {
			markGitIncomplete(s, "conflicts")
		}
		if err := checkDiffParents(ctx, root, name); err != nil {
			if err == errDiffStale && (y == "." || y == "D" || y == "U") {
				return nil
			}
			return err
		}
		if fields == nil {
			return nil
		}
		info, err := os.Lstat(filepath.Join(root, name))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return errGitFailed
		}
		if diffRedirected(info) {
			return errUnsafeRepository
		}
		return nil
	})
	return oid, err
}

func gitRecords(ctx context.Context, raw []byte, truncated bool, s *localipc.GitSummary, visit func([]byte) error) error {
	if truncated {
		markGitIncomplete(s, "truncated")
	}
	for count := 0; len(raw) != 0; count++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if count == localipc.MaxGitSummaryEntries {
			markGitIncomplete(s, "truncated")
			break
		}
		record, rest, ok := bytes.Cut(raw, []byte{0})
		if !ok {
			if truncated {
				break
			}
			return errGitFailed
		}
		if err := visit(record); err != nil {
			return err
		}
		raw = rest
	}
	return nil
}

func parseGitNumstat(ctx context.Context, raw []byte, truncated bool, s *localipc.GitSummary) error {
	return gitRecords(ctx, raw, truncated, s, func(record []byte) error {
		fields := bytes.SplitN(record, []byte{'\t'}, 3)
		if len(fields) != 3 || !localipc.ValidDiffPath(string(fields[2])) {
			return errGitFailed
		}
		if string(fields[0]) == "-" && string(fields[1]) == "-" {
			markGitIncomplete(s, "binary")
			return nil
		}
		added, err1 := strconv.ParseUint(string(fields[0]), 10, 64)
		deleted, err2 := strconv.ParseUint(string(fields[1]), 10, 64)
		if err1 != nil || err2 != nil || added > localipc.MaxGitLineCount-s.Additions || deleted > localipc.MaxGitLineCount-s.Deletions {
			return errGitFailed
		}
		s.Additions += added
		s.Deletions += deleted
		return nil
	})
}
