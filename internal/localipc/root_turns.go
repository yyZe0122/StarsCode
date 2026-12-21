package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

const (
	RootTurnsMaxLimit = 32
)

type rootTurnsHost interface {
	RootTurns(context.Context, RootTurnsParams) (RootTurnsResult, error)
	RootTurnItems(context.Context, RootTurnItemsParams) (RootTurnItemsResult, error)
}

func (p RootTurnsParams) PageLimit() int {
	if p.RunID != "" {
		return 1
	}
	if p.Limit != nil {
		return *p.Limit
	}
	return 8
}

func rootTurnsMethod(method string) bool {
	return method == RootTurns || method == RootTurnItems || method == TurnUsage
}

func allowsRootTurns(caps []string) bool { return slices.Contains(caps, GroupCore) }

func decodeRootTurnsParams(o object) (RootTurnsParams, error) {
	var p RootTurnsParams
	var before *wireSequence
	if o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "head_seq": (*wireSequence)(&p.HeadSeq),
	}, map[string]any{
		"before_start_seq": &before, "run_id": &p.RunID, "limit": &p.Limit,
		"include_input": &p.IncludeInput, "include_media": &p.IncludeMedia,
	}) != nil || p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) ||
		o["run_id"] != nil && (!hexIDPattern.MatchString(p.RunID) || before != nil || p.Limit != nil) ||
		p.Limit != nil && (*p.Limit < 1 || *p.Limit > RootTurnsMaxLimit) {
		return RootTurnsParams{}, errors.New("localipc: invalid root_turns parameters")
	}
	// Check numeric bounds only after Core has verified workspace ownership.
	p.BeforeStartSeq = (*int64)(before)
	return p, nil
}

func decodeRootTurnItemsParams(o object) (RootTurnItemsParams, error) {
	var p RootTurnItemsParams
	if o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "head_seq": (*wireSequence)(&p.HeadSeq),
		"run_id": &p.RunID, "section": &p.Section, "item_index": (*wireSequence)(&p.ItemIndex), "offset": (*wireSequence)(&p.Offset),
	}, map[string]any{"include_input": &p.IncludeInput}) != nil ||
		p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) || !hexIDPattern.MatchString(p.RunID) ||
		p.Section != "body" && (p.Section != "process" || p.IncludeInput) {
		return RootTurnItemsParams{}, errors.New("localipc: invalid root_turn_items parameters")
	}
	return p, nil
}

func (c *serverConn) dispatchRootTurns(ctx context.Context, req Request) error {
	raw, ok := req.Params.(json.RawMessage)
	if req.Method == TurnUsage {
		if !ok {
			return ErrFrameSize
		}
		return c.dispatchTurnUsage(ctx, req.RequestID, raw)
	}
	if !allowsRootTurns(c.capabilities) || missingHistoryCapability(raw,
		true,
		req.Method == RootTurnItems || allowsField(c.capabilities, req.Method, "include_media")) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	if !ok {
		return ErrFrameSize
	}
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	host := c.server.host.(rootTurnsHost)
	fallback, steering := slices.Contains(c.capabilities, GroupCore), allowsSteering(c.capabilities)
	if req.Method == RootTurns {
		p, err := decodeRootTurnsParams(o)
		if err != nil {
			return err
		}
		p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering = fallback, c.profileCandidates, steering
		c.readHistory(ctx, req.RequestID, p.TreeID, func(ctx context.Context) (any, error) {
			result, err := host.RootTurns(ctx, p)
			if err == nil && !result.Matches(p) {
				return nil, CommandError("invalid_result")
			}
			return result, historyError(err)
		})
		return nil
	}
	p, err := decodeRootTurnItemsParams(o)
	if err != nil {
		return err
	}
	p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering = fallback, c.profileCandidates, steering
	p.ToolCalls = c.toolCalls
	c.readHistory(ctx, req.RequestID, p.TreeID, func(ctx context.Context) (any, error) {
		result, err := host.RootTurnItems(ctx, p)
		if err == nil && !result.Matches(p) {
			return nil, CommandError("invalid_result")
		}
		return result, historyError(err)
	})
	return nil
}

// Retain an immutable expectation for each reply. Neither the workspace nor
// client-supplied display grants are part of this connection's authority.
func (c *Client) rootTurnsExpectation(id, method string, params any) (any, error) {
	h := c.ack
	unsupported := Error{RequestID: id, Code: "unsupported_command"}
	if !h.Supports(GroupCore) {
		return nil, unsupported
	}
	if method == TurnUsage {
		var want TurnUsageParams
		err := checkTypedRequestParams(params, func(p TurnUsageParams) error {
			p.Workspace = ""
			want = p
			return nil
		})
		return want, err
	}
	input := h.Supports(GroupCore)
	if method == RootTurns {
		var want RootTurnsParams
		err := checkTypedRequestParams(params, func(p RootTurnsParams) error {
			if p.IncludeInput && !input || p.IncludeMedia && !(allowsField(h.Capabilities, method, "include_media")) {
				return unsupported
			}
			p.Workspace = ""
			p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering = h.Supports(GroupCore), h.Supports(GroupProfiles), h.Supports(GroupCore)
			if p.Limit != nil {
				p.Limit = new(*p.Limit)
			}
			if p.BeforeStartSeq != nil {
				p.BeforeStartSeq = new(*p.BeforeStartSeq)
			}
			want = p
			return nil
		})
		return want, err
	}
	var want RootTurnItemsParams
	err := checkTypedRequestParams(params, func(p RootTurnItemsParams) error {
		if p.IncludeInput && !input {
			return unsupported
		}
		p.Workspace = ""
		p.ToolCalls = c.toolCalls.Load()
		p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering = h.Supports(GroupCore), h.Supports(GroupProfiles), h.Supports(GroupCore)
		want = p
		return nil
	})
	return want, err
}

func (c *Client) RootTurns(id string, params RootTurnsParams) error {
	return c.Send(id, RootTurns, params)
}

func (c *Client) RootTurnItems(id string, params RootTurnItemsParams) error {
	return c.Send(id, RootTurnItems, params)
}
