package driver

import (
	"encoding/json"
	"strconv"
	"unicode/utf8"
)

// WorkflowAction carries one supervisor request. Only the host can resolve
// graph membership, continuation bindings and the frozen output declarations.
type WorkflowAction struct {
	Action    string
	StateSeq  int64
	AfterID   string
	NodeID    string
	TaskID    string
	EdgeID    string
	ReviewSeq int64
	Outputs   json.RawMessage
}

const WorkflowTaskDescription = "Supervise the current workflow one action at a time. Use state with optional after_id to read a page. All other actions require the latest state_seq. Use seed with outputs covering every seed_outputs port, step with node_id or task_id or both, rework with edge_id and review_seq, or complete when ready. For image or video seed ports copy only port_id, type_id and modality. The host supplies the bound attachment."

const WorkflowTaskSchema = `{"type":"object","required":["action"],"additionalProperties":false,"properties":{
"action":{"type":"string","enum":["state","seed","step","rework","complete"]},
"state_seq":{"type":"string","pattern":"^[1-9][0-9]*$"},
"after_id":{"type":"string","minLength":1},
"node_id":{"type":"string","pattern":"^[a-z][a-z0-9_-]{0,63}$"},
"task_id":{"type":"string","minLength":1},
"edge_id":{"type":"string","pattern":"^[a-z][a-z0-9_-]{0,63}$"},
"review_seq":{"type":"string","pattern":"^[1-9][0-9]*$"},
"outputs":{"type":"array","minItems":1,"items":{"type":"object","additionalProperties":false,
"description":"Copy port_id, type_id and modality. For text add exactly one of text or a workspace-relative path. For image or video add nothing.",
"required":["port_id","type_id","modality"],"properties":{
"port_id":{"type":"string"},"type_id":{"type":"string"},"modality":{"type":"string","enum":["text","image","video"]},
"text":{"type":"string"},"path":{"type":"string"}},
"anyOf":[
{"properties":{"modality":{"enum":["text"]}},"minProperties":4,"maxProperties":4},
{"properties":{"modality":{"enum":["image","video"]}},"maxProperties":3}
]}}}}`

// ParseHostedTask selects the grammar from the host binding, never the input.
func ParseHostedTask(raw json.RawMessage, workflowStar bool) (TaskWork, error) {
	if workflowStar {
		action, err := ParseWorkflowAction(raw)
		return TaskWork{Workflow: action}, err
	}
	args, err := ParseTaskArguments(raw)
	if err != nil {
		return TaskWork{}, err
	}
	return TaskWork{Spec: args.Spec(), Prompt: args.Prompt}, nil
}

func ParseWorkflowAction(raw json.RawMessage) (*WorkflowAction, error) {
	// The discriminator selects an allowlist. Decode the full object again
	// against it so aliases, duplicates and keys from other actions fail.
	var tag struct {
		Action string `json:"action"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &tag) != nil {
		return nil, InvalidSelection
	}
	var a WorkflowAction
	var state, review string
	fields := map[string]any{"action": &a.Action}
	if tag.Action != "state" {
		fields["state_seq"] = &state
	}
	switch tag.Action {
	case "state":
		fields["after_id"] = &a.AfterID
	case "seed":
		fields["outputs"] = &a.Outputs
	case "step":
		fields["node_id"], fields["task_id"] = &a.NodeID, &a.TaskID
	case "rework":
		fields["edge_id"], fields["review_seq"] = &a.EdgeID, &review
	case "complete":
	default:
		return nil, InvalidSelection
	}
	if err := decodeTaskFields(raw, fields); err != nil {
		return nil, err
	}
	if a.Action != "state" {
		a.StateSeq = workflowSequence(state)
		if a.StateSeq == 0 {
			return nil, InvalidSelection
		}
	}
	switch a.Action {
	case "state":
		if fields["after_id"] == nil && !SelectionValue(a.AfterID) {
			return nil, InvalidSelection
		}
	case "seed":
		if !validSeedOutputs(a.Outputs) {
			return nil, InvalidSelection
		}
	case "step":
		if a.NodeID == "" && a.TaskID == "" ||
			fields["node_id"] == nil && !ValidProfileID(a.NodeID) ||
			fields["task_id"] == nil && !SelectionValue(a.TaskID) {
			return nil, InvalidSelection
		}
	case "rework":
		a.ReviewSeq = workflowSequence(review)
		if !ValidProfileID(a.EdgeID) || a.ReviewSeq == 0 {
			return nil, InvalidSelection
		}
	}
	return &a, nil
}

func workflowSequence(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != s {
		return 0
	}
	return n
}

// Preserve the original bytes for the host's modality, path and content checks.
func validSeedOutputs(raw json.RawMessage) bool {
	var outputs []json.RawMessage
	if json.Unmarshal(raw, &outputs) != nil || len(outputs) == 0 {
		return false
	}
	media := false
	for _, output := range outputs {
		var port, typ, modality string
		var text, path *string
		if decodeTaskFields(output, map[string]any{
			"port_id": &port, "type_id": &typ, "modality": &modality, "text": &text, "path": &path,
		}) != nil || !ValidProfileID(port) || !ValidProfileID(typ) {
			return false
		}
		switch modality {
		case "text":
			if (text == nil) == (path == nil) {
				return false
			}
		case "image", "video":
			if media || text != nil || path != nil {
				return false
			}
			media = true
		default:
			return false
		}
	}
	return true
}
