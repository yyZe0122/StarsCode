package coreclient

import (
	"context"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// RenameRoot returns the client carrying the confirmed rename receipt.
func (c *Client) RenameRoot(ctx context.Context, p localipc.RenameRootParams) (*Client, error) {
	return c.manageSession(ctx, localipc.RenameRoot, p)
}

// DeleteRoot returns the client carrying the completed deletion receipt.
func (c *Client) DeleteRoot(ctx context.Context, p localipc.DeleteRootParams) (*Client, error) {
	return c.manageSession(ctx, localipc.DeleteRoot, p)
}

func (c *Client) SetRootArchived(ctx context.Context, p localipc.SetRootArchivedParams) (*Client, error) {
	return c.manageSession(ctx, localipc.SetRootArchived, p)
}

func (c *Client) SetRootPinned(ctx context.Context, p localipc.SetRootPinnedParams) (*Client, error) {
	return c.manageSession(ctx, localipc.SetRootPinned, p)
}

func (c *Client) ResolveRootRun(ctx context.Context, p localipc.ResolveRootRunParams) (*Client, error) {
	return c.manageSession(ctx, localipc.ResolveRootRun, p)
}

func (c *Client) manageSession(ctx context.Context, method string, params any) (*Client, error) {
	_, next, err := write[localipc.Empty](ctx, c, method, params)
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return next, err
	}
	// Peer and transport diagnostics may include a title or workspace path.
	problem, _ := err.(localipc.Error)
	return nil, localipc.SafeSessionManageError(problem)
}
