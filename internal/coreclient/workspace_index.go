package coreclient

import (
	"context"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (c *Client) ListWorkspaces(ctx context.Context, p localipc.ListWorkspacesParams) (localipc.ListWorkspacesResult, error) {
	result, _, err := query[localipc.ListWorkspacesResult](ctx, c, localipc.ListWorkspaces, p)
	if err == nil && !result.Matches(p) {
		return localipc.ListWorkspacesResult{}, localipc.Error{Code: "protocol_error"}
	}
	return result, workspaceIndexError(err)
}

func (c *Client) ListSessions(ctx context.Context, p localipc.ListSessionsParams) (localipc.ListSessionsResult, error) {
	result, _, err := query[localipc.ListSessionsResult](ctx, c, localipc.ListSessions, p)
	if err == nil && !result.Matches(p) {
		return localipc.ListSessionsResult{}, localipc.Error{Code: "protocol_error"}
	}
	return result, workspaceIndexError(err)
}

func (c *Client) ModelUsage(ctx context.Context, p localipc.ModelUsageParams) (localipc.ModelUsagePage, error) {
	result, _, err := query[localipc.ModelUsagePage](ctx, c, localipc.ModelUsage, p)
	return result, workspaceIndexError(err)
}

func (c *Client) ProfileUsage(ctx context.Context, p localipc.ProfileUsageParams) (localipc.UsagePage, error) {
	result, _, err := query[localipc.UsagePage](ctx, c, localipc.ProfileUsage, p)
	return result, workspaceIndexError(err)
}

func (c *Client) ListWorkflowRuns(ctx context.Context, p localipc.ListWorkflowRunsParams) (localipc.WorkflowRunsPage, error) {
	result, _, err := query[localipc.WorkflowRunsPage](ctx, c, localipc.ListWorkflowRuns, p)
	return result, workspaceIndexError(err)
}

func (c *Client) ListWorkflowSessions(ctx context.Context, p localipc.ListWorkflowSessionsParams) (localipc.WorkflowSessionsPage, error) {
	result, _, err := query[localipc.WorkflowSessionsPage](ctx, c, localipc.ListWorkflowSessions, p)
	return result, workspaceIndexError(err)
}

// Paths and titles can appear in peer diagnostics and transport errors.
func workspaceIndexError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	}
	problem, _ := err.(localipc.Error)
	return localipc.SafeIndexError(problem)
}
