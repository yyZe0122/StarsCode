package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// ListRoots queries the activity of committed roots in a workspace.
func (c *Core) ListRoots(ctx context.Context, params localipc.ListRootsParams) (localipc.ListRootsResult, error) {
	const limit = 50
	rows, partial, err := c.recentRoots(ctx, params.Workspace, false, limit+1)
	if err != nil {
		return localipc.ListRootsResult{}, err
	}
	return localipc.ListRootsResult{Roots: rows[:min(len(rows), limit)], Truncated: len(rows) > limit, Partial: partial}, nil
}
