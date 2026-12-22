package claude

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestSupervisorMCPApproval(t *testing.T) {
	const args = `{"action":"ask","state_seq":"3","node_id":"review","attempt_no":1,"port_id":"report","question":"PRIVATE"}`
	for _, retained := range []bool{true, false} {
		h := Handle{hostTools: driver.HostTools{TaskRegistered: true}, workflowStar: true, retainedWorkflowTools: retained}
		def := h.mcpTools()[0]
		schema := def["inputSchema"].(json.RawMessage)
		if strings.Contains(string(schema), `"ask"`) == retained {
			t.Fatal("wrong MCP schema for this workflow")
		}
		for _, raw := range []string{args, strings.Replace(args, `"attempt_no":1`, `"attempt_no":0`, 1)} {
			job, err := h.prepareInteraction(interactionJob{toolRequest: toolRequest{name: hostTaskTool, input: json.RawMessage(raw)}})
			want := !retained && raw == args
			if err != nil || (job.reply == nil) != want || want && (job.approval.Effects != driver.Task ||
				!strings.Contains(job.approval.Summary, "ask") || strings.Contains(job.approval.Summary, "PRIVATE")) {
				t.Fatal("wrong workflow approval", err)
			}
		}
	}
}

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

func TestClaudeWorkflowDeliveryReceipt(t *testing.T) {
	for _, exact := range []bool{false, true} {
		args := wireObject{"action": "step", "node_id": "doc", "state_seq": "1"}
		result := driver.TaskResult{Text: `{"inline_artifacts":[{"text":"PRIVATE"}]}`}
		var received int
		result.TrackWorkflowDelivery(func() error { received++; return nil })
		echo := result.Recall.JSON
		if !exact {
			echo = echo[:len(echo)-1]
		}
		block := wireObject{"type": "tool_result", "tool_use_id": "one", "content": echo, "is_error": false}
		f := scriptedFixture(t, initPolicy(), toolUse("one", hostTaskTool, args), callTask("call", 1, "one", args),
			fixtureAction{Reply: "call"}, rootFrame("user", wireObject{"message": wireObject{"role": "user", "content": []wireObject{block}}}), finishTurn("completed"))
		spec := f.spec("")
		spec.Selection.Permission, spec.WorkflowStar, spec.TaskRegistered = driver.AllEffects, true, true
		h := openHostFixture(t, f, spec)
		opts := noInteractions(t)
		opts.Tasks = driver.TaskHooks{WorkflowStar: true, Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
			return []driver.TaskResult{result}, nil
		}}
		if _, err := runWithBridge(h, t.Context(), turnInput, opts); err != nil {
			t.Fatal(err)
		}
		if f.taskReply(t, "call", "1", "")["result"] != result.Text || received != 0 && !exact || received != 1 && exact {
			t.Fatal("wrong workflow receipt", exact, received)
		}
	}
}
