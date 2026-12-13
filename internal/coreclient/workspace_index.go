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

// Paths and titles can appear in peer diagnostics and transport errors.
func workspaceIndexError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	}
	problem, _ := err.(localipc.Error)
	switch problem.Code {
	case "unsupported_command", "instance_changed", "protocol_error", "invalid_workspace",
		"core_closing", "storage_error", "invalid_result", "receipt_too_large":
	default:
		problem.Code = "command_failed"
	}
	return localipc.Error{RequestID: problem.RequestID, Code: problem.Code}
}
