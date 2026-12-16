package session

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestTreeInputSharedBodiesAreBoundToSettlement(t *testing.T) {
	testTreeBackends(t, func(t *testing.T, log *TreeLog) {
		ctx := t.Context()
		if _, err := log.AppendEvent(ctx, testTreeID, 0, "run.started", []byte("{}")); err != nil {
			t.Fatal(err)
		}
		for i, kind := range []string{"tool", "child", "correct"} {
			task := testTreeID
			if kind != "tool" {
				task = strings.Repeat("a", 32)
			}
			seq := int64(i + 2)
			body, err := NewTreeInput(testTreeID, otherTestTreeID, task, seq, "private "+kind)
			if err != nil {
				t.Fatal(err)
			}
			typ := "driver.event"
			input := map[string]any{"kind": kind, "state": "recorded", "ref": body.Ref()}
			event := map[string]any{"type": "tool_end"}
			payload := map[string]any{"run_id": otherTestTreeID, "event": event, "shared": map[string]any{"input": input}}
			if kind == "child" {
				event["type"], event["state"], event["task_id"] = "task_end", "completed", task
			} else if kind == "correct" {
				typ = "context.changed"
				payload = map[string]any{"run_id": otherTestTreeID, "task_id": task, "op": "correct", "input": input}
			}
			write := func() error {
				data, err := json.Marshal(payload)
				if err != nil {
					t.Fatal(err)
				}
				_, err = log.AppendEvent(WithTreeInput(ctx, body), testTreeID, seq-1, typ, data)
				return err
			}
			reject := func() {
				t.Helper()
				if err := write(); !errors.Is(err, ErrInvalidTreeInput) {
					t.Fatalf("unbound %s returned %v", kind, err)
				}
			}
			payload["run_id"] = testTreeID
			reject()
			payload["run_id"] = otherTestTreeID
			ref := body.Ref()
			ref.AdmissionSeq--
			input["ref"] = ref
			reject()
			input["ref"] = body.Ref()
			switch kind {
			case "tool":
				event["type"] = "tool_start"
				reject()
				event["type"] = "tool_end"
			case "child":
				event["state"] = "failed"
				reject()
				event["state"] = "completed"
			case "correct":
				payload["op"] = "pin"
				reject()
				payload["op"] = "correct"
			}
			if err := write(); err != nil {
				t.Fatal(err)
			}
			if got, err := log.ReadTreeInput(ctx, body.Ref()); err != nil || got != "private "+kind {
				t.Fatalf("private %s missing: %v", kind, err)
			}
			if kind == "correct" && !log.Persistent() {
				if err := log.DeleteMemoryTree(ctx, testTreeID, seq); err != nil {
					t.Fatal(err)
				}
				if got, err := log.ReadTreeInput(ctx, body.Ref()); err == nil || got != "" {
					t.Fatal("private body survived memory tree deletion")
				}
			}
		}
	})
}
