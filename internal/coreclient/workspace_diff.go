package coreclient

import (
	"context"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// WorkspaceDiff queries the current connection once, without write recovery.
func (c *Client) WorkspaceDiff(ctx context.Context, p localipc.WorkspaceDiffParams) (localipc.WorkspaceDiffResult, error) {
	v, _, err := query[localipc.WorkspaceDiffResult](ctx, c, localipc.WorkspaceDiff, p)
	return v, workspaceGitError(err)
}

func (c *Client) WorkspaceGitSummary(ctx context.Context, p localipc.WorkspaceGitSummaryParams) (localipc.WorkspaceGitSummaryResult, error) {
	v, _, err := query[localipc.WorkspaceGitSummaryResult](ctx, c, localipc.WorkspaceGitSummary, p)
	return v, workspaceGitError(err)
}

func workspaceGitError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	}
	problem, _ := err.(localipc.Error)
	return localipc.SafeWorkspaceDiffError(problem)
}
