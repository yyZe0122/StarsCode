package core

import (
	"cmp"
	"context"
	"errors"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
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
	// A physical save checks every binding and project field against the
	// same saved inputs. Reading a template never requires a valid catalog.
	inputs := sync.OnceValues(func() (providerconfig.Inputs, error) {
		c.configMu.Lock()
		defer c.configMu.Unlock()
		return c.readConfigInputs()
	})
	saved := sync.OnceValues(func() (func(string) bool, error) {
		in, err := inputs()
		if err != nil {
			return nil, err
		}
		return in.ProfileCredentialMatcher()
	})
	instances := sync.OnceValues(func() (map[string]providerconfig.CatalogInstance, error) {
		in, err := inputs()
		if err != nil {
			return nil, errStorage
		}
		data, err := in.Catalog()
		if err != nil {
			return nil, errStorage
		}
		byID := make(map[string]providerconfig.CatalogInstance, len(data.Instances))
		for _, instance := range data.Instances {
			byID[instance.ID] = instance
		}
		return byID, nil
	})
	return agentprofile.Checks{
		Observe: c.recordScan,
		CheckInstance: func(id, instance string) error {
			all, err := instances()
			if err == nil && all[instance].Driver != id {
				return driver.BindingMismatch
			}
			return err
		},
		CheckNativeEffort: func(instance string) error {
			all, err := instances()
			if err == nil && !supportsNativeEffort(all[instance].Protocol) {
				return driver.BindingMismatch
			}
			return err
		},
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
		store.NoModelCandidates = p.NoProfileCandidates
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
	case errors.Is(err, agentprofile.ErrModelCandidates):
		return localipc.CommandError("unsupported_command")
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
