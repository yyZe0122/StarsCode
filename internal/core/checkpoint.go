package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/driver/native"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type checkpointWorkspace struct {
	root string
	id   string
	git  checkpointGit
}

func (c *Core) checkpointStore() session.CheckpointStore {
	if c.ephemeral {
		return session.CheckpointStore{}
	}
	return c.log.Database().Checkpoints(c.configDir)
}

func (c *Core) checkpointWorkspace(ctx context.Context, workspace string) (checkpointWorkspace, error) {
	var w checkpointWorkspace
	if c.ephemeral {
		return w, session.ErrCheckpointUnavailable
	}
	if err := ctx.Err(); err != nil {
		return w, err
	}
	if !localDiffPath(workspace) || runtime.GOOS == "windows" && !directDiffDirectories(filepath.Clean(workspace)) {
		return w, errInvalidWorkspace
	}
	root, _, id, err := resolveWorkspace(workspace)
	config, configErr := pathsecurity.RealPath(c.configDir)
	if err != nil || !localDiffPath(root) || configErr != nil || pathsecurity.Contains(root, config) {
		return w, errInvalidWorkspace
	}
	w.root, w.id = root, id
	if _, err := os.Lstat(filepath.Join(root, ".git")); errors.Is(err, os.ErrNotExist) {
		return w, nil
	}
	git, err := c.openDiffGit(ctx, root, id)
	if err != nil {
		return w, err
	}
	w.git = checkpointGit{diffGit: git, root: root}
	return w, nil
}

func (w checkpointWorkspace) matches(m session.CheckpointMeta) bool {
	return w.id == m.WorkspaceID && sameWorktreePath(w.root, m.Workspace) && w.git.commonID == m.RepositoryID
}

// TurnCheckpoint is owned by one run or node attempt. Core's caller holds
// the tree lease through Finish and never shares a handle across workspaces.
type TurnCheckpoint struct {
	core      *Core
	meta      session.CheckpointMeta
	before    checkpointInventory
	mu        sync.Mutex
	closed    bool
	nativeErr error
}

// BeginCheckpoint captures the before state. For a planet, supply its actual
// NodeID, AttemptNo and workspace in addition to the owning run's key.
func (c *Core) BeginCheckpoint(ctx context.Context, workspace string, k session.CheckpointKey) (*TurnCheckpoint, error) {
	return c.beginCheckpoint(ctx, workspace, k, false)
}

func (c *Core) beginCheckpoint(ctx context.Context, workspace string, k session.CheckpointKey, admitting bool) (*TurnCheckpoint, error) {
	if !k.Valid() {
		return nil, session.ErrInvalidTreeInput
	}
	if c.ephemeral {
		return nil, session.ErrCheckpointUnavailable
	}
	w, err := c.checkpointWorkspace(ctx, workspace)
	if w.id == "" {
		return nil, err
	}
	m := session.CheckpointMeta{Version: session.CheckpointVersion, CheckpointKey: k, Workspace: w.root, WorkspaceID: w.id,
		Kind: session.CheckpointNative, Status: session.CheckpointCapturing}
	var before checkpointInventory
	if err == nil && w.git.commonID != "" {
		m.Kind, m.RepositoryID = session.CheckpointGit, w.git.commonID
		m.BeforeOID, err = w.git.capture(ctx, "")
		if err == nil {
			before, err = w.git.inventory(ctx, m.BeforeOID)
		}
	}
	if err != nil {
		m.Kind, m.Status = session.CheckpointUnavailable, session.CheckpointUnavailable
		m.RepositoryID, m.BeforeOID = "", ""
	}
	store := c.checkpointStore()
	if !admitting {
		if createErr := store.Create(m); createErr != nil {
			return nil, errors.Join(err, createErr)
		}
		if pruneErr := c.pruneCheckpoints(ctx, k.TreeID, false, ""); pruneErr != nil || err != nil {
			return nil, errors.Join(err, pruneErr)
		}
		// A delayed attempt may already be outside the retained sequence range.
		if _, err := store.Load(k); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if m.Kind == session.CheckpointGit {
		if err := w.git.publish(ctx, k, m.BeforeOID, ""); err != nil {
			if admitting {
				return nil, err
			}
			m.Status = session.CheckpointUnavailable
			return nil, errors.Join(err, store.Finish(m))
		}
	} else {
		m.Files = make(map[string]session.CheckpointFile)
	}
	m.BeforeStamps = make(map[string]string)
	m.Stamps = make(map[string]string)
	return &TurnCheckpoint{core: c, meta: m, before: before}, nil
}

// WithNative records only successful Native Write/Edit publications. The
// hook never grants the tool permission or changes its publication result.
func (t *TurnCheckpoint) WithNative(ctx context.Context) context.Context {
	if t.meta.Kind != session.CheckpointNative {
		return ctx
	}
	return native.WithCheckpoint(ctx, t.beforeWrite, nil)
}

// A planet in the root workspace contributes to both diffs. Both hooks
// observe the same publication, including a failed write.
func (t *TurnCheckpoint) withAttempt(ctx context.Context, attempt *TurnCheckpoint) context.Context {
	if attempt == nil || attempt.meta.Kind != session.CheckpointNative || t.meta.Kind != session.CheckpointNative {
		return t.WithNative(ctx)
	}
	return native.WithCheckpoint(ctx, t.beforeWrite, attempt.beforeWrite)
}

// A definitively rejected run.started must not occupy the next start sequence.
// Never discard the ref if the durable append was ambiguous or the ref moved.
func (t *TurnCheckpoint) discardBefore(ctx context.Context) error {
	m := t.meta
	if m.Kind == session.CheckpointGit {
		w, err := t.core.checkpointWorkspace(ctx, m.Workspace)
		if err != nil || !w.matches(m) {
			return errors.Join(session.ErrCheckpointUnavailable, err)
		}
		if _, err := w.git.run(ctx, "update-ref", "--no-deref", "-d", checkpointRef(m.CheckpointKey), m.BeforeOID); err != nil {
			return err
		}
	}
	return nil // An uncommitted run never acquired a database slot.
}

func (t *TurnCheckpoint) beforeWrite(path string, existed bool, before, after []byte) func(bool) {
	t.mu.Lock()
	if t.closed || t.nativeErr != nil {
		t.mu.Unlock()
		return nil
	}
	m := &t.meta
	rel, err := filepath.Rel(m.Workspace, path)
	name := filepath.ToSlash(rel)
	if err != nil || !localipc.ValidDiffPath(name) {
		// Native tools may also be authorized outside this workspace. Never
		// persist those bytes or claim they can be restored.
		t.nativeErr = errInvalidWorkspace
		t.mu.Unlock()
		return nil
	}
	store := t.core.checkpointStore()
	f, seen := m.Files[name]
	var stamp string
	if existed {
		stamp, err = checkpointStamp(m.Workspace, name)
		switch {
		case err != nil:
			t.nativeErr = err
		case !seen:
			f.BeforeSHA256, t.nativeErr = store.WriteImage(m.CheckpointKey, name, false, before)
		case stamp != m.Stamps[name] || f.AfterSHA256 != fmt.Sprintf("%x", sha256.Sum256(before)):
			f.Mixed = true
		}
	} else if seen {
		f.Mixed = true
	}
	return func(published bool) {
		defer t.mu.Unlock()
		if !published || t.nativeErr != nil {
			return
		}
		if !seen {
			m.BeforeStamps[name] = stamp
		}
		f.AfterSHA256, t.nativeErr = store.WriteImage(m.CheckpointKey, name, true, after)
		if t.nativeErr == nil {
			m.Stamps[name], t.nativeErr = checkpointStamp(m.Workspace, name)
		}
		m.Files[name] = f
	}
}

// Finish must run after all tool calls have returned. A failed capture leaves
// the slot explicitly incomplete, never a usable empty checkpoint.
func (t *TurnCheckpoint) Finish(ctx context.Context) (_ session.CheckpointMeta, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return session.CheckpointMeta{}, session.ErrCheckpointUnavailable
	}
	t.closed = true
	store := t.core.checkpointStore()
	defer func() {
		t.before = checkpointInventory{}
		if err != nil {
			// Retain the repository binding for deletion, including after
			// a ref was published but writing the ready record failed.
			failed := t.meta
			failed.Status = session.CheckpointUnavailable
			failed.Files, failed.BeforeStamps, failed.Stamps = nil, nil, nil
			err = errors.Join(err, store.Finish(failed))
		}
	}()
	if t.nativeErr != nil {
		return session.CheckpointMeta{}, errors.Join(session.ErrCheckpointUnavailable, t.nativeErr)
	}
	m := t.meta
	w, err := t.core.checkpointWorkspace(ctx, m.Workspace)
	if err != nil || !w.matches(m) {
		return session.CheckpointMeta{}, errors.Join(session.ErrCheckpointUnavailable, err)
	}
	if m.Kind == session.CheckpointGit {
		m.AfterOID, err = w.git.capture(ctx, m.BeforeOID)
		if err != nil {
			return session.CheckpointMeta{}, err
		}
		changes, err := w.git.changes(ctx, m.BeforeOID, m.AfterOID)
		if err != nil {
			return session.CheckpointMeta{}, err
		}
		for _, change := range changes {
			if err := ctx.Err(); err != nil {
				return session.CheckpointMeta{}, err
			}
			if stamp, proven := t.before.before(change); proven {
				m.BeforeStamps[change.path] = stamp
			}
			if change.after != "" && change.regular() {
				m.Stamps[change.path], err = checkpointStamp(w.root, change.path)
				if err != nil {
					return session.CheckpointMeta{}, err
				}
			}
		}
		if err := w.git.publish(ctx, m.CheckpointKey, m.AfterOID, m.BeforeOID); err != nil {
			return session.CheckpointMeta{}, err
		}
	}
	m.Status = session.CheckpointReady
	if err := store.Finish(m); err != nil {
		return session.CheckpointMeta{}, err
	}
	return store.Load(m.CheckpointKey)
}

// DeleteTreeCheckpoints is idempotent. The session deletion owner calls it
// under the tree lock, including during pending-manifest cleanup.
func (c *Core) DeleteTreeCheckpoints(ctx context.Context, tree string) error {
	if c.ephemeral {
		return nil
	}
	return c.pruneCheckpoints(ctx, tree, true, "")
}

func (c *Core) checkpointCleanupGit(ctx context.Context, m session.CheckpointMeta, all bool, workspaceID string) (checkpointGit, error) {
	if all {
		root, err := c.cleanedRootForDelete(m.Workspace)
		if err != nil {
			return checkpointGit{}, err
		}
		if root.ID != "" {
			if m.WorkspaceID != root.DirectoryID || workspaceID != "" && m.WorkspaceID != workspaceID || root.CommonID != m.RepositoryID {
				return checkpointGit{}, session.ErrCheckpointUnavailable
			}
			project, err := c.rootWorktreeProject(ctx, root.ProjectRoot)
			if err != nil || project.id != root.ProjectID || project.git.commonID != root.CommonID {
				return checkpointGit{}, errors.Join(ErrRootWorktreeIdentity, err)
			}
			return checkpointGit{diffGit: project.git, root: project.root}, nil
		}
	}
	w, err := c.checkpointWorkspace(ctx, m.Workspace)
	if err != nil || !w.matches(m) {
		return checkpointGit{}, errors.Join(session.ErrCheckpointUnavailable, err)
	}
	return w.git, nil
}

func (c *Core) pruneCheckpoints(ctx context.Context, tree string, all bool, workspaceID string) error {
	store := c.checkpointStore()
	items, err := store.List(tree)
	if err != nil {
		return err
	}
	if !all {
		n, kept := len(items), 0
		for n > 0 {
			if n == len(items) || items[n-1].StartSeq != items[n].StartSeq {
				if kept == session.CheckpointRetention {
					break
				}
				kept++
			}
			n--
		}
		items = items[:n]
	}
	refs := make(map[string]bool)
	for _, m := range items {
		refs[checkpointRef(m.CheckpointKey)] = true
	}
	if all {
		refs = nil
	}
	cleaned := make(map[string]bool)
	for _, m := range items {
		if m.Kind != session.CheckpointGit || cleaned[m.RepositoryID] {
			continue
		}
		git, err := c.checkpointCleanupGit(ctx, m, all, workspaceID)
		if err != nil {
			return err
		}
		if err := git.removeRefs(ctx, tree, refs); err != nil {
			return err
		}
		cleaned[m.RepositoryID] = true
	}
	for _, m := range items {
		if err := store.Remove(m.CheckpointKey); err != nil {
			return err
		}
	}
	if all {
		return store.RemoveEmptyTree(tree)
	}
	return nil
}
