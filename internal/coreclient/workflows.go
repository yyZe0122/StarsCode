package coreclient

import (
	"context"
	"net"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (c *Client) WorkflowsList(ctx context.Context, p localipc.WorkflowsListParams) (localipc.WorkflowsListResult, error) {
	v, _, err := query[localipc.WorkflowsListResult](ctx, c, localipc.WorkflowsList, p)
	return v, workflowError(err)
}

func (c *Client) WorkflowGet(ctx context.Context, p localipc.WorkflowGetParams) (localipc.WorkflowGetResult, error) {
	v, _, err := query[localipc.WorkflowGetResult](ctx, c, localipc.WorkflowGet, p)
	return v, workflowError(err)
}

func (c *Client) WorkflowPreflight(ctx context.Context, p localipc.WorkflowPreflightParams) (localipc.WorkflowPreflightResult, error) {
	v, _, err := query[localipc.WorkflowPreflightResult](ctx, c, localipc.WorkflowPreflight, p)
	return v, workflowError(err)
}

func (c *Client) WorkflowSave(ctx context.Context, p localipc.WorkflowSaveParams) (localipc.WorkflowWriteResult, *Client, error) {
	// A recovery dial can outlive edits to any nested part of the caller's graph.
	w := &p.Workflow
	w.Nodes = slices.Clone(w.Nodes)
	w.Edges = slices.Clone(w.Edges)
	w.TerminalIDs = slices.Clone(w.TerminalIDs)
	for i := range w.Nodes {
		n := &w.Nodes[i]
		n.ProfileRef = copyOptional(n.ProfileRef)
		n.Layout = copyOptional(n.Layout)
		n.Required = copyOptional(n.Required)
		n.MaxRetries = copyOptional(n.MaxRetries)
		n.Inputs = slices.Clone(n.Inputs)
		n.Outputs = slices.Clone(n.Outputs)
	}
	return c.writeWorkflow(ctx, localipc.WorkflowSave, p)
}

func (c *Client) WorkflowArchive(ctx context.Context, p localipc.WorkflowArchiveParams) (localipc.WorkflowWriteResult, *Client, error) {
	return c.writeWorkflow(ctx, localipc.WorkflowArchive, p)
}

func (c *Client) WorkflowDelete(ctx context.Context, p localipc.WorkflowDeleteParams) (localipc.WorkflowWriteResult, *Client, error) {
	return c.writeWorkflow(ctx, localipc.WorkflowDelete, p)
}

func (c *Client) writeWorkflow(ctx context.Context, method string, p any) (localipc.WorkflowWriteResult, *Client, error) {
	v, next, err := write[localipc.WorkflowWriteResult](ctx, c, method, p)
	return v, next, workflowError(err)
}

func workflowError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	}
	problem, _ := err.(localipc.Error)
	return localipc.SafeWorkflowError(problem)
}
