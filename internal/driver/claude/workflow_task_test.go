package claude

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestWorkflowTaskClaude(t *testing.T) {
	open := func(f fixture) *Handle {
		spec := f.spec("")
		spec.Selection.Permission, spec.WorkflowStar, spec.TaskRegistered = driver.AllEffects, true, true
		h, err := f.backend().Open(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = h.Close(context.Background()) })
		return h.(*Handle)
	}
	f := newFixture(t, "turn-task-discovery")
	h := open(f)
	list := f.mcpReply(t, "policy-mcp-list", `"9007199254740993"`)
	var defs struct {
		Tools []struct {
			Name        string
			InputSchema struct {
				Required   []string
				Properties map[string]json.RawMessage
			}
		}
	}
	if json.Unmarshal(list.Result, &defs) != nil || len(defs.Tools) != 1 || defs.Tools[0].Name != "task" {
		t.Fatal("missing workflow tool")
	}
	schema := defs.Tools[0].InputSchema
	if len(schema.Required) != 1 || schema.Required[0] != "action" || schema.Properties["state_seq"] == nil || schema.Properties["prompt"] != nil {
		t.Fatal("ordinary task exposed before turn")
	}
	_, err := runWithBridge(h, t.Context(), turnInput, noTaskDispatch(t))
	checkTurnError(t, err, driver.PermissionUnsupported)

	raw := wireObject{"prompt": wireSentinel}
	args := wireObject{"action": "state", "after_id": wireSentinel}
	f = scriptedFixture(t, initPolicy(),
		toolUse("bad", hostTaskTool, raw), callTask("bad-call", 1, "bad", raw), fixtureAction{Reply: "bad-call"}, toolResult("bad"),
		toolUse("tool", hostTaskTool, args), approveTask("approve", "tool", args), fixtureAction{Reply: "approve"},
		callTask("call", 2, "tool", args), fixtureAction{Reply: "call"}, toolResult("tool"), finishTurn("completed"))
	h = open(f)
	const prefix = `{"state_seq":"9","page":"`
	page := prefix + strings.Repeat("x", (24<<10)-len(prefix)-2) + `"}`
	var events []driver.Event
	var approved bool
	var calls int
	opts := noInteractions(t)
	opts.Emit = func(event driver.Event) { events = append(events, event) }
	opts.Approve = func(_ context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
		approved = req.Effects == driver.Task && !strings.Contains(req.Summary, wireSentinel)
		return driver.Allow, nil
	}
	opts.Tasks = driver.TaskHooks{WorkflowStar: true, ToolTimeout: time.Minute, Dispatch: func(_ context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
		calls++
		if !approved || len(work) != 1 || work[0].Workflow == nil || work[0].Workflow.AfterID != wireSentinel || work[0].Prompt != "" || work[0].Run != nil ||
			work[0].Deadline.IsZero() || time.Until(work[0].Deadline) > time.Minute {
			t.Error("unapproved or invalid workflow dispatch")
		}
		return []driver.TaskResult{{Text: page}}, nil
	}}
	if _, err := runWithBridge(h, t.Context(), turnInput, opts); err != nil {
		t.Fatal(err)
	}
	closeTree(t, h)
	f.taskReply(t, "bad-call", "1", "invalid_selection")
	data := f.taskReply(t, "call", "2", "")
	if calls != 1 || data["result"] != page || data["task_id"] != "" {
		t.Fatal("workflow page was lost or truncated")
	}
	checkRedacted(t, events, wireSentinel, "state_seq", "after_id")
}
