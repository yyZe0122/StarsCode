package localipc

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestRuntimeFailureFrames(t *testing.T) {
	f := providerapi.OfficialFailure("codex", "protocol_invalid")
	event := func(kind, payload string) Event {
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return Event{SubscriptionID: "sub", Event: TreeEvent{TreeID: testTree, At: testAt, Seq: 3, Type: kind,
			Payload: json.RawMessage(`{"run_id":"` + otherTree + `",` + payload + `,"failure":` + string(raw) + `}`)}}
	}
	frames := func() []Frame {
		return []Frame{
			event("run.finished", `"state":"failed"`),
			event("driver.event", `"event":{"type":"task_end","state":"failed","task_id":"`+otherTree+`"}`),
			Result{RequestID: "r", Value: RootHistoryResult{RootHistoryPage{TreeID: testTree, HeadSeq: 3, NextBeforeSeq: 3, NextAfterSeq: 3,
				Records: []RootHistoryRecord{{Seq: 3, At: testAt, Type: "run.finished", RunID: otherTree, State: "failed", Failure: f}}}}},
			Result{RequestID: "r", Value: RootTurnsResult{RootTurnsPage{TreeID: testTree, HeadSeq: 3,
				Turns: []ConversationTurn{{RunID: otherTree, StartSeq: 1, StartedAt: testAt, EndSeq: 3, EndedAt: testAt, Source: "user", State: "failed", Failure: f}}}}},
			Result{RequestID: "r", Value: TaskHistoryResult{TaskHistoryPage{TreeID: testTree, TaskID: otherTree, HeadSeq: 3, NextBeforeSeq: 3, NextAfterSeq: 3,
				Records: []TaskHistoryRecord{{Seq: 3, At: testAt, Type: "task_end", RunID: otherTree, AdmissionSeq: 2, State: "failed", Failure: f}}}}},
		}
	}
	for _, reason := range []string{"", "tool_input"} {
		f.RuntimeReason = reason
		for _, frame := range frames() {
			raw := mustEncode(t, frame)
			if bytes.Contains(raw, []byte(`"runtime_reason":"tool_input"`)) != (reason != "") ||
				!bytes.Equal(raw, mustEncode(t, mustRead(t, bytes.NewReader(raw)))) {
				t.Fatalf("changed failure on round trip: %s", raw[frameHeaderSize:])
			}
		}
	}
	discovery := OfficialModelsDiscoverReport{Product: "codex", State: "failed", CheckedAt: testAt,
		Programs: []OfficialProgram{}, Models: []OfficialModel{}, Failure: f}
	if discovery.Valid() {
		t.Fatal("model discovery accepted a runtime reason")
	}
	for _, frame := range []Frame{
		Error{RequestID: "r", Code: "command_failed", Failure: f},
		event("run.finished", `"state":"cancelled"`),
		event("task.state", `"state":"failed"`),
		event("driver.event", `"event":{"type":"task_end","state":"completed"}`),
	} {
		if _, err := EncodeFrame(frame); err == nil {
			t.Fatalf("accepted runtime detail on %T", frame)
		}
	}
	f.RuntimeReason, f.Check = "", "model_list"
	if !discovery.Valid() {
		t.Fatal("rejected discovery check on its own report")
	}
	for _, frame := range frames() {
		if _, err := EncodeFrame(frame); err == nil {
			t.Fatalf("accepted a model discovery check on %T", frame)
		}
	}
	f = providerapi.NewFailure("turn_unknown")
	f.RuntimeReason = "workflow_supervision"
	mustEncode(t, event("run.finished", `"state":"failed"`))
	if _, err := EncodeFrame(event("driver.event", `"event":{"type":"task_end","state":"failed"}`)); err == nil {
		t.Fatal("accepted supervisor failure on child event")
	}
}
