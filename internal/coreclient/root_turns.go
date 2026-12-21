package coreclient

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// TurnUsage returns one page of calls and the summary for the same fixed turn.
func (c *Client) TurnUsage(ctx context.Context, p localipc.TurnUsageParams) (localipc.TurnUsageResult, error) {
	result, _, err := query[localipc.TurnUsageResult](ctx, c, localipc.TurnUsage, p)
	if err == nil && !result.Matches(p) {
		return localipc.TurnUsageResult{}, localipc.Error{Code: "protocol_error"}
	}
	return result, historyError(err)
}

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
	p.ToolCalls = c.ToolCallsNegotiated()
	p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering = h.Supports(localipc.GroupCore), h.Supports(localipc.GroupProfiles), h.Supports(localipc.GroupCore)
	result, _, err := query[localipc.RootTurnItemsResult](ctx, c, localipc.RootTurnItems, p)
	if err == nil && !result.Matches(p) {
		return localipc.RootTurnItemsResult{}, localipc.Error{Code: "protocol_error"}
	}
	return result, historyError(err)
}
