package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestCodexTaskBatchBoundToActiveInput(t *testing.T) {
	const original = `{"tasks":[{"prompt":"first","independent":true},{"prompt":"second","independent":true}]}`
	const reordered = `{"tasks":[{"independent":true,"prompt":"first"},{"prompt":"second","independent":true}]}`
	h := Handle{ref: "12345678-1234-4abc-8234-123456789abc", taskRegistered: true, listModelsRegistered: true, taskBatchRegistered: true, permission: driver.Task}
	turn := turnProjection{threadID: h.ref, turnID: "turn", items: make(map[string]*projectedItem), emit: func(driver.Event) {}}
	at := time.Now().Add(-time.Second)
	calls := 0
	hooks := driver.TaskHooks{ToolTimeout: time.Minute, Dispatch: func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
		calls++
		if len(work) != 2 || work[0].Prompt != "first" || work[1].Prompt != "second" || !work[0].Deadline.Equal(at.Add(time.Minute)) || work[1].Deadline != work[0].Deadline {
			t.Fatalf("changed input or receipt deadline: %+v", work)
		}
		return []driver.TaskResult{{Text: "a"}, {Text: "b"}}, nil
	}}
	request := func(raw string) (serverInteraction, error) {
		msg := rpcMessage{Method: taskCall, ID: json.RawMessage("7"), receivedAt: at,
			Params: json.RawMessage(fmt.Sprintf(`{"threadId":%q,"turnId":"turn","tool":"task_batch","callId":"item","arguments":%s}`, h.ref, raw))}
		return h.interaction(&turn, msg, rpcID{}, hooks)
	}
	if _, err := request(original); err == nil {
		t.Fatal("missing active item")
	}
	if err := turn.lifecycle(itemNotice{ID: "item", Type: dynamicToolItem, mcpTarget: mcpTarget{Tool: "task_batch"}, Arguments: json.RawMessage(original)}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := request(strings.Replace(original, "first", "private-injection", 1)); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("accepted changed input or exposed private details")
	}
	h.taskBatchRegistered = false
	if _, err := request(original); err == nil {
		t.Fatal("batch on legacy thread")
	}
	h.taskBatchRegistered = true
	h.permission = driver.MutatingEffects
	if _, err := request(original); err == nil {
		t.Fatal("permission drift")
	}
	h.permission = driver.Task
	req, err := request(reordered)
	if err != nil || req.taskBatch == nil {
		t.Fatal(err)
	}
	ordinary := serverInteraction{message: rpcMessage{Method: taskCall}, task: &driver.TaskWork{Prompt: "solo", Independent: true}, verify: func() bool { return true }}
	queue := turnInteractions{pending: []serverInteraction{ordinary, req, ordinary}}
	for i := range 3 {
		job, invalid := queue.nextJob()
		if invalid != nil || len(job.batch) != 0 || (job.taskBatch != nil) != (i == 1) {
			t.Fatal("batch crossed a queue boundary", i)
		}
	}
	answer, err := req.answer(t.Context(), driver.TurnOptions{Tasks: hooks})
	if err != nil || calls != 1 || !req.taskResponse(answer.(driver.TaskResult), "en").Success {
		t.Fatal("full access did not dispatch once", err, calls)
	}
	if _, err := req.answer(t.Context(), driver.TurnOptions{Tasks: hooks}); err == nil || calls != 1 {
		t.Fatal("dispatched again")
	}
}
