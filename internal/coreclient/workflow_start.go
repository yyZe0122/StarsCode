package coreclient

import (
	"context"
	"net"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// WorkflowStart starts a new tree and returns the client carrying its receipt.
func (c *Client) WorkflowStart(ctx context.Context, p localipc.WorkflowStartParams) (localipc.StartTurnResult, *Client, error) {
	p.SeedAttachment = copyOptional(p.SeedAttachment)
	p.PermissionIntents = slices.Clone(p.PermissionIntents)
	v, next, err := write[localipc.StartTurnResult](ctx, c, localipc.WorkflowStart, p)
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return v, next, err
	}
	problem, _ := err.(localipc.Error)
	return v, next, localipc.SafeWorkflowStartError(problem)
}
