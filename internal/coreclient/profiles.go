package coreclient

import (
	"context"
	"net"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (c *Client) ProfilesList(ctx context.Context, p localipc.ProfilesListParams) (localipc.ProfilesListResult, error) {
	v, _, err := query[localipc.ProfilesListResult](ctx, c, localipc.ProfilesList, p)
	return v, profileError(err)
}

func (c *Client) ProfileGet(ctx context.Context, p localipc.ProfileGetParams) (localipc.ProfileGetResult, error) {
	v, _, err := query[localipc.ProfileGetResult](ctx, c, localipc.ProfileGet, p)
	return v, profileError(err)
}

func (c *Client) ProfileSave(ctx context.Context, p localipc.ProfileSaveParams) (localipc.ProfileWriteResult, *Client, error) {
	// A redial may run after the caller has changed the original template.
	p.Profile.Fallbacks = slices.Clone(p.Profile.Fallbacks)
	p.Profile.PermissionCeiling = slices.Clone(p.Profile.PermissionCeiling)
	p.Profile.InputModalities = slices.Clone(p.Profile.InputModalities)
	p.Profile.OutputModalities = slices.Clone(p.Profile.OutputModalities)
	return c.writeProfile(ctx, localipc.ProfileSave, p)
}

func (c *Client) ProfileArchive(ctx context.Context, p localipc.ProfileArchiveParams) (localipc.ProfileWriteResult, *Client, error) {
	return c.writeProfile(ctx, localipc.ProfileArchive, p)
}

func (c *Client) ProfileDelete(ctx context.Context, p localipc.ProfileDeleteParams) (localipc.ProfileWriteResult, *Client, error) {
	return c.writeProfile(ctx, localipc.ProfileDelete, p)
}

func (c *Client) writeProfile(ctx context.Context, method string, p any) (localipc.ProfileWriteResult, *Client, error) {
	v, next, err := write[localipc.ProfileWriteResult](ctx, c, method, p)
	return v, next, profileError(err)
}

// Transport and peer errors can both contain private request data.
func profileError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	}
	problem, _ := err.(localipc.Error)
	return localipc.SafeProfileError(problem)
}
