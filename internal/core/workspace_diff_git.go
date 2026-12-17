package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
)

type diffGit struct {
	core     *Core
	program  string
	commonID string
}

var errDiffOutputLimit = errors.New("Git output exceeded the workspace diff limit")

// Drain the pipe even when the retained prefix is full. An eventual Git
// failure must not be mistaken for a successful, truncated status.
type diffOutput struct {
	data     []byte
	overflow bool
}

func (w *diffOutput) Write(p []byte) (int, error) {
	n := min(len(p), diffFileLimit-len(w.data))
	w.data = append(w.data, p[:n]...)
	w.overflow = w.overflow || n < len(p)
	return len(p), nil
}

func (g diffGit) run(ctx context.Context, dir string, input []byte, args ...string) ([]byte, error) {
	return g.runWithStderr(ctx, dir, input, io.Discard, args...)
}

func (g diffGit) runWithStderr(ctx context.Context, dir string, input []byte, stderr io.Writer, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := gitCommand(g.program, dir, input, append([]string{
		"-c", "core.excludesFile=" + os.DevNull, "-c", "diff.autoRefreshIndex=false",
		"-c", "status.submoduleSummary=false", "-c", "status.branch=false", "-c", "status.showStash=false",
		"-c", "credential.helper=", "-c", "color.ui=false",
	}, args...)...)
	var out diffOutput
	cmd.Stdout, cmd.Stderr = &out, stderr
	if _, err := g.core.waitGit(ctx, nil, cmd, nil); err != nil {
		return nil, errGitFailed
	}
	if out.overflow {
		return out.data, errDiffOutputLimit
	}
	return out.data, nil
}

// Use only absolute PATH entries. The verified installation directory is
// also the neutral working directory for parsing configuration on stdin.
func findDiffGit(ctx context.Context, root string) (string, error) {
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !localDiffPath(dir) || pathsecurity.Contains(root, dir) {
			continue
		}
		path := filepath.Join(dir, name)
		real, err := pathsecurity.RealPath(path)
		if err != nil || !localDiffPath(real) || pathsecurity.Contains(root, real) || pathsecurity.CheckOutsideGit(filepath.Dir(real)) != nil {
			continue
		}
		info, err := os.Stat(real)
		if err != nil || !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 ||
			runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(real), ".exe") {
			continue
		}
		if runtime.GOOS != "windows" {
			// An absolute argv alone does not prevent an interpreter wrapper.
			f, err := os.Open(real)
			if err != nil {
				continue
			}
			var magic [2]byte
			_, err = io.ReadFull(f, magic[:])
			f.Close()
			if err != nil || string(magic[:]) == "#!" {
				continue
			}
		}
		return real, nil
	}
	return "", errGitUnavailable
}

func (c *Core) openDiffGit(ctx context.Context, root, id string) (diffGit, error) {
	var git diffGit
	entry := filepath.Join(root, ".git")
	info, err := os.Lstat(entry)
	if errors.Is(err, os.ErrNotExist) {
		return git, errNotGitRoot
	}
	if err != nil || diffRedirected(info) {
		return git, errUnsafeRepository
	}
	admin, common := entry, entry
	switch {
	case info.IsDir():
		if _, _, err := directGitDirectory(entry); err != nil {
			return git, errUnsafeRepository
		}
	case info.Mode().IsRegular():
		admin, err = diffRegistrationPath(entry, "gitdir: ")
		if err != nil || !directDiffDirectories(admin) {
			return git, errUnsafeRepository
		}
		common = filepath.Dir(filepath.Dir(admin))
		if !sameWorktreePath(filepath.Dir(admin), filepath.Join(common, "worktrees")) {
			return git, errUnsafeRepository
		}
		back, err := diffRegistrationPath(filepath.Join(admin, "gitdir"), "")
		if err != nil || !sameWorktreePath(back, entry) {
			return git, errUnsafeRepository
		}
		parent, err := diffRegistrationPath(filepath.Join(admin, "commondir"), "")
		if err != nil || !sameWorktreePath(parent, common) {
			return git, errUnsafeRepository
		}
	default:
		return git, errUnsafeRepository
	}

	// Git reads its own config during repository discovery. Verify the
	// administrative paths and config *before* even rev-parse runs there.
	if !safeDiffAdmin(ctx, common, admin) {
		return git, errUnsafeRepository
	}
	program, err := findDiffGit(ctx, root)
	if err != nil {
		return git, err
	}
	git = diffGit{core: c, program: program}
	if !git.safeConfig(ctx, filepath.Join(common, "config"), false) ||
		!git.safeConfig(ctx, filepath.Join(admin, "config.worktree"), true) {
		return git, errUnsafeRepository
	}
	checkout, err := inspectGitCheckout(ctx, root, git.run)
	if errors.Is(err, errGitFailed) {
		return git, errNotGitRoot
	}
	if err != nil || checkout.repoID != id || !sameWorktreePath(checkout.gitDir, admin) || !sameWorktreePath(checkout.commonDir, common) {
		return git, errUnsafeRepository
	}
	git.commonID = checkout.commonID
	return git, nil
}

func diffRegistrationPath(file, prefix string) (string, error) {
	info, err := os.Lstat(file)
	if err != nil || diffRedirected(info) || !info.Mode().IsRegular() || info.Size() >= 1<<16 {
		return "", errUnsafeRepository
	}
	line, err := readGitFile(file)
	path, ok := strings.CutPrefix(line, prefix)
	path = filepath.FromSlash(path)
	if err != nil || !ok || path == "" || !utf8.ValidString(path) || filepath.Clean(path) != path {
		return "", errUnsafeRepository
	}
	if !filepath.IsAbs(path) {
		if filepath.VolumeName(path) != "" || os.IsPathSeparator(path[0]) {
			return "", errUnsafeRepository
		}
		path = filepath.Join(filepath.Dir(file), path)
	}
	if !localDiffPath(path) {
		return "", errUnsafeRepository
	}
	return path, nil
}

func directDiffDirectories(path string) bool {
	volume := filepath.VolumeName(path)
	dir := volume + string(filepath.Separator)
	for part := range strings.SplitSeq(path[len(dir):], string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil || diffRedirected(info) || !info.IsDir() {
			return false
		}
	}
	return true
}

func safeDiffAdmin(ctx context.Context, common, admin string) bool {
	if exists, err := existingEntry(filepath.Join(common, "commondir")); err != nil || exists {
		return false
	}
	// A linked checkout shares the object store and most refs, but has
	// its own HEAD, index and per-worktree refs.
	dirs := []string{common}
	if admin != common {
		dirs = append(dirs, admin)
	}
	for _, dir := range dirs {
		// Check parents before inspecting any fixed path below them.
		for _, name := range []string{"objects", "objects/info", "objects/pack", "refs", "refs/heads", "reftable", "logs", "logs/refs", "info"} {
			if ctx.Err() != nil {
				return false
			}
			path := filepath.Join(dir, name)
			info, err := os.Lstat(path)
			required := dir == common && (name == "objects" || name == "refs")
			if errors.Is(err, os.ErrNotExist) && !required {
				continue
			}
			if err != nil || diffRedirected(info) || !info.IsDir() {
				return false
			}
			switch name {
			case "objects":
				if !safeDiffObjects(ctx, path) {
					return false
				}
			case "objects/info", "objects/pack", "refs", "reftable", "logs/refs":
				if !safeDiffStore(ctx, path, 0) {
					return false
				}
			}
		}
		for _, name := range []string{"objects/info/alternates", "objects/info/http-alternates"} {
			if exists, err := existingEntry(filepath.Join(dir, name)); err != nil || exists {
				return false
			}
		}
		for _, name := range []string{"HEAD", "index", "packed-refs", "shallow", "logs/HEAD", "info/attributes",
			"info/exclude", "info/grafts", "info/refs", "info/sparse-checkout", "objects/loose-object-idx", "objects/info/commit-graph"} {
			info, err := os.Lstat(filepath.Join(dir, name))
			if errors.Is(err, os.ErrNotExist) && (dir != admin || name != "HEAD") {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || diffRedirected(info) {
				return false
			}
		}
		if !visitDiffDir(ctx, dir, safeDiffRootEntry) {
			return false
		}
	}
	return true
}

// Only root refs and split indexes need enumeration here. Do not descend
// into unrelated administrative directories (hooks, modules, other worktrees).
func safeDiffRootEntry(entry os.DirEntry) bool {
	name := strings.ToLower(entry.Name())
	rootRef := strings.HasSuffix(name, "_head") || name == "auto_merge" || name == "bisect_expected_rev" ||
		name == "merge_autostash" || name == "notes_merge_partial" || name == "notes_merge_ref"
	if rootRef || strings.HasPrefix(name, "sharedindex.") || objectIDPattern.MatchString(name) {
		return entry.Type().IsRegular() && directDiffEntry(entry)
	}
	return true
}

// Only the two-hex-digit directories contain loose objects. The pack and
// info stores are checked separately, including their incremental indexes.
func safeDiffObjects(ctx context.Context, dir string) bool {
	return visitDiffDir(ctx, dir, func(entry os.DirEntry) bool {
		if !directDiffEntry(entry) {
			return false
		}
		name := entry.Name()
		if len(name) != 2 || strings.Trim(name, "0123456789abcdefABCDEF") != "" {
			return true
		}
		return entry.IsDir() && visitDiffDir(ctx, filepath.Join(dir, name), func(object os.DirEntry) bool {
			return object.Type().IsRegular() && directDiffEntry(object)
		})
	})
}

// Check each component before descent, including split commit graphs,
// pack indexes and arbitrarily named ref namespaces.
func safeDiffStore(ctx context.Context, dir string, depth int) bool {
	// Bound the number of open directories and retained batches on a deep ref.
	if depth >= 64 {
		return false
	}
	return visitDiffDir(ctx, dir, func(entry os.DirEntry) bool {
		if !directDiffEntry(entry) {
			return false
		}
		if entry.IsDir() {
			return safeDiffStore(ctx, filepath.Join(dir, entry.Name()), depth+1)
		}
		return entry.Type().IsRegular()
	})
}

func directDiffEntry(entry os.DirEntry) bool {
	if runtime.GOOS != "windows" {
		return entry.Type()&os.ModeSymlink == 0
	}
	// Windows ReadDir already has the attributes, including reparse points
	// whose mode alone may look like a regular file or directory.
	info, err := entry.Info()
	return err == nil && !diffRedirected(info)
}

func visitDiffDir(ctx context.Context, dir string, visit func(os.DirEntry) bool) bool {
	if ctx.Err() != nil {
		return false
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	for ctx.Err() == nil {
		entries, err := f.ReadDir(64)
		if err != nil && err != io.EOF {
			return false
		}
		for _, entry := range entries {
			if !visit(entry) {
				return false
			}
		}
		if err == io.EOF {
			return true
		}
	}
	return false
}

func (g diffGit) safeConfig(ctx context.Context, file string, optional bool) bool {
	info, err := os.Lstat(file)
	if optional && errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || !info.Mode().IsRegular() || diffRedirected(info) || info.Size() > diffFileLimit {
		return false
	}
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !singleLinkWorkflowFile(f, opened) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(f, diffFileLimit+1))
	if err != nil || len(data) > diffFileLimit || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	names, err := g.run(ctx, filepath.Dir(g.program), data, "config", "--file", "-", "--no-includes", "--name-only", "-z", "--list")
	if err != nil {
		return false
	}
	for len(names) > 0 {
		raw, rest, ok := bytes.Cut(names, []byte{0})
		key := strings.ToLower(string(raw))
		if !ok || key == "" || strings.HasPrefix(key, "include.") || strings.HasPrefix(key, "includeif.") ||
			strings.HasPrefix(key, "filter.") || key == "core.worktree" || key == "diff.orderfile" || key == "core.alternaterefscommand" {
			return false
		}
		names = rest
	}
	return true
}
