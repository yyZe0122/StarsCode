package coreclient

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// RootTurns returns complete root turns at a fixed committed head.
func (c *Client) RootTurns(ctx context.Context, p localipc.RootTurnsParams) (localipc.RootTurnsResult, error) {
	p.BeforeStartSeq, p.Limit = copyOptional(p.BeforeStartSeq), copyOptional(p.Limit)
	h := c.Negotiated()
	p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering = h.Supports(localipc.GroupCore), h.Supports(localipc.GroupProfiles), h.Supports(localipc.GroupCore)
	result, _, err := query[localipc.RootTurnsResult](ctx, c, localipc.RootTurns, p)
	if err == nil && !result.Matches(p) {
		return localipc.RootTurnsResult{}, localipc.Error{Code: "protocol_error"}
	}
	return result, historyError(err)
}

// RootTurnItems follows a byte cursor within the authorized section of one turn.
func (c *Client) RootTurnItems(ctx context.Context, p localipc.RootTurnItemsParams) (localipc.RootTurnItemsResult, error) {
	h := c.Negotiated()
	p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering = h.Supports(localipc.GroupCore), h.Supports(localipc.GroupProfiles), h.Supports(localipc.GroupCore)
	result, _, err := query[localipc.RootTurnItemsResult](ctx, c, localipc.RootTurnItems, p)
	if err == nil && !result.Matches(p) {
		return localipc.RootTurnItemsResult{}, localipc.Error{Code: "protocol_error"}
	}
	return result, historyError(err)
}
