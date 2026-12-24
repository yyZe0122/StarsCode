package codex

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestCodexTaskProfileRef(t *testing.T) {
	var defs []struct {
		Name, Type  string
		InputSchema struct {
			Required   []string
			Properties map[string]json.RawMessage
		}
	}
	if json.Unmarshal(taskDefinitions(false), &defs) != nil || len(defs) != 1 || defs[0].Type != "function" || defs[0].Name != "task" ||
		!slices.Equal(defs[0].InputSchema.Required, []string{"prompt"}) ||
		string(defs[0].InputSchema.Properties["profile_ref"]) != driver.TaskProfileRefSchema {
		t.Fatal("unexpected dynamic task tool definition")
	}

	ref := driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: "review", Revision: strings.Repeat("b", 64)}
	raw, _ := json.Marshal(ref)
	msg := rpcMessage{Method: taskCall, ID: json.RawMessage("1"), Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","tool":"task","callId":"call",
		"arguments":{"prompt":"inspect","profile_ref":` + string(raw) + `}}`)}
	turn := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{}}
	if err := turn.lifecycle(itemNotice{ID: "call", Type: dynamicToolItem, mcpTarget: mcpTarget{Tool: "task"}}, false); err != nil {
		t.Fatal(err)
	}
	var batch []driver.TaskWork
	hooks := driver.TaskHooks{Dispatch: func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
		batch = work
		return []driver.TaskResult{{Err: driver.ProfileConflict}}, nil
	}}
	h := Handle{ref: turn.threadID, taskRegistered: true}
	if _, err := h.interaction(&turn, msg, rpcID{}, hooks); err == nil {
		t.Fatal("profile_ref bypassed Task permission")
	}
	h.permission = driver.Task
	req, err := h.interaction(&turn, msg, rpcID{}, hooks)
	if err != nil || !req.verify() {
		t.Fatalf("failed to bind dynamic task: %v", err)
	}
	out, err := req.answerTask(t.Context(), hooks)
	if err != nil || out.Err != driver.ProfileConflict || len(batch) != 1 || batch[0].Prompt != "inspect" ||
		batch[0].Spec.ProfileRef == nil || *batch[0].Spec.ProfileRef != ref || batch[0].Spec.Selection != (driver.Selection{}) {
		t.Fatalf("incorrect Codex dispatch: %+v, %v", batch, err)
	}
}
