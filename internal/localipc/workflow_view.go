package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type workflowsViewHost interface {
	WorkflowView(context.Context, WorkflowViewParams) (WorkflowViewResult, error)
	WorkflowSubscribe(context.Context, WorkflowSubscribeParams) (WorkflowStream, error)
}

// The host joins history and live updates at registration. Next must unblock
// on cancellation and return cursor_expired if the retained prefix runs out.
type WorkflowStream interface {
	Next(context.Context) (WorkflowDelta, error)
}

func workflowViewMethod(method string) bool {
	return method == WorkflowView || method == WorkflowSubscribe
}

func validWorkflowKey(key string) bool {
	if key == "graph" || key == "state" || key == "pending" {
		return true
	}
	kind, id, ok := strings.Cut(key, "/")
	return ok && (kind == "node" || kind == "edge") && driver.ValidProfileID(id)
}

func decodeWorkflowViewParams(method string, raw json.RawMessage) (any, error) {
	var p WorkflowViewParams
	o, err := parseObject(raw)
	if err != nil || o.take("workspace", (*unicodeText)(&p.Workspace)) != nil ||
		strings.TrimSpace(p.Workspace) == "" || strings.ContainsRune(p.Workspace, 0) ||
		o.take("tree_id", &p.TreeID) != nil || !hexIDPattern.MatchString(p.TreeID) {
		return nil, errWorkflowParams
	}
	if method == WorkflowSubscribe {
		s := WorkflowSubscribeParams{Workspace: p.Workspace, TreeID: p.TreeID}
		if o.decode(map[string]any{"after_state_seq": (*wireSequence)(&s.AfterStateSeq)}, nil) != nil {
			return nil, errWorkflowParams
		}
		return s, nil
	}
	if len(o) != 0 && (o.decode(map[string]any{"head_seq": (*wireSequence)(&p.HeadSeq), "after_key": (*unicodeText)(&p.AfterKey)}, nil) != nil ||
		p.HeadSeq == 0 || !validWorkflowKey(p.AfterKey)) {
		return nil, errWorkflowParams
	}
	return p, nil
}

// Retain the requested boundary without retaining the workspace path.
type workflowViewReply struct {
	treeID    string
	head      int64
	after     string
	subscribe bool
}

func (p WorkflowViewParams) viewReply() workflowViewReply {
	return workflowViewReply{treeID: p.TreeID, head: p.HeadSeq, after: p.AfterKey}
}

func (p WorkflowSubscribeParams) viewReply() workflowViewReply {
	return workflowViewReply{treeID: p.TreeID, head: p.AfterStateSeq, subscribe: true}
}

func (want workflowViewReply) matches(value any) bool {
	switch v := value.(type) {
	case WorkflowViewResult:
		page := v.WorkflowView
		return !want.subscribe && page.TreeID == want.treeID && (want.head == 0 || page.HeadSeq == want.head) &&
			len(page.Items) > 0 && page.Items[0].Key > want.after
	case WorkflowSubscribeResult:
		s := v.WorkflowSubscription
		return want.subscribe && s.TreeID == want.treeID && s.AfterStateSeq == want.head
	}
	return false
}

func workflowViewError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrFrameSize) {
		return CommandError("cursor_expired")
	}
	var code CommandError
	errors.As(err, &code)
	switch code {
	case errInvalidWorkspace, "not_found", "cursor_ahead", "cursor_expired", "invalid_cursor",
		"storage_error", "core_closing", "instance_changed", "receipt_too_large", "invalid_result",
		"protocol_error", "unsupported_command", "request_id_conflict", "idempotency_full":
		return code
	}
	return CommandError("command_failed")
}

func (c *serverConn) dispatchWorkflowView(ctx context.Context, req Request) error {
	params, err := decodeWorkflowViewParams(req.Method, req.Params.(json.RawMessage))
	if err != nil {
		return err
	}
	if p, ok := params.(WorkflowViewParams); ok {
		c.readProjection(ctx, req.RequestID, p.TreeID, "not_found", func(ctx context.Context, _ *historyReply) (any, error) {
			v, err := c.server.host.(workflowsViewHost).WorkflowView(ctx, p)
			if err == nil && !p.viewReply().matches(v) {
				return nil, CommandError("invalid_result")
			}
			return v, workflowViewError(err)
		})
	} else {
		req.Params = params
		c.dispatchSubscription(ctx, req)
	}
	return nil
}

// WorkflowViewSize includes the length header and the longest request ID.
func WorkflowViewSize(p WorkflowPage) (int, error) {
	raw, err := EncodeFrame(Result{RequestID: largestSubscriptionID, Value: WorkflowViewResult{p}})
	return len(raw), err
}

// WorkflowDeltaSize accounts for a complete frame with the longest subscriber ID.
func WorkflowDeltaSize(d WorkflowDelta) (int, error) {
	raw, err := EncodeFrame(WorkflowDeltaFrame{SubscriptionID: largestSubscriptionID, WorkflowDelta: d})
	return len(raw), err
}
