package coreclient

import (
	"context"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// ProfilePreflight checks one reference against the current Core without
// starting a turn. Like other queries it never redials on disconnect.
func (c *Client) ProfilePreflight(ctx context.Context, p localipc.ProfilePreflightParams) (localipc.ProfilePreflightResult, error) {
	v, _, err := query[localipc.ProfilePreflightResult](ctx, c, localipc.ProfilePreflight, p)
	return v, profileUseError(err)
}

func profileUseError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	}
	problem, _ := err.(localipc.Error)
	return localipc.SafeProfileUseError(problem)
}
