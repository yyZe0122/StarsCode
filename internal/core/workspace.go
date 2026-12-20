package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/native"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const errInvalidWorkspace = localipc.CommandError("invalid_workspace")

type workspaceEngine interface {
	native.Engine
	RunHostedTask(context.Context, driver.AdmittedNode, string, bool, driver.TurnOptions) (string, error)
	PrepareModel(providerconfig.Resolved) error
	GetSession(context.Context, string) (session.Session, error)
	CloseBy(time.Time) error
}

type engineFactory func(context.Context, string, string, agent.OpenOptions) (workspaceEngine, error)

func openNative(ctx context.Context, config, dir string, options agent.OpenOptions) (workspaceEngine, error) {
	return agent.Open(ctx, config, dir, options)
}

type workspace struct {
	path string
	info os.FileInfo
	id   string

	snapshot *providerconfig.Snapshot
	users    int // protected by Core.mu, includes callers waiting for ready
	ready    chan struct{}
	engine   workspaceEngine
	err      error
	stale    bool // protected by Core.mu
}

func resolveWorkspace(path string) (string, os.FileInfo, string, error) {
	if !filepath.IsAbs(path) || !utf8.ValidString(path) {
		return "", nil, "", errors.New("workspace must be an absolute directory path")
	}
	original, originalID, err := directoryInfo(path)
	if err != nil {
		return "", nil, "", err
	}
	resolved, err := pathsecurity.ResolveExisting(path)
	if err != nil {
		return "", nil, "", err
	}
	actual, id, err := directoryInfo(resolved)
	if err != nil {
		return "", nil, "", err
	}
	if originalID != id || !os.SameFile(original, actual) {
		return "", nil, "", fmt.Errorf("workspace %q changed identity while resolving it", path)
	}
	return resolved, actual, id, nil
}

// historyWorkspace is only for committed reads. A cleaned checkout can
// authorize its own recorded directory and identity, never the main checkout
// or a new directory occupying the old path.
type historyWorkspace struct {
	sessionWorkspace
	path     string
	worktree session.RootWorktree
}

func (w historyWorkspace) matches(path, id string) bool {
	if w.worktree.Status == session.RootWorktreeCleaned {
		return w.id == id && sameWorktreePath(path, w.path)
	}
	return w.sessionWorkspace.matches(path, id)
}

func (c *Core) historyWorkspace(path string) (historyWorkspace, error) {
	var w historyWorkspace
	var err error
	if c.rootIDForWorkspace(path) != "" {
		m, lookup := c.RootWorktrees().ByDirectory(filepath.Clean(path))
		if lookup == nil {
			w.worktree = m
			if m.Status == session.RootWorktreeCleaned {
				w.path, w.id = m.Directory, m.DirectoryID
				return w, nil
			}
		} else if !errors.Is(lookup, os.ErrNotExist) {
			return w, lookup
		}
	}
	w.path, w.info, w.id, err = resolveWorkspace(path)
	if err != nil {
		return w, err
	}
	if w.worktree.ID == "" && c.rootIDForWorkspace(w.path) != "" {
		m, lookup := c.RootWorktrees().ByDirectory(w.path)
		if lookup == nil {
			w.worktree = m
		} else if !errors.Is(lookup, os.ErrNotExist) {
			return w, lookup
		}
	}
	if w.worktree.ID != "" && (w.id != w.worktree.DirectoryID || !sameWorktreePath(w.path, w.worktree.Directory) || w.worktree.Status != session.RootWorktreeActive) {
		return w, errInvalidWorkspace
	}
	return w, nil
}

func directoryInfo(path string) (os.FileInfo, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return nil, "", fmt.Errorf("%q is not a directory", path)
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	defer dir.Close()
	info, err = dir.Stat()
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return nil, "", fmt.Errorf("%q is not a directory", path)
	}
	id, err := directoryID(dir, info)
	if err != nil {
		return nil, "", err
	}
	return info, id, nil
}

func workspaceMatches(path string, info os.FileInfo, id string) bool {
	stored, storedID, err := directoryInfo(path)
	return err == nil && os.SameFile(stored, info) && storedID == id
}

func workspaceChanged(path string) error {
	return commandError(errInvalidWorkspace, fmt.Errorf("workspace %q changed directory identity", path))
}

func (c *Core) markWorkspaceStale(w *workspace) {
	c.mu.Lock()
	w.stale = true
	c.retireIdleLocked()
	c.mu.Unlock()
}

// A workspace is shared only by turns using the same immutable inputs.
func (c *Core) workspace(path string, info os.FileInfo, id string, pinned ...*providerconfig.Snapshot) (*workspace, error) {
	var snapshot *providerconfig.Snapshot
	if len(pinned) == 0 {
		var err error
		snapshot, err = c.loadSnapshot()
		if err != nil {
			return nil, err
		}
	} else {
		snapshot = pinned[0]
	}
	var entry *workspace
	for {
		c.mu.Lock()
		if c.closing {
			c.mu.Unlock()
			return nil, errClosing
		}
		index := slices.IndexFunc(c.workspaces, func(w *workspace) bool {
			// Both identities came from open handles, including on Windows.
			return !w.stale && w.snapshot == snapshot && w.id == id && os.SameFile(w.info, info)
		})
		if index < 0 {
			entry = &workspace{path: path, info: info, id: id, snapshot: snapshot, users: 1, ready: make(chan struct{})}
			c.workspaces = append(c.workspaces, entry)
			c.mu.Unlock()
			break
		}
		cached := c.workspaces[index]
		cached.users++
		c.mu.Unlock()
		select {
		case <-cached.ready:
		case <-c.life.Done():
			c.releaseWorkspace(cached)
			return nil, errClosing
		}
		if cached.err != nil {
			c.releaseWorkspace(cached)
			c.mu.Lock()
			stale := cached.stale
			c.mu.Unlock()
			if stale && workspaceMatches(path, info, id) {
				continue
			}
			return nil, cached.err
		}
		if workspaceMatches(cached.path, info, id) {
			return cached, nil
		}
		c.markWorkspaceStale(cached)
		c.releaseWorkspace(cached)
	}

	engine, err := c.openWorkspace(path, snapshot)
	stale := err == nil && !workspaceMatches(path, info, id)
	if stale {
		err = workspaceChanged(path)
	}
	c.mu.Lock()
	if c.closing && !stale {
		err = errClosing
	}
	deadline := c.deadline
	if err != nil {
		index := slices.Index(c.workspaces, entry)
		c.workspaces = slices.Delete(c.workspaces, index, index+1)
		entry.users--
		entry.stale = stale
		if deadline.IsZero() {
			deadline = time.Now().Add(closeGrace)
		}
	} else {
		entry.engine = engine
	}
	entry.err = err
	close(entry.ready)
	c.mu.Unlock()
	c.recordWorkspaceResult(diagnostics.WorkspaceOpen, err)
	if err != nil && engine != nil {
		c.recordShutdownError(engine.CloseBy(deadline))
	}
	if err != nil {
		return nil, err
	}
	return entry, nil
}

func (c *Core) releaseWorkspace(w *workspace) {
	c.mu.Lock()
	w.users--
	c.retireIdleLocked()
	c.mu.Unlock()
}

// Removal and the handoff to shutdown are serialized by mu. The worker
// closes the detached engine without holding either Core lock.
func (c *Core) retireIdleLocked() {
	if c.closing {
		return
	}
	c.workspaces = slices.DeleteFunc(c.workspaces, func(w *workspace) bool {
		if w.users != 0 || w.engine == nil || !w.stale && w.snapshot == c.snapshot {
			return false
		}
		c.workers.Go(func() {
			c.mu.Lock()
			deadline := c.deadline
			c.mu.Unlock()
			if deadline.IsZero() {
				deadline = time.Now().Add(closeGrace)
			}
			if err := w.engine.CloseBy(deadline); err != nil {
				c.mu.Lock()
				c.shutdownErr = errors.Join(c.shutdownErr, err)
				c.mu.Unlock()
			}
		})
		return true
	})
}

func (c *Core) openWorkspace(path string, snapshot *providerconfig.Snapshot) (workspaceEngine, error) {
	options := agent.OpenOptions{
		PermissionRules: snapshot.PermissionRules,
		Snapshot:        snapshot, Ephemeral: c.ephemeral, MemorySessions: c.memorySessions, ObserveScan: c.recordScan,
		ObserveReclaim: func(scope string, cleanupFailed bool) {
			c.recordReclaim(driver.NativeID, scope, cleanupFailed)
		},
	}
	if !options.Ephemeral {
		options.SessionDir = filepath.Join(c.configDir, "platform", "v2", "native-sessions")
	}
	engine, err := c.factory(c.life, c.configDir, path, options)
	if err != nil {
		return nil, commandError("engine_error", err)
	}
	return engine, nil
}

type snapshotUse struct {
	revision string
	users    int
}

// configMu serializes the file pair, the candidate and the leases. Updating
// the candidate also takes mu so Engine retirement can compare it under mu.
func (c *Core) publishSnapshotLocked(snapshot *providerconfig.Snapshot, revision string) {
	c.mu.Lock()
	c.snapshot, c.runtimeRevision = snapshot, revision
	if snapshot != nil && c.slotLimit == 0 {
		c.slotLimit = snapshot.Chat.TaskConcurrency()
	}
	c.retireIdleLocked()
	c.mu.Unlock()
}

func (c *Core) releaseSnapshot(snapshot *providerconfig.Snapshot) {
	c.configMu.Lock()
	use := c.inUse[snapshot]
	use.users--
	if use.users == 0 {
		delete(c.inUse, snapshot)
	} else {
		c.inUse[snapshot] = use
	}
	c.configMu.Unlock()
}

func (c *Core) loadSnapshot() (*providerconfig.Snapshot, error) {
	snapshot, err := c.acquireSnapshot(nil)
	if err == nil {
		c.releaseSnapshot(snapshot)
	}
	return snapshot, err
}

// Reuse a live version on A -> B -> A only if its external credentials
// still match. The callback checks local selection only, never a Driver.
func (c *Core) acquireSnapshot(check func(*providerconfig.Snapshot) error) (_ *providerconfig.Snapshot, resultErr error) {
	c.configMu.Lock()
	attempted := false
	defer func() {
		c.configMu.Unlock()
		if attempted {
			c.recordWorkspaceResult(diagnostics.SnapshotLoad, resultErr)
		}
	}()
	if c.life.Err() != nil {
		return nil, errClosing
	}
	inputs, err := c.readConfigInputs()
	if err != nil {
		attempted = true
		return nil, publicFailure("config_error", err)
	}
	revision := inputs.Revision(c.configKey[:])
	snapshot := c.snapshot
	if snapshot == nil || c.runtimeRevision != revision || !inputs.ReferencesCurrent(snapshot) {
		attempted = true
		if snapshot != nil {
			c.publishSnapshotLocked(nil, "")
		}
		snapshot = nil
		for live, use := range c.inUse {
			if use.revision == revision && inputs.ReferencesCurrent(live) {
				snapshot = live
				break
			}
		}
		if snapshot == nil {
			snapshot, err = inputs.ResumeSnapshot()
			if err != nil {
				return nil, publicFailure("config_error", err)
			}
			snapshot.SavedRevision = revision
		}
	}
	if slices.ContainsFunc(snapshot.TaskRoles(), c.privateSelectionLocked) {
		return nil, localipc.CommandError("config_error")
	}
	if snapshot.ModelUnavailable(snapshot.Main) {
		if check == nil {
			_, problem := snapshot.Resolve(snapshot.Main)
			return nil, publicFailure("config_error", problem)
		}
		if err := check(snapshot); err != nil {
			return nil, err
		}
	}
	if c.snapshot != snapshot {
		c.publishSnapshotLocked(snapshot, revision)
	}
	if c.installing != "" && snapshotUsesCLI(snapshot, c.installing) {
		return nil, installationBusy()
	}
	use := c.inUse[snapshot]
	c.inUse[snapshot] = snapshotUse{revision: revision, users: use.users + 1}
	return snapshot, nil
}

func (c *Core) recordWorkspaceResult(op diagnostics.Operation, err error) {
	level, result := diagnostics.Info, diagnostics.OK
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		level, result = diagnostics.Warn, diagnostics.DeadlineExceeded
	case err == errClosing || errors.Is(err, context.Canceled):
		level, result = diagnostics.Warn, diagnostics.Cancelled
	case err != nil:
		level, result = diagnostics.Error, diagnostics.Failed
	}
	c.recordDiagnostic(level, op, result, diagnostics.Fields{Failure: knownFailure(err)})
}
