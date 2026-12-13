package core

import (
	"cmp"
	"context"
	"errors"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
)

// Only a physical global lookup can omit the workspace. An effective lookup
// or pinned reference always needs the verified directory and its identity.
func (c *Core) templateWorkspace(ctx context.Context, workspace string, scope driver.Scope, writable bool) (string, string, error) {
	if writable && c.ephemeral {
		return "", "", localipc.CommandError("unsupported_command")
	}
	if err := context.Cause(ctx); err != nil {
		return "", "", err
	}
	var key string
	if workspace != "" || scope != driver.GlobalScope {
		path, _, id, err := resolveWorkspace(workspace)
		if err != nil {
			return "", "", errInvalidWorkspace
		}
		workspace, key = path, workspaceKey(id)
	}
	if c.life.Err() != nil {
		return "", "", errClosing
	}
	return workspace, key, nil
}

func (c *Core) templateChecks() agentprofile.Checks {
	// Only a project declaration needs the saved credentials. Share one
	// read across all fields and rows of this request, even before first use.
	saved := sync.OnceValues(func() (func(string) bool, error) {
		c.configMu.Lock()
		in, err := c.readConfigInputs()
		c.configMu.Unlock()
		if err != nil {
			return nil, err
		}
		return in.ProfileCredentialMatcher()
	})
	return agentprofile.Checks{
		Observe: c.recordScan, CheckInstance: c.checkProfileInstance,
		Withhold: func(text string) bool {
			match, err := saved()
			return err != nil || match(text) || c.shouldWithholdInput(text)
		},
	}
}

func (c *Core) profileStore(ctx context.Context, workspace string, scope driver.Scope, writable bool) (agentprofile.Store, error) {
	workspace, key, err := c.templateWorkspace(ctx, workspace, scope, writable)
	if err != nil {
		return agentprofile.Store{}, err
	}
	store, err := agentprofile.NewStore(c.configDir, workspace, key, writable, c.templateChecks())
	return store, profileFailure(err)
}

// Store calls this under the physical write lock, only for explicit saves.
// A hand-entered model need not appear in the instance's catalog.
func (c *Core) checkProfileInstance(driverID, instanceID string) error {
	data, _, _, err := c.catalogSource("saved")
	if err != nil {
		return errStorage
	}
	for _, instance := range data.Instances {
		if instance.ID == instanceID && instance.Driver == driverID {
			return nil
		}
	}
	return driver.BindingMismatch
}

func (c *Core) ProfilesList(ctx context.Context, p localipc.ProfilesListParams) (localipc.ProfilesListResult, error) {
	var page localipc.ProfilesListResult
	if !c.beginActivity() {
		return page, errClosing
	}
	defer c.endActivity()
	if p.Limit < 0 || p.Limit > localipc.ProfilesListLimit {
		return page, localipc.CommandError("protocol_error")
	}
	store, err := c.profileStore(ctx, p.Workspace, p.Scope, false)
	if err != nil {
		return page, err
	}
	ctx, cancel := c.templateListContext(ctx)
	defer cancel()
	rows, more, err := store.List(ctx, p.Scope, p.AfterID, cmp.Or(p.Limit, localipc.ProfilesListLimit))
	if err := c.templateReadError(ctx, profileFailure(err)); err != nil {
		return page, err
	}
	// IPC fits the page to the actual request envelope and adjusts the cursor.
	page.Profiles = make([]localipc.ProfileSummary, len(rows))
	for i, row := range rows {
		page.Profiles[i] = localipc.ProfileSummary(row)
	}
	if more {
		page.Truncated, page.NextAfterID = true, rows[len(rows)-1].ProfileID
	}
	return page, nil
}

func (c *Core) ProfileGet(ctx context.Context, p localipc.ProfileGetParams) (localipc.ProfileGetResult, error) {
	if !c.beginActivity() {
		return localipc.ProfileGetResult{}, errClosing
	}
	defer c.endActivity()
	store, err := c.profileStore(ctx, p.Workspace, p.Scope, false)
	if err != nil {
		return localipc.ProfileGetResult{}, err
	}
	profile, row, err := store.Get(p.Scope, p.ProfileID)
	if err := c.templateReadError(ctx, profileFailure(err)); err != nil {
		return localipc.ProfileGetResult{}, err
	}
	return localipc.ProfileGetResult{Scope: row.Scope, Revision: row.Revision, Profile: profile}, nil
}

func (c *Core) templateListContext(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

func (c *Core) templateReadError(ctx context.Context, err error) error {
	if c.life.Err() != nil {
		return errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

func (c *Core) ProfileSave(ctx context.Context, p localipc.ProfileSaveParams) (localipc.ProfileWriteResult, error) {
	return c.writeProfile(ctx, p.Workspace, p.Scope, func(store agentprofile.Store) (agentprofile.Receipt, error) {
		return store.Save(p.Scope, p.ProfileID, p.ExpectedRevision, p.Profile)
	})
}

func (c *Core) ProfileArchive(ctx context.Context, p localipc.ProfileArchiveParams) (localipc.ProfileWriteResult, error) {
	return c.writeProfile(ctx, p.Workspace, p.Scope, func(store agentprofile.Store) (agentprofile.Receipt, error) {
		return store.Archive(p.Scope, p.ProfileID, p.ExpectedRevision)
	})
}

func (c *Core) ProfileDelete(ctx context.Context, p localipc.ProfileDeleteParams) (localipc.ProfileWriteResult, error) {
	return c.writeProfile(ctx, p.Workspace, p.Scope, func(store agentprofile.Store) (agentprofile.Receipt, error) {
		return store.Delete(p.Scope, p.ProfileID, p.ExpectedRevision)
	})
}

// IPC detaches accepted writes from the connection. Once editing starts,
// only the store's publication outcome determines the receipt.
func (c *Core) writeProfile(ctx context.Context, workspace string, scope driver.Scope, edit func(agentprofile.Store) (agentprofile.Receipt, error)) (localipc.ProfileWriteResult, error) {
	if !c.beginActivity() {
		return localipc.ProfileWriteResult{}, errClosing
	}
	defer c.endActivity()
	store, err := c.profileStore(ctx, workspace, scope, true)
	if err != nil {
		return localipc.ProfileWriteResult{}, err
	}
	receipt, err := edit(store)
	if err != nil {
		return localipc.ProfileWriteResult{}, profileFailure(err)
	}
	return localipc.ProfileWriteResult{ProfileWrite: localipc.ProfileWriteReceipt(receipt)}, nil
}

// Return only fixed codes, even when a store error wraps a parser diagnostic.
func profileFailure(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, agentprofile.ErrNotFound):
		return errNotFound
	case errors.Is(err, agentprofile.ErrInvalid), errors.Is(err, driver.InvalidSelection), errors.Is(err, templatestore.ErrTooLarge):
		return localipc.CommandError("profile_invalid")
	case errors.Is(err, templatestore.ErrUnsafe):
		return localipc.CommandError("profile_unsafe")
	case errors.Is(err, templatestore.ErrStorage):
		return localipc.CommandError("profile_io_error")
	}
	for _, code := range []driver.SelectionError{driver.ProfileConflict, driver.BindingMismatch, driver.PermissionEscalation, driver.RulesError} {
		if errors.Is(err, code) {
			return localipc.CommandError(code)
		}
	}
	return errStorage
}
