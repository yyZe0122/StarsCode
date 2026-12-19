package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type checkpointHost interface {
	CheckpointCommand(context.Context, string, CheckpointParams) (CheckpointResult, error)
}

func checkpointMethod(method string) bool {
	switch method {
	case TurnDiff, RewindPreview, RewindApply, WorkflowGatePreview, WorkflowGateAnswer:
		return true
	}
	return false
}

var errCheckpoint = errors.New("localipc: invalid checkpoint message")

func ValidRewindScope(scope string) bool {
	return scope == "code" || scope == "conversation" || scope == "both"
}

func validGateApproval(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

func decodeCheckpointParams(method string, o object) (CheckpointParams, error) {
	var p CheckpointParams
	required := map[string]any{"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "run_id": &p.RunID}
	optional := make(map[string]any)
	gate := method == WorkflowGatePreview || method == WorkflowGateAnswer
	if gate {
		required["gate_id"], required["approval_id"] = &p.GateID, &p.ApprovalID
	} else {
		required["head_seq"] = (*wireSequence)(&p.HeadSeq)
	}
	switch method {
	case WorkflowGatePreview:
		required["input"] = &p.Input
		fallthrough
	case TurnDiff:
		optional["offset"], optional["entry_id"] = &p.Offset, &p.EntryID
	case WorkflowGateAnswer:
		required["decision"] = &p.Decision
		optional["feedback"] = (*unicodeText)(&p.Feedback)
	case RewindPreview:
	case RewindApply:
		required["token"], required["scope"] = &p.Token, &p.Scope
	default:
		return p, errCheckpoint
	}
	if o.decode(required, optional) != nil || p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) || !hexIDPattern.MatchString(p.RunID) ||
		!gate && p.HeadSeq < 1 || gate && (!driver.ValidProfileID(p.GateID) || !validGateApproval(p.ApprovalID)) ||
		p.Offset < 0 || p.Offset > 1<<31-1 || o["entry_id"] != nil && !workspaceKeyPattern.MatchString(p.EntryID) ||
		method == RewindApply && (!ValidRewindScope(p.Scope) || !workspaceKeyPattern.MatchString(p.Token)) ||
		method == WorkflowGatePreview && (p.Input == nil || !driver.ValidProfileID(p.Input.NodeID) || p.Input.AttemptNo < 1 || !workspaceKeyPattern.MatchString(p.Input.SHA256)) ||
		method == WorkflowGateAnswer && (p.Decision != driver.Allow && p.Decision != driver.Deny ||
			o["feedback"] != nil && (p.Decision != driver.Deny || strings.TrimSpace(p.Feedback) == "" || len(p.Feedback) > 8<<10)) {
		return CheckpointParams{}, errCheckpoint
	}
	return p, nil
}

func (e *CheckpointEntry) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	return o.decode(map[string]any{"path": &e.Path, "status": &e.Status, "additions": &e.Additions, "deletions": &e.Deletions, "binary": &e.Binary, "too_large": &e.TooLarge}, map[string]any{"entry_id": &e.EntryID})
}

func (d *CheckpointPage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"kind": &d.Kind, "offset": &d.Offset, "next_offset": &d.NextOffset, "entries": &d.Entries}, map[string]any{"preview": &d.Preview}) != nil ||
		d.Offset < 0 || d.Offset > 1<<31-1 || d.Entries == nil ||
		d.NextOffset != 0 && (len(d.Entries) == 0 || d.NextOffset != d.Offset+len(d.Entries) || d.NextOffset > 1<<31-1) ||
		d.Kind != "git" && d.Kind != "native_fallback" && (d.Kind != "unavailable" || len(d.Entries) != 0 || d.Offset != 0) {
		return errCheckpoint
	}
	check := WorkspaceDiffPage{Staged: []DiffEntry{}, Unstaged: []DiffEntry{}, Untracked: []string{}, Preview: d.Preview}
	for _, e := range d.Entries {
		check.Staged = append(check.Staged, DiffEntry{Path: e.Path, Status: e.Status, EntryID: e.EntryID})
	}
	return check.validate()
}

func (r *CheckpointReply) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || !pairedSurrogates(raw) || o.take("method", &r.Method) != nil {
		return errCheckpoint
	}
	req := map[string]any{"tree_id": &r.TreeID, "run_id": &r.RunID}
	opt := make(map[string]any)
	if r.Method == WorkflowGatePreview || r.Method == WorkflowGateAnswer {
		req["gate_id"], req["approval_id"] = &r.GateID, &r.ApprovalID
	} else {
		req["head_seq"] = (*wireSequence)(&r.HeadSeq)
	}
	switch r.Method {
	case WorkflowGateAnswer:
	case WorkflowGatePreview:
		req["input"], opt["text"] = &r.Input, &r.Text
		fallthrough
	case TurnDiff:
		req["diff"] = &r.Diff
	case RewindPreview:
		req["token"], req["turn_count"], req["status"] = &r.Token, &r.TurnCount, &r.Status
		opt["native_only"], opt["paths"], opt["path_count"] = &r.NativeOnly, &r.Paths, &r.PathCount
	case RewindApply:
		req["scope"], req["status"], opt["applied"] = &r.Scope, &r.Status, &r.Applied
	default:
		return errCheckpoint
	}
	if o.decode(req, opt) != nil || !hexIDPattern.MatchString(r.TreeID) || !hexIDPattern.MatchString(r.RunID) {
		return errCheckpoint
	}
	switch r.Method {
	case WorkflowGatePreview, WorkflowGateAnswer:
		if !driver.ValidProfileID(r.GateID) || !validGateApproval(r.ApprovalID) {
			return errCheckpoint
		}
		if r.Method == WorkflowGatePreview && (r.Input == nil || r.Diff == nil || r.Text != nil && (r.Input.Modality != "text" || len(*r.Text) != r.Input.Bytes || len(*r.Text) > workflow.MaxPublicationBytes)) {
			return errCheckpoint
		}
		return nil
	case TurnDiff:
		if r.Diff == nil {
			return errCheckpoint
		}
	case RewindPreview:
		if !workspaceKeyPattern.MatchString(r.Token) || r.TurnCount < 1 || r.PathCount < len(r.Paths) || len(r.Paths) > MaxDiffEntries ||
			r.Status != "ready" && r.Status != "conflict" && r.Status != "unavailable" {
			return errCheckpoint
		}
		total := 0
		for _, name := range r.Paths {
			total += len(name)
			if !ValidDiffPath(name) || total > MaxDiffPathBytes {
				return errCheckpoint
			}
		}
	case RewindApply:
		if !ValidRewindScope(r.Scope) || r.Applied < 0 || r.Scope == "conversation" && r.Applied != 0 ||
			r.Status != "applied" && !(r.Scope != "conversation" && (r.Status == "code_partial" && r.Applied > 0 || r.Status == "code_applied_only" || r.Status == "code_applied_log_unknown")) {
			return errCheckpoint
		}
	}
	if r.HeadSeq < 1 {
		return errCheckpoint
	}
	return nil
}

type checkpointExpectation struct {
	method string
	p      CheckpointParams
}

func checkpointExpected(method string, p CheckpointParams) checkpointExpectation {
	p.Workspace, p.Feedback, p.Token = "", "", ""
	if p.Input != nil {
		p.Input = new(*p.Input)
	}
	return checkpointExpectation{method, p}
}

func (e checkpointExpectation) matches(value any) bool {
	result, ok := value.(CheckpointResult)
	r, p := result.Checkpoint, e.p
	if !ok || r.Method != e.method || r.TreeID != p.TreeID || r.RunID != p.RunID || r.HeadSeq != p.HeadSeq || r.Scope != p.Scope ||
		r.GateID != p.GateID || r.ApprovalID != p.ApprovalID || p.Input != nil && (r.Input == nil || *p.Input != *r.Input) {
		return false
	}
	if e.method == WorkflowGatePreview && (r.Text != nil) != (p.Input != nil && p.Input.Modality == "text" && p.Offset == 0 && p.EntryID == "") {
		return false
	}
	if e.method == TurnDiff || e.method == WorkflowGatePreview {
		return r.Diff != nil && r.Diff.Offset == p.Offset && (r.Diff.Preview == nil && p.EntryID == "" || r.Diff.Preview != nil && r.Diff.Preview.EntryID == p.EntryID)
	}
	return true
}

func checkedCheckpoint(host Host, ctx context.Context, method string, p CheckpointParams) (any, error) {
	v, err := host.(checkpointHost).CheckpointCommand(ctx, method, p)
	if err != nil {
		var code CommandError
		if errors.As(err, &code) {
			return nil, code
		}
		return nil, CommandError("checkpoint_unavailable")
	}
	if !checkpointExpected(method, p).matches(v) {
		return nil, CommandError("invalid_result")
	}
	return v, nil
}

func (c *serverConn) dispatchCheckpoint(ctx context.Context, req Request) error {
	raw, ok := req.Params.(json.RawMessage)
	if !ok {
		return ErrFrameSize
	}
	o, err := parseObject(raw)
	if err != nil || !pairedSurrogates(raw) {
		return errCheckpoint
	}
	p, err := decodeCheckpointParams(req.Method, o)
	if err != nil {
		return err
	}
	if req.Method == RewindApply || req.Method == WorkflowGateAnswer {
		req.Params = p
		c.writeCommand(req)
	} else {
		c.readHistory(ctx, req.RequestID, p.TreeID, func(ctx context.Context) (any, error) {
			return checkedCheckpoint(c.server.host, ctx, req.Method, p)
		})
	}
	return nil
}

func checkCheckpointRequest(method string, p CheckpointParams) error {
	if !utf8.ValidString(p.Workspace) || !utf8.ValidString(p.Feedback) {
		return errCheckpoint
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	_, err = decodeCheckpointParams(method, o)
	return err
}
