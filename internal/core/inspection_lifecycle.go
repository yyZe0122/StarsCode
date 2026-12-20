package core

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type inspection struct {
	core       *Core
	generation uint64
	slot       string
	providerID string
	ctx        context.Context
	cancel     context.CancelFunc
	stop       func() bool
}

// The empty ID is reserved for the anonymous metadata refresh. Saved providers
// share a slot by ID. Preset and setup slots use a slash, forbidden in saved IDs.
func (c *Core) beginInspection(ctx context.Context, providerID string, timeoutMS int) (*inspection, error) {
	return c.beginScopedInspection(ctx, providerID, providerID, timeoutMS)
}

// Discovery shares the product's setup slot and, when saved, its provider slot.
func (c *Core) beginScopedInspection(ctx context.Context, slot, providerID string, timeoutMS int) (*inspection, error) {
	return c.beginBoundedInspection(ctx, slot, providerID, timeoutMS, localipc.DefaultInspectionTimeoutMS, localipc.MaxInspectionTimeoutMS)
}

func (c *Core) beginBoundedInspection(ctx context.Context, slot, providerID string, timeoutMS, defaultMS, limitMS int) (*inspection, error) {
	if c.ephemeral {
		return nil, localipc.CommandError("unsupported_command")
	}
	if timeoutMS == 0 {
		timeoutMS = defaultMS
	}
	if timeoutMS < 1 || timeoutMS > limitMS {
		return nil, localipc.CommandError("protocol_error")
	}
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return nil, errClosing
	}
	if len(c.inspections) >= 4 || slices.ContainsFunc(c.inspections, func(active *inspection) bool {
		return active.slot == slot || providerID != "" && active.providerID == providerID
	}) {
		c.mu.Unlock()
		return nil, localipc.CommandError("inspection_busy")
	}
	i := &inspection{core: c, slot: slot, providerID: providerID}
	c.inspections = append(c.inspections, i)
	c.beginLocked()
	c.mu.Unlock()

	i.ctx, i.cancel = context.WithDeadline(ctx, deadline)
	i.stop = context.AfterFunc(c.life, i.cancel)
	if err := i.interrupted(); err != nil {
		i.end()
		return nil, err
	}
	return i, nil
}

// Keep the slot and worker until the operation has actually stopped.
func (i *inspection) end() {
	i.stop()
	i.cancel()
	c := i.core
	c.mu.Lock()
	index := slices.Index(c.inspections, i)
	c.inspections = slices.Delete(c.inspections, index, index+1)
	c.mu.Unlock()
	c.endActivity()
}

// Check before starting work or when classifying a failure. A successful
// cache publication is final even if the connection has since closed.
func (i *inspection) interrupted() error {
	err := i.ctx.Err()
	if i.core.life.Err() != nil {
		return errClosing
	}
	switch err {
	case context.DeadlineExceeded:
		return localipc.CommandError("deadline_exceeded")
	case context.Canceled:
		return localipc.CommandError("cancelled")
	}
	return nil
}

// A probe can report a failed configuration observation with its revision
// when the selected declaration or credential could not be resolved.
func (i *inspection) target(expectedRevision string) (providerconfig.InspectionTarget, string, error) {
	return i.readTarget(expectedRevision, providerconfig.Inputs.InspectionTarget)
}

func (i *inspection) readTarget(expectedRevision string,
	resolve func(providerconfig.Inputs, string) (providerconfig.InspectionTarget, error),
) (providerconfig.InspectionTarget, string, error) {
	c := i.core
	c.configMu.Lock()
	defer c.configMu.Unlock()
	if err := i.interrupted(); err != nil {
		return providerconfig.InspectionTarget{}, "", err
	}
	in, err := c.readConfigInputs()
	if err != nil {
		return providerconfig.InspectionTarget{}, "", configFailure(err)
	}
	revision := in.Revision(c.configKey[:])
	c.inspectionRevision = revision
	i.generation = c.quotaGeneration
	if expectedRevision != "" && expectedRevision != revision {
		return providerconfig.InspectionTarget{}, "", localipc.CommandError("config_conflict")
	}
	target, err := resolve(in, i.providerID)
	if stopped := i.interrupted(); stopped != nil {
		return providerconfig.InspectionTarget{}, "", stopped
	}
	switch {
	case err == nil, errors.Is(err, providerconfig.ErrCredentialUnavailable), errors.Is(err, providerconfig.ErrInvalid):
		return target, revision, err
	case errors.Is(err, driver.UnknownProvider):
		return providerconfig.InspectionTarget{}, "", localipc.CommandError(driver.UnknownProvider)
	default:
		return providerconfig.InspectionTarget{}, "", configFailure(err)
	}
}

// Official turns can own a resolved workspace without a Native engine.
// agentenv verifies these directories again outside the Core lock.
func (c *Core) inspectionWorkspaces() []string {
	c.mu.Lock()
	active := make(map[string]bool, len(c.workspaces)+len(c.turns))
	for _, w := range c.workspaces {
		if !w.stale {
			active[w.path] = false
		}
	}
	for run := range c.turns {
		active[run.workspace] = true
	}
	c.mu.Unlock()
	// Native engines outlive their projects. Drop only absent, idle entries
	// from this snapshot. Keep active paths, redirects and access failures
	// subject to the full directory checks.
	maps.DeleteFunc(active, func(path string, inUse bool) bool {
		if inUse {
			return false
		}
		_, err := os.Lstat(path)
		return errors.Is(err, os.ErrNotExist)
	})
	return slices.Collect(maps.Keys(active))
}
