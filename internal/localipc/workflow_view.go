package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	WorkflowsView     = "workflows_view"
	WorkflowView      = "workflow_view"
	WorkflowSubscribe = "workflow_subscribe"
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

type WorkflowViewParams struct {
	Workspace string `json:"workspace"`
	TreeID    string `json:"tree_id"`
	HeadSeq   int64  `json:"head_seq,omitempty,string"`
	AfterKey  string `json:"after_key,omitempty"`
}

type WorkflowViewResult struct {
	WorkflowView WorkflowPage `json:"workflow_view"`
}

type WorkflowPage struct {
	TreeID       string         `json:"tree_id"`
	HeadSeq      int64          `json:"head_seq,string"`
	StateSeq     int64          `json:"state_seq,string"`
	Items        []WorkflowItem `json:"items"`
	NextAfterKey string         `json:"next_after_key,omitempty"`
}

type WorkflowSubscribeParams struct {
	Workspace     string `json:"workspace"`
	TreeID        string `json:"tree_id"`
	AfterStateSeq int64  `json:"after_state_seq,string"`
}

type WorkflowSubscribeResult struct {
	WorkflowSubscription WorkflowSubscription `json:"workflow_subscription"`
}

type WorkflowSubscription struct {
	SubscriptionID string `json:"subscription_id"`
	TreeID         string `json:"tree_id"`
	AfterStateSeq  int64  `json:"after_state_seq,string"`
}

// A delta replaces whole items at a single committed boundary. StateSeq can
// skip physical log entries. Only PrevStateSeq links it to a previous view.
type WorkflowDelta struct {
	TreeID       string         `json:"tree_id"`
	PrevStateSeq int64          `json:"prev_state_seq,string"`
	StateSeq     int64          `json:"state_seq,string"`
	Changes      []WorkflowItem `json:"changes"`
}

type WorkflowDeltaFrame struct {
	SubscriptionID string `json:"subscription_id"`
	WorkflowDelta
}

func (WorkflowDeltaFrame) frameKind() string { return "workflow_delta" }

// Keys are graph, state, node/<id>, edge/<id> and pending. A frozen graph
// already fits one committed row. Each node carries only artifact references,
// so replacing it also removes old inputs and outputs in the same update.
type WorkflowItem struct {
	Key     string                   `json:"key"`
	Graph   *workflow.ExecutionGraph `json:"graph,omitempty"`
	State   *WorkflowState           `json:"state,omitempty"`
	Node    *WorkflowNode            `json:"node,omitempty"`
	Edge    *WorkflowEdge            `json:"edge,omitempty"`
	Pending *WorkflowPending         `json:"pending,omitempty"`
	Deleted bool                     `json:"deleted,omitempty"`
}

type WorkflowState struct {
	RunID             string `json:"run_id,omitempty"`
	InFlight          string `json:"in_flight,omitempty"`
	TotalAttempts     int    `json:"total_attempts"`
	RemainingAttempts int    `json:"remaining_attempts"`
	CanSeed           bool   `json:"can_seed"`
	CanComplete       bool   `json:"can_complete"`
	CompleteRequested bool   `json:"complete_requested"`
	Completed         bool   `json:"completed"`
	Terminated        bool   `json:"terminated"`
}

type WorkflowNode struct {
	NodeID           string            `json:"node_id"`
	Status           string            `json:"status"`
	Valid            bool              `json:"valid"`
	RunID            string            `json:"run_id,omitempty"`
	TaskID           string            `json:"task_id,omitempty"`
	AdmissionSeq     int64             `json:"admission_seq,omitempty,string"`
	AttemptNo        int               `json:"attempt_no"`
	Retries          int               `json:"retries"`
	RemainingRetries int               `json:"remaining_retries"`
	Ready            bool              `json:"ready"`
	Unmet            bool              `json:"unmet"`
	CancelRequested  bool              `json:"cancel_requested"`
	InteractionID    string            `json:"interaction_id,omitempty"`
	Review           string            `json:"review,omitempty"`
	ReviewSeq        int64             `json:"review_seq,omitempty,string"`
	Inputs           []workflow.Input  `json:"inputs,omitempty"`
	Outputs          []workflow.Output `json:"outputs,omitempty"`
	OutputAttemptNo  int               `json:"output_attempt_no,omitempty"`
}

type WorkflowEdge struct {
	EdgeID           string `json:"edge_id"`
	Traversed        bool   `json:"traversed"`
	Reworks          int    `json:"reworks"`
	RemainingReworks int    `json:"remaining_reworks"`
	ReviewSeq        int64  `json:"review_seq,omitempty,string"`
}

type WorkflowPending struct {
	Kind      string   `json:"kind"`
	PendingID string   `json:"pending_id"`
	RunID     string   `json:"run_id"`
	Reason    string   `json:"reason,omitempty"`
	NodeID    string   `json:"node_id,omitempty"`
	EdgeID    string   `json:"edge_id,omitempty"`
	AttemptNo int      `json:"attempt_no,omitempty"`
	ReviewSeq int64    `json:"review_seq,omitempty,string"`
	Actions   []string `json:"actions"`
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
		c.readCommand(req.RequestID, func() (any, error) {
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
