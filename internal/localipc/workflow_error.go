package localipc

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Diagnostics are shared by read results and workflow_invalid. Never serialize
// a wrapped error, free-form detail, or a value from the offending declaration.
func validWorkflowDiagnostic(d *workflow.ValidationError) bool {
	if d.NodeID != "" && (!driver.ValidProfileID(d.NodeID) || d.EdgeID != "") ||
		d.EdgeID != "" && !driver.ValidProfileID(d.EdgeID) {
		return false
	}
	switch d.Field {
	case "workflow", "object", "schema_version", "workflow_id", "display_name", "state", "nodes", "edges",
		"terminal_ids", "limits", "default_node_retries", "max_reworks_per_edge", "max_total_attempts",
		"node_id", "kind", "profile_ref", "model", "required", "max_retries", "inputs", "outputs", "layout", "x", "y",
		"star", "human_gate", "ports", "port_id", "type_id", "modality", "edge_id", "from", "to", "endpoints",
		"output_port", "input_port", "on", "max_reworks", "delegate", "rework":
	default:
		return false
	}
	switch d.Reason {
	case "profile_conflict", "expected an active profile of the same kind", "profile does not accept this modality",
		"profile does not produce this modality", "budget out of range", "duplicate node", "only stars and planets require a profile",
		"multiple stars", "cannot declare required, retries or inputs", "cannot declare retries or outputs", "duplicate port",
		"expected one star and at least one planet", "duplicate edge", "missing or forbidden endpoint", "only artifact edges connect ports",
		"only rework edges have a trigger or budget", "expected one delegation from the star per planet",
		"expected matching output and unconnected input", "invalid endpoints or trigger", "duplicate rework", "missing delegation",
		"missing producer", "missing terminal", "expected a distinct non-star sink", "cycle outside rework edges",
		"expected a strict predecessor", "unreachable from star", "no path to a terminal", "cannot cover the required stages",
		"project changes the host graph", "project raises a budget", "project changes a node or raises retries",
		"project changes an edge or raises reworks", "expected one UTF-8 object within 128 KiB", "invalid Unicode escape",
		"expected an object", "expected a field name", "unknown or repeated field", "expected a non-empty value", "invalid value",
		"missing field", "only a rework edge has a budget", "normalized JSON exceeds 128 KiB", "expected version 1",
		"invalid identifier", "invalid name", "invalid state", "expected at most 64 nodes", "expected at most 256 edges",
		"invalid node kind", "invalid reference", "coordinate out of range", "invalid port declaration", "invalid edge kind", "invalid trigger":
		return true
	}
	return false
}

func takeWorkflowDiagnostic(o object, dst **workflow.ValidationError) bool {
	raw, ok := o["diagnostic"]
	if !ok {
		return true
	}
	delete(o, "diagnostic")
	var d workflow.ValidationError
	fields, err := parseObject(raw)
	if err != nil || fields.decode(map[string]any{"field": &d.Field, "reason": &d.Reason},
		map[string]any{"node_id": (*unicodeText)(&d.NodeID), "edge_id": (*unicodeText)(&d.EdgeID)}) != nil ||
		fields["node_id"] != nil && d.NodeID == "" || fields["edge_id"] != nil && d.EdgeID == "" || !validWorkflowDiagnostic(&d) {
		return false
	}
	*dst = &d
	return true
}

func workflowCode(code CommandError) CommandError {
	switch code {
	case errInvalidWorkspace, "invalid_selection", "not_found", "storage_error", "core_closing", "workflow_invalid", "workflow_conflict",
		"workflow_unsafe", "workflow_io_error":
		return code
	}
	return CommandError("command_failed")
}

func workflowError(err error) error {
	if err == nil {
		return nil
	}
	var issue *workflow.ValidationError
	var code CommandError
	switch {
	case errors.As(err, &issue) && validWorkflowDiagnostic(issue):
		return issue
	case errors.Is(err, workflow.ErrInvalid):
		return CommandError("workflow_invalid")
	case errors.Is(err, workflow.ErrConflict):
		return CommandError("workflow_conflict")
	case errors.Is(err, workflow.ErrNotFound):
		return CommandError("not_found")
	case errors.As(err, &code):
		return workflowCode(code)
	}
	return CommandError("command_failed")
}

// SafeWorkflowError keeps only recognized wire codes and structured locations.
func SafeWorkflowError(e Error) Error {
	result := Error{RequestID: e.RequestID, Code: e.Code}
	switch e.Code {
	case "protocol_error", "unsupported_command", "instance_changed", "request_id_conflict",
		"idempotency_full", "receipt_too_large", "invalid_result", "run_unresolved":
	case "workflow_invalid":
		if e.Diagnostic != nil && validWorkflowDiagnostic(e.Diagnostic) {
			result.Diagnostic = e.Diagnostic
		}
	default:
		result.Code = string(workflowCode(CommandError(e.Code)))
	}
	return result
}
