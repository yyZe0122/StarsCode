package coreclient

import (
	"context"
	"maps"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// WorkflowDecide submits one decision and returns the client carrying its receipt.
func (c *Client) WorkflowDecide(ctx context.Context, p localipc.WorkflowDecideParams) (*Client, error) {
	// Keep the original typed arguments across a possible receipt retry.
	p.Args.MaxTotalAttempts = copyOptional(p.Args.MaxTotalAttempts)
	p.Args.MaxRetries = maps.Clone(p.Args.MaxRetries)
	p.Args.MaxReworks = maps.Clone(p.Args.MaxReworks)
	return c.workflowControl(ctx, localipc.WorkflowDecide, p)
}

// WorkflowResolveRun records a human-confirmed outcome for an unresolved run.
func (c *Client) WorkflowResolveRun(ctx context.Context, p localipc.WorkflowResolveRunParams) (*Client, error) {
	return c.workflowControl(ctx, localipc.WorkflowResolveRun, p)
}

// WorkflowSupplement appends a requirement against the observed graph version.
func (c *Client) WorkflowSupplement(ctx context.Context, p localipc.WorkflowSupplementParams) (*Client, error) {
	return c.workflowControl(ctx, localipc.WorkflowSupplement, p)
}

func (c *Client) workflowControl(ctx context.Context, method string, params any) (*Client, error) {
	_, next, err := write[localipc.Empty](ctx, c, method, params)
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return next, err
	}
	problem, _ := err.(localipc.Error)
	return nil, localipc.SafeWorkflowControlError(problem)
}
