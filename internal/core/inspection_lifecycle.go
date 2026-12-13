package core

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type inspection struct {
	core       *Core
	providerID string
	ctx        context.Context
	cancel     context.CancelFunc
	stop       func() bool
}

// The empty ID is reserved for the anonymous metadata refresh. All other
// operations share a slot by saved provider ID. Defer end after admission.
func (c *Core) beginInspection(ctx context.Context, providerID string, timeoutMS int) (*inspection, error) {
	if c.ephemeral {
		return nil, localipc.CommandError("unsupported_command")
	}
	if timeoutMS == 0 {
		timeoutMS = 5000
	}
	if timeoutMS < 1 || timeoutMS > 10000 {
		return nil, localipc.CommandError("protocol_error")
	}
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return nil, errClosing
	}
	if len(c.inspections) >= 4 || slices.Contains(c.inspections, providerID) {
		c.mu.Unlock()
		return nil, localipc.CommandError("inspection_busy")
	}
	c.inspections = append(c.inspections, providerID)
	c.beginLocked()
	c.mu.Unlock()

	ctx, cancel := context.WithDeadline(ctx, deadline)
	i := &inspection{core: c, providerID: providerID, ctx: ctx, cancel: cancel, stop: context.AfterFunc(c.life, cancel)}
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
	index := slices.Index(c.inspections, i.providerID)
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
	c := i.core
	c.configMu.Lock()
	defer c.configMu.Unlock()
	if err := i.interrupted(); err != nil {
		return providerconfig.InspectionTarget{}, "", err
	}
	in, err := providerconfig.ReadInputs(c.configDir)
	if err != nil {
		return providerconfig.InspectionTarget{}, "", configFailure(err)
	}
	revision := in.Revision(c.configKey[:])
	if expectedRevision != "" && expectedRevision != revision {
		return providerconfig.InspectionTarget{}, "", localipc.CommandError("config_conflict")
	}
	target, err := in.InspectionTarget(i.providerID)
	if stopped := i.interrupted(); stopped != nil {
		return providerconfig.InspectionTarget{}, "", stopped
	}
	switch err {
	case nil, providerconfig.ErrCredentialUnavailable, providerconfig.ErrInvalid:
		return target, revision, err
	case driver.UnknownProvider:
		return providerconfig.InspectionTarget{}, "", localipc.CommandError(driver.UnknownProvider)
	default:
		return providerconfig.InspectionTarget{}, "", configFailure(err)
	}
}

// Official turns can own a resolved workspace without a Native engine.
// agentenv verifies these directories again outside the Core lock.
func (c *Core) inspectionWorkspaces() []string {
	c.mu.Lock()
	paths := make(map[string]struct{}, len(c.workspaces)+len(c.turns))
	for _, w := range c.workspaces {
		if !w.stale {
			paths[w.path] = struct{}{}
		}
	}
	for run := range c.turns {
		paths[run.workspace] = struct{}{}
	}
	c.mu.Unlock()
	return slices.Collect(maps.Keys(paths))
}
