package localipc

import (
	"cmp"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type WorkflowsListResult struct {
	Workflows   []WorkflowSummary `json:"workflows"`
	Truncated   bool              `json:"truncated"`
	NextAfterID string            `json:"next_after_id,omitempty"`
}

type WorkflowSummary struct {
	WorkflowID  string                    `json:"workflow_id"`
	DisplayName string                    `json:"display_name"`
	Scope       driver.Scope              `json:"scope"`
	Revision    string                    `json:"revision"`
	State       workflow.State            `json:"state"`
	Shadows     []driver.Scope            `json:"shadows,omitempty"`
	ShadowedBy  driver.Scope              `json:"shadowed_by,omitempty"`
	Diagnostic  *workflow.ValidationError `json:"diagnostic,omitempty"`
}

type WorkflowGetResult struct {
	Scope      driver.Scope              `json:"scope"`
	Revision   string                    `json:"revision"`
	Workflow   workflow.WorkflowV1       `json:"workflow"`
	Diagnostic *workflow.ValidationError `json:"diagnostic,omitempty"`
}

type WorkflowWriteResult struct {
	WorkflowWrite WorkflowWriteReceipt `json:"workflow_write"`
}

type WorkflowWriteReceipt struct {
	Scope      driver.Scope   `json:"scope"`
	WorkflowID string         `json:"workflow_id"`
	Revision   string         `json:"revision"`
	State      workflow.State `json:"state,omitempty"`
}

type WorkflowPreflightResult struct {
	Ref   workflow.Ref            `json:"workflow_ref"`
	Basis string                  `json:"basis"`
	Nodes []WorkflowNodePreflight `json:"nodes"`
}

type WorkflowNodePreflight struct {
	Failure *providerapi.Failure `json:"failure,omitempty"`
	NodeID  string               `json:"node_id"`
	Driver  string               `json:"driver,omitempty"`
	State   string               `json:"state"`
	Reason  string               `json:"reason"`
}

var errWorkflowResult = errors.New("localipc: invalid workflow result")

func (v WorkflowsListResult) MarshalJSON() ([]byte, error) {
	if v.Workflows == nil {
		v.Workflows = []WorkflowSummary{}
	}
	type page WorkflowsListResult
	return json.Marshal(page(v))
}

func (s *WorkflowSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var row WorkflowSummary
	if err != nil || !takeWorkflowDiagnostic(o, &row.Diagnostic) || o.decode(map[string]any{
		"workflow_id": (*unicodeText)(&row.WorkflowID), "display_name": (*unicodeText)(&row.DisplayName),
		"scope": &row.Scope, "revision": &row.Revision, "state": &row.State,
	}, map[string]any{"shadows": &row.Shadows, "shadowed_by": &row.ShadowedBy}) != nil ||
		o["shadows"] != nil && len(row.Shadows) == 0 || o["shadowed_by"] != nil && row.ShadowedBy == "" {
		return errWorkflowResult
	}
	*s = row
	return nil
}

func (v WorkflowsListResult) validate() error {
	var last string
	for _, row := range v.Workflows {
		if err := checkFrameStrings(row.DisplayName); err != nil {
			return err
		}
		layers := ProfileSummary{Scope: row.Scope, State: row.State, Shadows: row.Shadows, ShadowedBy: row.ShadowedBy}
		if row.WorkflowID <= last || !driver.ValidProfileID(row.WorkflowID) || !driver.ValidProfileRevision(row.Revision) ||
			!row.Scope.Valid() || strings.TrimSpace(row.DisplayName) == "" || !layers.validLayers() ||
			row.Diagnostic != nil && !validWorkflowDiagnostic(row.Diagnostic) {
			return errWorkflowResult
		}
		last = row.WorkflowID
	}
	return checkIndexPage(len(v.Workflows), v.Truncated, last, v.NextAfterID)
}

func (n *WorkflowNodePreflight) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var node WorkflowNodePreflight
	if err != nil || o.decode(map[string]any{"node_id": (*unicodeText)(&node.NodeID), "state": &node.State, "reason": &node.Reason},
		map[string]any{"driver": &node.Driver, "failure": &node.Failure}) != nil ||
		node.Failure != nil && node.State != "blocked" || o["driver"] != nil && !tokenPattern.MatchString(node.Driver) ||
		!driver.ValidProfileID(node.NodeID) {
		return errWorkflowResult
	}
	switch node.State {
	case "allowed":
		if node.Reason != "supported" || node.Driver == "" {
			return errWorkflowResult
		}
	case "conditional":
		switch node.Reason {
		case "parent_call_required", "worktree_check_required", "parent_permission_narrowed":
		case "human_approval_required":
			if node.Driver != "" {
				return errWorkflowResult
			}
		default:
			return errWorkflowResult
		}
	case "blocked":
		switch node.Reason {
		case "profile_conflict", "star_task_missing", "task_disabled", "host_tasks_unsupported", "parent_delegation_blocked":
		default:
			if !profileBlockedReason(node.Reason) {
				return errWorkflowResult
			}
		}
	default:
		return errWorkflowResult
	}
	*n = node
	return nil
}

func decodeWorkflowResult(o object, frameBytes int) (any, error) {
	switch {
	case o["workflows"] != nil:
		var v WorkflowsListResult
		if o.decode(map[string]any{"workflows": &v.Workflows, "truncated": &v.Truncated},
			map[string]any{"next_after_id": (*unicodeText)(&v.NextAfterID)}) != nil || (o["next_after_id"] != nil) != v.Truncated {
			return nil, errWorkflowResult
		}
		return v, v.validate()
	case o["workflow"] != nil:
		var v WorkflowGetResult
		if !takeWorkflowDiagnostic(o, &v.Diagnostic) || o.decode(map[string]any{
			"scope": &v.Scope, "revision": &v.Revision, "workflow": &v.Workflow,
		}, nil) != nil {
			return nil, errWorkflowResult
		}
		ref, err := v.Workflow.Ref(v.Scope)
		if err != nil || ref.Revision != v.Revision {
			return nil, errWorkflowResult
		}
		return v, nil
	case o["workflow_ref"] != nil:
		var v WorkflowPreflightResult
		if o.decode(map[string]any{"workflow_ref": &v.Ref, "basis": &v.Basis, "nodes": &v.Nodes}, nil) != nil ||
			v.Basis != "prospective" && v.Basis != "running" || len(v.Nodes) == 0 || len(v.Nodes) > 64 {
			return nil, errWorkflowResult
		}
		seen := make(map[string]bool)
		for _, node := range v.Nodes {
			if seen[node.NodeID] {
				return nil, errWorkflowResult
			}
			seen[node.NodeID] = true
		}
		return v, nil
	}
	if frameBytes > maxReceiptBytes {
		return nil, ErrFrameSize
	}
	var r WorkflowWriteReceipt
	fields, err := parseObject(o["workflow_write"])
	if len(o) != 1 || err != nil || fields.decode(map[string]any{
		"scope": &r.Scope, "workflow_id": (*unicodeText)(&r.WorkflowID), "revision": &r.Revision,
	}, map[string]any{"state": &r.State}) != nil || !r.Scope.Valid() || !driver.ValidProfileID(r.WorkflowID) {
		return nil, errWorkflowResult
	}
	if r.Revision == WorkflowAbsent {
		if fields["state"] != nil {
			return nil, errWorkflowResult
		}
	} else if !driver.ValidProfileRevision(r.Revision) || r.State != workflow.Active && r.State != workflow.Archived {
		return nil, errWorkflowResult
	}
	return WorkflowWriteResult{WorkflowWrite: r}, nil
}

// Fit the actual envelope including JSON escaping and the last visible ID.
func (v WorkflowsListResult) fit(id string) (WorkflowsListResult, error) {
	if _, err := EncodeFrame(Result{RequestID: id, Value: v}); err == nil {
		return v, nil
	} else if !errors.Is(err, ErrFrameSize) {
		return WorkflowsListResult{}, CommandError("invalid_result")
	}
	var best WorkflowsListResult
	for lo, hi := 1, len(v.Workflows)-1; lo <= hi; {
		n := (lo + hi) / 2
		page := WorkflowsListResult{Workflows: v.Workflows[:n], Truncated: true, NextAfterID: v.Workflows[n-1].WorkflowID}
		if _, err := EncodeFrame(Result{RequestID: id, Value: page}); err == nil {
			best, lo = page, n+1
		} else {
			hi = n - 1
		}
	}
	if len(best.Workflows) == 0 {
		return WorkflowsListResult{}, CommandError("receipt_too_large")
	}
	return best, nil
}

// Both peers bind a response to the requested window, version or write target.
// Pending requests retain no workspace or template body.
type workflowParams interface {
	reply() workflowReply
}

type workflowReply struct {
	method string
	ref    workflow.Ref
	state  workflow.State
	after  string
	limit  int
}

func (p WorkflowsListParams) reply() workflowReply {
	return workflowReply{method: WorkflowsList, ref: workflow.Ref{Scope: p.Scope}, after: p.AfterID, limit: cmp.Or(p.Limit, WorkflowsListLimit)}
}

func (p WorkflowGetParams) reply() workflowReply {
	return workflowReply{method: WorkflowGet, ref: workflow.Ref{Scope: p.Scope, WorkflowID: p.WorkflowID}}
}

func (p WorkflowSaveParams) reply() workflowReply {
	ref, _ := p.Workflow.Ref(p.Scope) // already checked by the strict request codec
	return workflowReply{method: WorkflowSave, ref: ref, state: p.Workflow.State}
}

func (p WorkflowArchiveParams) reply() workflowReply {
	return workflowReply{method: WorkflowArchive, ref: workflow.Ref{Scope: p.Scope, WorkflowID: p.WorkflowID}, state: workflow.Archived}
}

func (p WorkflowDeleteParams) reply() workflowReply {
	return workflowReply{method: WorkflowDelete, ref: workflow.Ref{Scope: p.Scope, WorkflowID: p.WorkflowID, Revision: WorkflowAbsent}}
}

func (p WorkflowPreflightParams) reply() workflowReply {
	return workflowReply{method: WorkflowPreflight, ref: p.Ref}
}

func (want workflowReply) matches(value any) bool {
	switch v := value.(type) {
	case WorkflowsListResult:
		if want.method != WorkflowsList || len(v.Workflows) > want.limit {
			return false
		}
		for _, row := range v.Workflows {
			if row.WorkflowID <= want.after || want.ref.Scope != "" && row.Scope != want.ref.Scope ||
				want.ref.Scope == "" && (row.State != workflow.Active || row.ShadowedBy != "") {
				return false
			}
		}
		return true
	case WorkflowGetResult:
		return want.method == WorkflowGet && v.Workflow.WorkflowID == want.ref.WorkflowID &&
			(want.ref.Scope == v.Scope || want.ref.Scope == "" && v.Workflow.State == workflow.Active)
	case WorkflowPreflightResult:
		return want.method == WorkflowPreflight && v.Ref == want.ref
	case WorkflowWriteResult:
		r := v.WorkflowWrite
		return workflowCapability(want.method) == WorkflowsManage && r.Scope == want.ref.Scope && r.WorkflowID == want.ref.WorkflowID &&
			r.State == want.state && (want.method == WorkflowArchive || r.Revision == want.ref.Revision)
	}
	return false
}
