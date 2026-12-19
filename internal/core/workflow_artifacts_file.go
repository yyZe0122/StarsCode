package core

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// bindTaskWorkspace verified Git ownership before dispatch. Reopen only that
// directory, checking its recorded identity again at publication time.
func (c *Core) workflowArtifactRoot(ctx context.Context, s *treeState, taskID, name string) (*os.Root, error) {
	config, err := pathsecurity.RealPath(c.configDir)
	if err != nil {
		return nil, workflow.ErrInvalid
	}
	node, ok := s.nodes[taskID]
	if !ok {
		return nil, workflow.ErrInvalid
	}
	path, expected := s.workspace, s.workspaceID
	if node.worktreeOwner != "" {
		owner := s.nodes[node.worktreeOwner]
		key := worktreeKey(s.workflow.TreeID, node.worktreeOwner)
		if c.ephemeral || owner.retained.AdmissionSeq == 0 || owner.retained.Key != key || owner.worktree.Key != key {
			return nil, workflow.ErrInvalid
		}
		path, expected = filepath.Join(config, "platform", "v2", "worktrees", key), owner.retained.DirectoryID
	}
	real, info, id, err := gitDirectory(path)
	if err != nil || id != expected || node.worktreeOwner != "" && !sameWorktreePath(path, real) {
		return nil, workflow.ErrInvalid
	}
	if node.worktreeOwner == "" && pathsecurity.Contains(config, filepath.Join(real, name)) {
		// Only the exact registered checkout may act as an artifact root
		// under config. A matching prefix or a nested workspace is unsafe.
		m, err := c.ResolveRootWorktree(ctx, c.rootIDForWorkspace(real))
		if err != nil || m.DirectoryID != id || !sameWorktreePath(m.Directory, real) || !sameWorktreePath(path, real) {
			return nil, workflow.ErrInvalid
		}
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		return nil, workflow.ErrInvalid
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, workflow.ErrInvalid
	}
	return root, nil
}

func (c *Core) workflowArtifactFile(ctx context.Context, s *treeState, taskID, name string, limit int) (string, error) {
	if !filepath.IsLocal(name) || strings.TrimSpace(name) == "" || os.IsPathSeparator(name[len(name)-1]) {
		return "", workflow.ErrInvalid
	}
	for part := range strings.SplitSeq(filepath.FromSlash(name), string(filepath.Separator)) {
		if part == "." {
			continue
		}
		if part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, ".starscode") ||
			runtime.GOOS == "windows" && (strings.ContainsRune(part, ':') || strings.TrimRight(part, ". ") != part) {
			return "", workflow.ErrInvalid
		}
	}
	name = filepath.Clean(name)
	root, err := c.workflowArtifactRoot(ctx, s, taskID, name)
	if err != nil {
		return "", err
	}
	defer root.Close()
	// os.Root confines the open, but even links pointing back inside are
	// forbidden. Walk the original components before resolving aliases.
	var rel string
	for part := range strings.SplitSeq(name, string(filepath.Separator)) {
		rel = filepath.Join(rel, part)
		if rel != name {
			if info, err := root.Lstat(rel); err != nil || !info.IsDir() {
				return "", workflow.ErrInvalid
			}
		}
	}
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() > int64(limit) {
		return "", workflow.ErrInvalid
	}
	full := filepath.Join(root.Name(), name)
	real, err := pathsecurity.RealPath(full)
	if err != nil || !sameWorktreePath(real, full) {
		return "", workflow.ErrInvalid
	}
	if err := pathsecurity.CheckOutsideGit(filepath.Dir(real)); err != nil && !errors.Is(err, pathsecurity.ErrGitWorkingTree) {
		return "", workflow.ErrInvalid
	}
	file, err := root.Open(name)
	if err != nil {
		return "", workflow.ErrInvalid
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) || !singleLinkWorkflowFile(file, info) {
		return "", workflow.ErrInvalid
	}
	body, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(body) > limit {
		return "", workflow.ErrInvalid
	}
	return string(body), nil
}
