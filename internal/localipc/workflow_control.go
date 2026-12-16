package localipc

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	WorkflowsControl   = "workflows_control"
	WorkflowDecide     = "workflow_decide"
	WorkflowResolveRun = "workflow_resolve_run"
)

type workflowsControlHost interface {
	WorkflowDecide(WorkflowDecideParams) error
	WorkflowResolveRun(WorkflowResolveRunParams) error
}

func workflowControlMethod(method string) bool {
	return method == WorkflowDecide || method == WorkflowResolveRun
}

type WorkflowDecideParams struct {
	PromptLanguage   promptlang.Language  `json:"prompt_language,omitempty"`
	Workspace        string               `json:"workspace"`
	TreeID           string               `json:"tree_id"`
	PendingID        string               `json:"pending_id"`
	ExpectedStateSeq int64                `json:"expected_state_seq,string"`
	Action           string               `json:"action"`
	Args             WorkflowDecisionArgs `json:"args"`

	NoProfileCandidates bool `json:"-"` // Only the deciding connection can authorize the next run.
}

// WorkflowDecisionArgs carries the user's next input. Only the host creates
// the immutable copy and its digest for the committed control record.
type WorkflowDecisionArgs struct {
	NodeID           string         `json:"node_id,omitempty"`
	EdgeID           string         `json:"edge_id,omitempty"`
	ReviewSeq        int64          `json:"review_seq,omitempty,string"`
	MaxTotalAttempts *int           `json:"max_total_attempts,omitempty"`
	MaxRetries       map[string]int `json:"max_retries,omitzero"`
	MaxReworks       map[string]int `json:"max_reworks,omitzero"`
	Model            string         `json:"model,omitempty"`
	Input            string         `json:"input,omitempty"`
}

type WorkflowResolveRunParams struct {
	Workspace        string `json:"workspace"`
	TreeID           string `json:"tree_id"`
	RunID            string `json:"run_id"`
	PendingID        string `json:"pending_id"`
	ExpectedStateSeq int64  `json:"expected_state_seq,string"`
	State            string `json:"state"`
	Confirmed        bool   `json:"confirmed"`
	Terminate        bool   `json:"terminate,omitempty"`
}

func decodeWorkflowControlParams(method string, raw json.RawMessage) (any, error) {
	var p WorkflowDecideParams
	o, err := parseObject(raw)
	if err != nil || o.take("workspace", (*unicodeText)(&p.Workspace)) != nil ||
		strings.TrimSpace(p.Workspace) == "" || strings.ContainsRune(p.Workspace, 0) ||
		o.take("tree_id", &p.TreeID) != nil || !hexIDPattern.MatchString(p.TreeID) ||
		o.take("pending_id", &p.PendingID) != nil || !hexIDPattern.MatchString(p.PendingID) ||
		o.take("expected_state_seq", (*wireSequence)(&p.ExpectedStateSeq)) != nil || p.ExpectedStateSeq <= 0 {
		return nil, errWorkflowParams
	}
	switch method {
	case WorkflowDecide:
		var args json.RawMessage
		if o.decode(map[string]any{"action": &p.Action, "args": &args}, map[string]any{"prompt_language": &p.PromptLanguage}) != nil ||
			!p.Args.decode(p.Action, args) {
			return nil, errWorkflowParams
		}
		return p, nil
	case WorkflowResolveRun:
		r := WorkflowResolveRunParams{
			Workspace: p.Workspace, TreeID: p.TreeID, PendingID: p.PendingID, ExpectedStateSeq: p.ExpectedStateSeq,
		}
		if o.decode(map[string]any{"run_id": &r.RunID, "state": &r.State, "confirmed": &r.Confirmed},
			map[string]any{"terminate": &r.Terminate}) != nil || !hexIDPattern.MatchString(r.RunID) ||
			!r.Confirmed || r.State != "failed" && r.State != "cancelled" {
			return nil, errWorkflowParams
		}
		return r, nil
	}
	return nil, errWorkflowParams
}

func (a *WorkflowDecisionArgs) decode(action string, raw json.RawMessage) bool {
	o, err := parseObject(raw)
	if err != nil {
		return false
	}
	switch action {
	case "continue", "terminate":
		return len(o) == 0
	case "redirect":
		if o["node_id"] != nil {
			return o.decode(map[string]any{"node_id": (*unicodeText)(&a.NodeID)}, nil) == nil && driver.ValidProfileID(a.NodeID)
		}
		return o.decode(map[string]any{"edge_id": (*unicodeText)(&a.EdgeID), "review_seq": (*wireSequence)(&a.ReviewSeq)}, nil) == nil &&
			driver.ValidProfileID(a.EdgeID) && a.ReviewSeq > 0
	case "amend":
		if len(o) == 0 || o.decode(nil, map[string]any{
			"max_total_attempts": &a.MaxTotalAttempts, "max_retries": (*workflowLimits)(&a.MaxRetries),
			"max_reworks": (*workflowLimits)(&a.MaxReworks), "node_id": (*unicodeText)(&a.NodeID),
			"model": (*unicodeText)(&a.Model), "input": (*unicodeText)(&a.Input),
		}) != nil {
			return false
		}
		if n := a.MaxTotalAttempts; n != nil && (*n < 1 || *n > 1024) {
			return false
		}
		if _, _, ok := driver.SplitModelRef(a.Model); o["model"] != nil && !ok {
			return false
		}
		if o["input"] != nil && (strings.TrimSpace(a.Input) == "" || len(a.Input) > workflow.MaxPublicationBytes) {
			return false
		}
		if o["model"] != nil || o["input"] != nil {
			return driver.ValidProfileID(a.NodeID)
		}
		return o["node_id"] == nil
	}
	return false
}

// Parse each entry explicitly so repeated IDs and null limits cannot be
// collapsed into a different decision before computing the receipt signature.
type workflowLimits map[string]int

func (limits *workflowLimits) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || len(o) == 0 || !driver.ValidJSONUnicode(raw) {
		return errWorkflowParams
	}
	values := make(workflowLimits, len(o))
	for id, value := range o {
		var n int
		if !driver.ValidProfileID(id) || decodeField(id, value, &n) != nil || n < 1 || n > 8 {
			return errWorkflowParams
		}
		values[id] = n
	}
	*limits = values
	return nil
}

func workflowControlError(err error) error {
	var code CommandError
	if errors.As(err, &code) && (code == "workflow_decision_conflict" || code == "instance_changed") {
		return code
	}
	return workflowStartError(err)
}

// SafeWorkflowControlError keeps only stable decision and admission codes.
func SafeWorkflowControlError(e Error) Error {
	if e.Code == "workflow_decision_conflict" {
		return Error{RequestID: e.RequestID, Code: e.Code}
	}
	return SafeWorkflowStartError(e)
}
