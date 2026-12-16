package localipc

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func TestWorkflowPreflightResultReasons(t *testing.T) {
	ref := workflow.Ref{Scope: driver.GlobalScope, WorkflowID: "plan", Revision: strings.Repeat("a", 64)}
	accepts := func(nodes ...WorkflowNodePreflight) bool {
		t.Helper()
		raw, err := json.Marshal(WorkflowPreflightResult{Ref: ref, Basis: "prospective", Nodes: nodes})
		if err != nil {
			t.Fatal(err)
		}
		fields, err := parseObject(raw)
		if err != nil {
			t.Fatal(err)
		}
		result, err := decodeWorkflowResult(fields, len(raw))
		if err != nil {
			return false
		}
		request := WorkflowPreflightParams{Ref: ref}
		if !request.reply().matches(result) {
			t.Fatal("rejected matching reference")
		}
		request.Ref.Scope = driver.ProjectScope
		if request.reply().matches(result) {
			t.Fatal("accepted wrong workflow")
		}
		return true
	}
	for _, reason := range []string{"star_task_missing", "task_disabled", "host_tasks_unsupported", "parent_delegation_blocked", "tree_depth_limit", "tree_node_limit", "parent_permission_narrowed"} {
		row := WorkflowNodePreflight{NodeID: "stage", Driver: "native", State: "blocked", Reason: reason}
		conditional := reason == "parent_permission_narrowed"
		if accepts(row) == conditional || accepts(row, row) {
			t.Fatal(reason)
		}
		row.State = "conditional"
		if accepts(row) != conditional || accepts(row, row) {
			t.Fatal(reason)
		}
		if reason != "tree_depth_limit" && reason != "tree_node_limit" && profileBlockedReason(reason) {
			t.Fatal("workflow reason leaked into profile protocol", reason)
		}
	}
	if accepts() || accepts(WorkflowNodePreflight{NodeID: "bad", State: "blocked", Reason: "unknown_reason"}) {
		t.Fatal("accepted empty or unknown preflight")
	}
}
