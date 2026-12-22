package session

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTreeInputWorkflowSettlement(t *testing.T) {
	ref := testChildInput(t, 6, strings.Repeat("文", 2000)).Ref()
	input := map[string]any{"kind": "workflow_result", "state": "recorded", "ref": ref}
	result := map[string]any{"node_id": "review", "attempt_no": 1, "review_seq": 6, "input": input}
	event := map[string]any{"type": "task_end", "task_id": ref.TaskID, "state": "completed"}
	row := map[string]any{"run_id": ref.RunID, "event": event, "admission_seq": 2, "workflow_result": result, "review": "changes_requested"}
	valid := func(typ string) bool {
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		return ref.validForAppend(ref.TreeID, 5, typ, raw)
	}
	if !valid("driver.event") || valid("task.admitted") || valid("context.changed") || valid("notebook.updated") {
		t.Fatal("private settlement admitted on wrong event")
	}
	for _, bad := range []struct {
		obj   map[string]any
		key   string
		value any
	}{
		{row, "shared", map[string]any{"input": input}}, {row, "admission_seq", 6}, {row, "admission_seq", 1}, {row, "review", "approved"}, {row, "run_id", NewID()},
		{event, "type", "tool_end"}, {event, "task_id", NewID()}, {event, "state", "failed"},
		{result, "node_id", ""}, {result, "attempt_no", 0}, {result, "review_seq", 5}, {result, "review_seq", 0},
		{input, "kind", "child"}, {input, "state", "withheld"}, {input, "ref", testChildInput(t, 6, "different").Ref()},
	} {
		old := bad.obj[bad.key]
		bad.obj[bad.key] = bad.value
		if valid("driver.event") {
			t.Fatalf("accepted changed %s", bad.key)
		}
		bad.obj[bad.key] = old
	}
	delete(result, "review_seq")
	delete(row, "review")
	if !valid("driver.event") {
		t.Fatal("unreviewed report rejected")
	}
}
