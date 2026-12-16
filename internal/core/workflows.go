package core

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (c *Core) workflowStore(ctx context.Context, workspace string, scope driver.Scope, writable bool) (workflow.Store, string, error) {
	workspace, key, err := c.templateWorkspace(ctx, workspace, scope, writable)
	if err != nil {
		return workflow.Store{}, "", err
	}
	store, err := workflow.NewStore(c.configDir, workspace, key, writable, c.templateChecks())
	return store, workspace, workflowFailure(err)
}

func (c *Core) WorkflowsList(ctx context.Context, p localipc.WorkflowsListParams) (localipc.WorkflowsListResult, error) {
	var page localipc.WorkflowsListResult
	if !c.beginActivity() {
		return page, errClosing
	}
	defer c.endActivity()
	if p.Limit < 0 || p.Limit > localipc.WorkflowsListLimit {
		return page, localipc.CommandError("workflow_invalid")
	}
	store, _, err := c.workflowStore(ctx, p.Workspace, p.Scope, false)
	if err != nil {
		return page, err
	}
	ctx, cancel := c.templateListContext(ctx)
	defer cancel()
	rows, more, err := store.List(ctx, p.Scope, p.AfterID, cmp.Or(p.Limit, localipc.WorkflowsListLimit))
	if err := c.templateReadError(ctx, workflowFailure(err)); err != nil {
		return page, err
	}
	page.Workflows = make([]localipc.WorkflowSummary, len(rows))
	for i, row := range rows {
		page.Workflows[i] = localipc.WorkflowSummary(row)
	}
	if more {
		page.Truncated, page.NextAfterID = true, rows[len(rows)-1].WorkflowID
	}
	return page, nil
}

func (c *Core) WorkflowGet(ctx context.Context, p localipc.WorkflowGetParams) (localipc.WorkflowGetResult, error) {
	if !c.beginActivity() {
		return localipc.WorkflowGetResult{}, errClosing
	}
	defer c.endActivity()
	store, _, err := c.workflowStore(ctx, p.Workspace, p.Scope, false)
	if err != nil {
		return localipc.WorkflowGetResult{}, err
	}
	w, row, err := store.Get(p.Scope, p.WorkflowID)
	if err := c.templateReadError(ctx, workflowFailure(err)); err != nil {
		return localipc.WorkflowGetResult{}, err
	}
	return localipc.WorkflowGetResult{Scope: row.Scope, Revision: row.Revision, Workflow: w, Diagnostic: row.Diagnostic}, nil
}

func (c *Core) WorkflowSave(ctx context.Context, p localipc.WorkflowSaveParams) (localipc.WorkflowWriteResult, error) {
	return c.writeWorkflow(ctx, p.Workspace, p.Scope, func(store workflow.Store) (workflow.Receipt, error) {
		// A model diagnostic can expose a node ID before the physical save.
		withhold := c.shouldWithholdInput
		if p.Scope == driver.ProjectScope {
			withhold = store.PrivateName
		}
		if p.Workflow.ContainsID(withhold) {
			return workflow.Receipt{}, workflow.ErrInvalid
		}
		if slices.ContainsFunc(p.Workflow.Nodes, func(n workflow.Node) bool { return n.Model != "" }) {
			data, _, _, err := c.catalogSource("saved")
			if err != nil {
				return workflow.Receipt{}, errStorage
			}
			for _, n := range p.Workflow.Nodes {
				if n.Model != "" && !workflowModelAvailable(data, n.Model) {
					return workflow.Receipt{}, &workflow.ValidationError{NodeID: n.NodeID, Field: "model", Reason: "invalid reference"}
				}
			}
		}
		return store.Save(p.Scope, p.WorkflowID, p.ExpectedRevision, p.Workflow)
	})
}

// The selection names a catalog key, never the provider's wire ID.
func workflowModelAvailable(data providerconfig.CatalogData, model string) bool {
	provider, key, ok := driver.SplitModelRef(model)
	if !ok {
		return false
	}
	for _, instance := range data.Instances {
		if instance.ID == provider {
			_, exists := instance.Models[key]
			return instance.Manual || exists
		}
	}
	return false
}

func (c *Core) WorkflowArchive(ctx context.Context, p localipc.WorkflowArchiveParams) (localipc.WorkflowWriteResult, error) {
	return c.writeWorkflow(ctx, p.Workspace, p.Scope, func(store workflow.Store) (workflow.Receipt, error) {
		return store.Archive(p.Scope, p.WorkflowID, p.ExpectedRevision)
	})
}

func (c *Core) WorkflowDelete(ctx context.Context, p localipc.WorkflowDeleteParams) (localipc.WorkflowWriteResult, error) {
	return c.writeWorkflow(ctx, p.Workspace, p.Scope, func(store workflow.Store) (workflow.Receipt, error) {
		return store.Delete(p.Scope, p.WorkflowID, p.ExpectedRevision)
	})
}

func (c *Core) writeWorkflow(ctx context.Context, workspace string, scope driver.Scope, edit func(workflow.Store) (workflow.Receipt, error)) (localipc.WorkflowWriteResult, error) {
	if !c.beginActivity() {
		return localipc.WorkflowWriteResult{}, errClosing
	}
	defer c.endActivity()
	store, _, err := c.workflowStore(ctx, workspace, scope, true)
	if err != nil {
		return localipc.WorkflowWriteResult{}, err
	}
	receipt, err := edit(store)
	if err != nil {
		return localipc.WorkflowWriteResult{}, workflowFailure(err)
	}
	return localipc.WorkflowWriteResult{WorkflowWrite: localipc.WorkflowWriteReceipt(receipt)}, nil
}

// Preserve the graph validator's location without forwarding filesystem or
// parser details from any surrounding error.
func workflowFailure(err error) error {
	var diagnostic *workflow.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &diagnostic):
		return diagnostic
	case errors.Is(err, workflow.ErrNotFound):
		return errNotFound
	case errors.Is(err, workflow.ErrConflict):
		return localipc.CommandError("workflow_conflict")
	case errors.Is(err, workflow.ErrInvalid), errors.Is(err, driver.InvalidSelection), errors.Is(err, templatestore.ErrTooLarge):
		return localipc.CommandError("workflow_invalid")
	case errors.Is(err, templatestore.ErrUnsafe):
		return localipc.CommandError("workflow_unsafe")
	case errors.Is(err, templatestore.ErrStorage):
		return localipc.CommandError("workflow_io_error")
	}
	return errStorage
}
