package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func rootWorktreeDirectory(path, id string) error {
	if _, actual, err := directGitDirectory(path); err != nil || actual != id {
		return errors.Join(ErrRootWorktreeIdentity, err)
	}
	return nil
}

// Keep the actual process outcome on mutations. A failed query and an
// unconfirmed Git writer cannot share the same rollback policy.
func runRootWorktreeGit(ctx context.Context, git diffGit, m session.RootWorktree, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := gitCommand(git.program, m.ProjectRoot, nil, append([]string{
		"--git-dir=" + m.CommonDir, "--work-tree=" + m.ProjectRoot,
		"-c", "credential.helper=", "-c", "core.excludesFile=" + os.DevNull, "worktree",
	}, args...)...)
	if hook := git.core.worktreeTests.command; hook != nil {
		hook(cmd)
	}
	_, err := git.core.waitGit(ctx, nil, cmd, nil)
	return err
}

func (c *Core) addRootWorktree(ctx context.Context, git diffGit, m session.RootWorktree) (session.RootWorktree, error) {
	var empty session.RootWorktree
	admin := filepath.Dir(m.RegistrationDir)
	if _, _, err := directGitDirectory(admin); err != nil && !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	if exists, err := existingEntry(m.RegistrationDir); err != nil || exists {
		return empty, errors.Join(errors.New("worktree registration is already occupied or inaccessible"), err)
	}
	if err := rootWorktreeDirectory(m.ProjectRoot, m.ProjectID); err != nil {
		return empty, err
	}
	if err := rootWorktreeDirectory(m.CommonDir, m.CommonID); err != nil {
		return empty, err
	}
	root := filepath.Dir(m.Directory)
	if err := os.MkdirAll(root, 0700); err != nil {
		return empty, err
	}
	if _, _, err := directGitDirectory(root); err != nil {
		return empty, err
	}
	// Git would accept a pre-existing empty directory. Reserve it ourselves.
	if err := os.Mkdir(m.Directory, 0700); err != nil {
		return empty, err
	}
	var err error
	_, m.DirectoryID, err = directGitDirectory(m.Directory)
	if err != nil {
		return empty, err
	}
	// openDiffGit rejected includes and filter.* before repository discovery.
	err = runRootWorktreeGit(ctx, git, m, "add", "-b", m.Branch, "--", m.Directory, m.BaseOID)
	if err != nil {
		// Never recursively remove an unconfirmed checkout or delete a branch.
		var exit *exec.ExitError
		if errors.As(err, &exit) && !errors.Is(err, errGitWritersUnconfirmed) && rootWorktreeDirectory(m.Directory, m.DirectoryID) == nil {
			_ = os.Remove(m.Directory) // only succeeds for an empty reservation
		}
		return empty, fmt.Errorf("Git could not confirm creation of %s in %s: %w", m.Branch, m.Directory, err)
	}
	_, m.RegistrationID, err = directGitDirectory(m.RegistrationDir)
	if err == nil {
		var oid string
		_, oid, err = c.verifyRootWorktree(ctx, m)
		if err == nil && oid != m.BaseOID {
			err = errors.New("checkout HEAD does not match the selected base commit")
		}
	}
	if err != nil {
		return empty, fmt.Errorf("created worktree %s preserved, verification failed: %w", m.Directory, err)
	}
	return m, nil
}

// Check both handles and the two Git links. A valid linked checkout of the
// same repository is insufficient if it belongs to a different registration.
func (c *Core) verifyRootWorktree(ctx context.Context, m session.RootWorktree) (diffGit, string, error) {
	var empty diffGit
	if m.Status != session.RootWorktreeActive {
		return empty, "", ErrRootWorktreeCleaned
	}
	root, err := c.worktreeRoot()
	if err != nil || !sameWorktreePath(m.Directory, filepath.Join(root, m.DirectoryName())) ||
		pathsecurity.CheckOutsideGit(filepath.Dir(m.ProjectRoot)) != nil {
		return empty, "", errors.Join(ErrRootWorktreeIdentity, err)
	}
	for _, dir := range []struct{ path, id string }{
		{m.ProjectRoot, m.ProjectID}, {m.CommonDir, m.CommonID},
		{m.Directory, m.DirectoryID}, {m.RegistrationDir, m.RegistrationID},
	} {
		if err := rootWorktreeDirectory(dir.path, dir.id); err != nil {
			return empty, "", err
		}
	}
	admin, err := diffRegistrationPath(filepath.Join(m.Directory, ".git"), "gitdir: ")
	if err != nil || !sameWorktreePath(admin, m.RegistrationDir) {
		return empty, "", errors.Join(ErrRootWorktreeIdentity, err)
	}
	git, err := c.openDiffGit(ctx, m.Directory, m.DirectoryID)
	if err != nil || git.commonID != m.CommonID {
		return empty, "", errors.Join(ErrRootWorktreeIdentity, err)
	}
	head, err := git.run(ctx, m.Directory, nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || gitLine(head) != "refs/heads/"+m.Branch {
		return empty, "", errors.Join(errors.New("root worktree is no longer on its registered branch"), err)
	}
	oid, err := git.run(ctx, m.Directory, nil, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || !objectIDPattern.MatchString(gitLine(oid)) {
		return empty, "", errors.Join(ErrRootWorktreeIdentity, err)
	}
	return git, gitLine(oid), nil
}

// ResolveRootWorktree is the live entry point. Use Directory as an ordinary
// root workspace, never as a task isolation binding or a fallback project.
func (c *Core) ResolveRootWorktree(ctx context.Context, id string) (session.RootWorktree, error) {
	m, err := c.RootWorktrees().Load(id)
	if err != nil {
		return session.RootWorktree{}, err
	}
	if _, _, err := c.verifyRootWorktree(ctx, m); err != nil {
		return session.RootWorktree{}, err
	}
	return m, nil
}

// An empty receipt requires the usual live workspace checks. A cleaned
// receipt authorizes only deletion of private data bound to DirectoryID.
// Never trust a replacement at either removed path.
func (c *Core) cleanedRootForDelete(path string) (session.RootWorktree, error) {
	var empty session.RootWorktree
	id := c.rootIDForWorkspace(path)
	if id == "" {
		return empty, nil
	}
	m, err := c.RootWorktrees().Load(id)
	if err != nil {
		return empty, errors.Join(ErrRootWorktreeIdentity, err)
	}
	if m.Status != session.RootWorktreeCleaned {
		return empty, nil
	}
	if !sameWorktreePath(m.Directory, path) {
		return empty, ErrRootWorktreeIdentity
	}
	for _, removed := range []string{m.Directory, m.RegistrationDir} {
		if exists, err := existingEntry(removed); err != nil || exists {
			return empty, errors.Join(ErrRootWorktreeIdentity, err)
		}
	}
	if err := rootWorktreeDirectory(m.ProjectRoot, m.ProjectID); err != nil {
		return empty, err
	}
	if err := rootWorktreeDirectory(m.CommonDir, m.CommonID); err != nil {
		return empty, err
	}
	return m, nil
}

func (c *Core) ComputeRootWorktreeDiff(ctx context.Context, id string, q CheckpointDiffQuery) (CheckpointDiff, error) {
	m, err := c.ResolveRootWorktree(ctx, id)
	if err != nil {
		return CheckpointDiff{}, err
	}
	return c.ComputeBaselineDiff(ctx, m.Directory, m.BaseOID, q)
}

// RootWorktreeActiveCheck allows a caller to veto removal for additional
// activity. It cannot override the Core's own leases or turn admissions.
type RootWorktreeActiveCheck func(context.Context, session.RootWorktree) (bool, error)

func (c *Core) CleanRootWorktree(ctx context.Context, id string, active RootWorktreeActiveCheck) error {
	if active == nil {
		return ErrRootWorktreeBusy
	}
	return c.removeRootCheckout(ctx, id, active)
}

func (c *Core) removeRootCheckout(ctx context.Context, id string, additional RootWorktreeActiveCheck) error {
	release, err := c.reserveRootWorktree(id, true)
	if err != nil {
		return err
	}
	defer release()
	return c.RootWorktrees().Clean(ctx, id, func(m session.RootWorktree) error {
		if c.activeRootWorktree(m) {
			return ErrRootWorktreeBusy
		}
		if additional != nil {
			if busy, err := additional(ctx, m); err != nil || busy {
				return errors.Join(ErrRootWorktreeBusy, err)
			}
		}
		git, _, err := c.verifyRootWorktree(ctx, m)
		if err != nil {
			return err
		}
		if !git.safeConfig(ctx, filepath.Join(m.CommonDir, "config.worktree"), true) {
			return errUnsafeRepository
		}
		if err := checkRootWorktreeClean(ctx, git, m.Directory); err != nil {
			return err
		}
		if err := runRootWorktreeGit(ctx, git, m, "remove", "--", m.Directory); err != nil {
			return fmt.Errorf("Git refused or could not confirm non-forced worktree removal: %w", err)
		}
		for _, path := range []string{m.Directory, m.RegistrationDir} {
			if exists, err := existingEntry(path); err != nil || exists {
				return errors.Join(errors.New("Git worktree removal incomplete"), err)
			}
		}
		return nil
	})
}

func checkRootWorktreeClean(ctx context.Context, git diffGit, dir string) error {
	var warning gitWarning
	status, err := git.runWithStderr(ctx, dir, nil, &warning, "-c", "core.untrackedCache=false",
		"status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none", "--")
	if len(status) != 0 {
		return ErrRootWorktreeDirty
	}
	if err != nil || warning {
		return errors.Join(errors.New("cannot confirm a clean root worktree"), err)
	}
	// status alone can hide local edits to assume-unchanged or skip-worktree
	// files. Do not clear the user's index flags to inspect them.
	var index rootWorktreeIndex
	cmd := gitCommand(git.program, dir, nil, "ls-files", "-v", "-z")
	cmd.Stdout, cmd.Stderr = &index, &warning
	if _, err := git.core.waitGit(ctx, nil, cmd, nil); err != nil || bool(warning) || index.inRecord {
		return errors.Join(errors.New("cannot confirm root worktree index flags"), err)
	}
	if index.hidden {
		return ErrRootWorktreeDirty
	}
	return nil
}

// Stream only the first byte of each NUL-delimited index record so a
// large, clean repository is independent of the Diff preview size limit.
type rootWorktreeIndex struct{ inRecord, hidden bool }

func (s *rootWorktreeIndex) Write(data []byte) (int, error) {
	for _, b := range data {
		if !s.inRecord && b != 'H' {
			s.hidden = true
		}
		s.inRecord = b != 0
	}
	return len(data), nil
}
