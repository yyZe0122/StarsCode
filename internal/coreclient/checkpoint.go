package coreclient

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (c *Client) TurnDiff(ctx context.Context, p localipc.CheckpointParams) (localipc.CheckpointResult, error) {
	r, _, err := query[localipc.CheckpointResult](ctx, c, localipc.TurnDiff, p)
	return r, err
}

func (c *Client) RewindPreview(ctx context.Context, p localipc.CheckpointParams) (localipc.CheckpointResult, error) {
	r, _, err := query[localipc.CheckpointResult](ctx, c, localipc.RewindPreview, p)
	return r, err
}

func (c *Client) RewindApply(ctx context.Context, p localipc.CheckpointParams) (localipc.CheckpointResult, *Client, error) {
	return write[localipc.CheckpointResult](ctx, c, localipc.RewindApply, p)
}

func (c *Client) WorkflowGatePreview(ctx context.Context, p localipc.CheckpointParams) (localipc.CheckpointResult, error) {
	r, _, err := query[localipc.CheckpointResult](ctx, c, localipc.WorkflowGatePreview, p)
	return r, err
}

func (c *Client) WorkflowGateAnswer(ctx context.Context, p localipc.CheckpointParams) (localipc.CheckpointResult, *Client, error) {
	return write[localipc.CheckpointResult](ctx, c, localipc.WorkflowGateAnswer, p)
}
