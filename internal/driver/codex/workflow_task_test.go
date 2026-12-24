package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestRetainedWorkflowTools(t *testing.T) {
	host := driver.HostTools{TaskRegistered: true, NotebookRegistered: true}
	spec := driver.TurnSpec{HostTools: host, WorkflowStar: true, RetainedWorkflowTools: true}
	for lang, proof := range map[promptlang.Language]string{
		promptlang.EN: "fccff8a075faf7b199eaa6344bf322d754440551545c1bb78fbffea796e71e1f",
		promptlang.ZH: "3ca318b6537fe44396450ec82fb2d94e7a93d20795fc863b5a129760182094b6",
	} {
		tools := dynamicToolsFor(host, true, true, lang)
		prior := Binding{RegistrationLanguage: lang, PriorToolsSHA256: proof}
		if got, err := prior.registrationDigest("thread", spec, tools); err != nil || got != proof || toolsDigest(tools) != proof {
			t.Fatal("original registration cannot resume", lang, got, err)
		}
		prior.PriorToolsSHA256 = ToolsSHA256For(host, true, lang)
		if _, err := prior.registrationDigest("thread", spec, tools); err == nil {
			t.Fatal("changed registration accepted on retained workflow")
		}
	}
}

func TestWorkflowTaskCodex(t *testing.T) {
	var defs []struct {
		Name        string
		InputSchema json.RawMessage
	}
	if json.Unmarshal(taskDefinitions(true), &defs) != nil || len(defs) != 1 || defs[0].Name != "task" || string(defs[0].InputSchema) != driver.WorkflowTaskSchema {
		t.Fatal("unexpected workflow tool definition")
	}
	turn := turnProjection{threadID: "thread", turnID: "turn", workflowStar: true, items: map[string]*projectedItem{}}
	if err := turn.lifecycle(itemNotice{ID: "call", Type: dynamicToolItem, mcpTarget: mcpTarget{Tool: "task"}}, false); err != nil {
		t.Fatal(err)
	}
	h := Handle{ref: turn.threadID, taskRegistered: true, workflowStar: true, permission: driver.Task}
	message := func(raw string) rpcMessage {
		return rpcMessage{Method: taskCall, ID: json.RawMessage("1"), Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","tool":"task","callId":"call","arguments":` + raw + `}`)}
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
	hooks.Parent = driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}
	bad, err := h.interaction(&turn, message(`{"prompt":"delegate"}`), rpcID{}, hooks)
	if err != nil || bad.task != nil {
		t.Fatalf("raw task reached dispatch: %v", err)
	}
	for input, field := range map[string]string{
		`{"action":"state","state_seq":"PRIVATE"}`:                                       "state_seq",
		`{"action":"step","state_seq":"1","node_id":"PRIVATE","\u006eode_id":"PRIVATE"}`: "duplicated",
		`{"action":"rework","state_seq":"1","edge_id":"PRIVATE","review_seq":2}`:         "review_seq",
	} {
		invalid, err := h.interaction(&turn, message(input), rpcID{}, hooks)
		if err != nil || invalid.task != nil {
			t.Fatal("invalid tool request escaped validation", err)
		}
		out, err := invalid.answerTask(t.Context(), hooks)
		reply := invalid.taskResponse(out, "en")
		var data map[string]string
		if err != nil || reply.Success || len(reply.Content) != 1 || json.Unmarshal([]byte(reply.Content[0].Text), &data) != nil ||
			data["error"] != "invalid_selection" || !strings.Contains(data["result"], field) || strings.Contains(reply.Content[0].Text, "PRIVATE") {
			t.Fatal("unsafe or missing field correction", reply, err)
		}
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
	const ask = `{"action":"ask","state_seq":"5","node_id":"doc","attempt_no":1,"port_id":"p","question":"which version?"}`
	announce := func(args string) {
		t.Helper()
		turn.items = map[string]*projectedItem{}
		if err := turn.lifecycle(itemNotice{ID: "call", Type: dynamicToolItem, mcpTarget: mcpTarget{Tool: "task"}, Arguments: json.RawMessage(args)}, false); err != nil {
			t.Fatal(err)
		}
	}
	// Removing the private part of an announced action must not turn it
	// into an unchecked public action on the same call ID.
	for _, tc := range []struct{ announced, called string }{
		{`{"action":"complete","state_seq":"5","checks":[{"requirement_seq":"1","verdict":"failed"}]}`, `{"action":"complete","state_seq":"5"}`},
		{`{"action":"step","state_seq":"5","node_id":"doc","brief":"review"}`, `{"action":"step","state_seq":"5","node_id":"doc"}`},
		{ask, `{"action":"state"}`},
	} {
		announce(tc.announced)
		if req, err := h.interaction(&turn, message(tc.called), rpcID{}, hooks); err == nil || req.task != nil {
			t.Errorf("accepted a changed workflow request: %s", tc.called)
		} else if f := providerapi.FailureOf(err); f == nil || f.Code != "protocol_invalid" || f.RuntimeReason != "tool_input" || f.Check != "" {
			t.Errorf("missing input proof diagnostic: %+v", f)
		}
		announce(tc.announced)
		if req, err := h.interaction(&turn, message(tc.announced), rpcID{}, hooks); err != nil || req.task == nil {
			t.Errorf("rejected the original workflow request: %v", err)
		}
	}
	announce(ask)
	turn.contextRoom = new(int64(64))
	for _, raw := range []string{ask, strings.Replace(ask, `"attempt_no":1`, `"attempt_no":2`, 1)} {
		call := message(raw)
		req, err := h.interaction(&turn, call, rpcID{}, hooks)
		if (err == nil && req.task != nil && req.task.Workflow.Question == "which version?") != (raw == ask) {
			t.Fatal("supplemental question did not match its announced version", err)
		}
		if raw == ask && (req.task.WorkflowResultTokens == nil || *req.task.WorkflowResultTokens != 64) {
			t.Fatal("lost remaining context for the follow-up reply")
		}
	}
}
