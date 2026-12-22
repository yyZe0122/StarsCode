package session

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSupplementAppendBinding(t *testing.T) {
	in, err := NewTreeInput(testTreeID, otherTestTreeID, testTreeID, 5, strings.Repeat("x", 128<<10))
	if err != nil {
		t.Fatal(err)
	}
	ref := in.Ref()
	root := map[string]any{"tree_id": ref.TreeID, "run_id": ref.RunID, "task_id": ref.TaskID, "admission_seq": 1}
	body := map[string]any{"kind": "supplement", "state": "recorded", "ref": ref}
	row := map[string]any{"root": root, "expected_state_seq": 3, "input": body}
	const kind = "workflow.supplemented"
	valid := func(typ string) bool {
		raw, _ := json.Marshal(row)
		return ref.validForAppend(testTreeID, 4, typ, raw)
	}
	if !valid(kind) || valid("run.started") || valid("steer.queued") || valid("notebook.updated") || valid("driver.event") {
		t.Fatal("supplement event binding")
	}
	for _, change := range []struct {
		m   map[string]any
		k   string
		bad any
	}{
		{root, "tree_id", otherTestTreeID}, {root, "run_id", testTreeID}, {root, "task_id", otherTestTreeID},
		{root, "admission_seq", 0}, {root, "admission_seq", 4}, {row, "expected_state_seq", 5},
		{body, "kind", "user"}, {body, "state", "withheld"}, {body, "ref", nil},
	} {
		old := change.m[change.k]
		change.m[change.k] = change.bad
		if valid(kind) {
			t.Fatalf("accepted changed %s", change.k)
		}
		change.m[change.k] = old
	}
	const complete = "workflow.complete_requested"
	if valid(complete) {
		t.Fatal("supplement used as acceptance evidence")
	}
	body["kind"] = "acceptance"
	if !valid(complete) || valid(kind) || valid("run.started") {
		t.Fatal("acceptance evidence must bind to its completion request")
	}
	ref.Bytes++
	body["ref"] = ref
	body["kind"] = "supplement"
	if valid(kind) {
		t.Fatal("accepted oversized supplement")
	}
	body["kind"] = "acceptance"
	if !valid(complete) {
		t.Fatal("applied the supplement limit to acceptance evidence")
	}
	const followup = "workflow.followup"
	body["kind"], row["call_seq"] = "followup", 4
	if valid(followup) {
		t.Fatal("accepted oversized follow-up")
	}
	ref.Bytes = 8 << 10
	body["ref"] = ref
	if !valid(followup) || valid(kind) || valid(complete) || valid("notebook.updated") {
		t.Fatal("follow-up must bind to its model call")
	}
	for _, seq := range []int{0, 1, 5} {
		row["call_seq"] = seq
		if valid(followup) {
			t.Fatal("accepted follow-up outside the current turn", seq)
		}
	}
	delete(row, "call_seq")
	const decision = "workflow.decision_requested"
	if valid(decision) || valid(followup) {
		t.Fatal("follow-up without a call used as a private result")
	}
	body["kind"] = "decision_request"
	if !valid(decision) || valid(followup) || valid(complete) || valid(kind) {
		t.Fatal("decision request crossed event types")
	}
	ref.Bytes++
	body["ref"] = ref
	if valid(decision) {
		t.Fatal("accepted oversized decision request")
	}
	body["kind"] = "acceptance"
	root["run_id"] = testTreeID
	if valid(complete) {
		t.Fatal("accepted evidence from a different supervisor turn")
	}
}
