package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestWorkflowTaskCodex(t *testing.T) {
	var defs []struct {
		Name        string
		InputSchema json.RawMessage
	}
	if json.Unmarshal(taskDefinitions(true), &defs) != nil || len(defs) != 1 || defs[0].Name != "task" || string(defs[0].InputSchema) != driver.WorkflowTaskSchema {
		t.Fatal("unexpected workflow tool definition")
	}
	turn := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{}}
	if err := turn.lifecycle(itemNotice{ID: "call", Type: dynamicToolItem, mcpTarget: mcpTarget{Tool: "task"}}, false); err != nil {
		t.Fatal(err)
	}
	h := Handle{ref: turn.threadID, taskRegistered: true, workflowStar: true, permission: driver.Task}
	message := func(raw string) rpcMessage {
		return rpcMessage{Method: taskCall, Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","tool":"task","callId":"call","arguments":` + raw + `}`)}
	}
	const prefix = `{"state_seq":"5","page":"`
	page := prefix + strings.Repeat("x", (24<<10)-len(prefix)-2) + `"}`
	calls := 0
	hooks := driver.TaskHooks{ToolTimeout: time.Minute, Dispatch: func(_ context.Context, batch []driver.TaskWork) ([]driver.TaskResult, error) {
		calls++
		if len(batch) != 1 || batch[0].Workflow == nil || batch[0].Workflow.AfterID != "cursor" || batch[0].Prompt != "" || batch[0].Run != nil ||
			batch[0].Deadline.IsZero() || time.Until(batch[0].Deadline) > time.Minute {
			t.Fatalf("unexpected workflow batch: %+v", batch)
		}
		return []driver.TaskResult{{Text: page}}, nil
	}}
	state := message(`{"action":"state","after_id":"cursor"}`)
	if _, err := h.interaction(&turn, state, rpcID{}, hooks); err == nil {
		t.Fatal("accepted mismatched workflow binding")
	}
	hooks.WorkflowStar = true
	bad, err := h.interaction(&turn, message(`{"prompt":"delegate"}`), rpcID{}, hooks)
	if err != nil || bad.task != nil {
		t.Fatalf("raw task reached dispatch: %v", err)
	}
	req, err := h.interaction(&turn, state, rpcID{}, hooks)
	if err != nil || !req.verify() {
		t.Fatalf("workflow binding: %v", err)
	}
	out, err := req.answerTask(t.Context(), hooks)
	reply := req.taskResponse(out, "")
	var data map[string]string
	if err != nil || calls != 1 || !reply.Success || len(reply.Content) != 1 || json.Unmarshal([]byte(reply.Content[0].Text), &data) != nil || data["result"] != page || data["task_id"] != "" {
		t.Fatalf("workflow page was lost or truncated: %v", err)
	}
}
