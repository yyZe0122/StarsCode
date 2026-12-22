package session

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNotebookAppendBinding(t *testing.T) {
	input, err := NewTreeInput(testTreeID, otherTestTreeID, testTreeID, 6, strings.Repeat("x", 8<<10))
	if err != nil {
		t.Fatal(err)
	}
	ref := input.Ref()
	row := map[string]any{"task_id": ref.TaskID, "run_id": ref.RunID, "start_seq": 1, "binding_seq": 2, "call_seq": 4,
		"input": map[string]any{"kind": "notebook", "state": "recorded", "ref": ref}}
	raw, _ := json.Marshal(row)
	if !ref.validForAppend(testTreeID, 5, "notebook.updated", raw) ||
		ref.validForAppend(testTreeID, 6, "notebook.updated", raw) || ref.validForAppend(otherTestTreeID, 5, "notebook.updated", raw) ||
		ref.validForAppend(testTreeID, 5, "run.started", raw) || ref.validForAppend(testTreeID, 5, "steer.queued", raw) ||
		ref.validForAppend(testTreeID, 5, "driver.event", raw) || ref.validForAppend(testTreeID, 5, "context.changed", raw) {
		t.Fatal("wrong notebook event binding")
	}
	for key, value := range map[string]any{"task_id": otherTestTreeID, "run_id": testTreeID, "start_seq": 0, "binding_seq": 6, "call_seq": 1,
		"input": map[string]any{"kind": "user", "state": "recorded", "ref": ref}} {
		prev := row[key]
		row[key] = value
		bad, _ := json.Marshal(row)
		row[key] = prev
		if ref.validForAppend(testTreeID, 5, "notebook.updated", bad) {
			t.Fatalf("accepted changed %s", key)
		}
	}
	for _, change := range []func(*TreeInputRef){func(r *TreeInputRef) { r.Bytes++ }, func(r *TreeInputRef) { r.TaskID = otherTestTreeID }} {
		changed := ref
		change(&changed)
		row["task_id"] = changed.TaskID
		row["input"] = map[string]any{"kind": "notebook", "state": "recorded", "ref": changed}
		bad, _ := json.Marshal(row)
		if changed.validForAppend(testTreeID, 5, "notebook.updated", bad) {
			t.Fatal("oversized or child body")
		}
	}
}
