package codexfixture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/core/testdata"
)

const fixtureTaskCall = "item/tool/call"

type HostCall struct {
	ID        string
	Tool      string
	CallID    string
	Arguments json.RawMessage
	Expect    string // success, failure, or rpc error
	Fault     string
}

type HostTurn struct {
	Calls      []HostCall
	Behavior   string
	Tokens     int
	UsageGate  string
	NextTokens int
	Text       string
}

func (f *fakeCodexServer) setHostRegistration(raw json.RawMessage) error {
	f.registered = make(map[string]bool)
	if len(raw) == 0 {
		return nil
	}
	var list []struct {
		Type, Name, Description string
		Namespace               json.RawMessage
		DeferLoading            *bool
		InputSchema             struct {
			Type                 string
			Required             []string
			AdditionalProperties *bool
			Properties           map[string]struct {
				Type               string
				MinLength          int
				MinItems, MaxItems int
				Items              struct {
					Required             []string
					AdditionalProperties *bool
					Properties           map[string]struct {
						Type string
						Enum []json.RawMessage
					}
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
		return errors.New("expected a nonempty dynamic tool registration")
	}
	for i, tool := range list {
		schema := tool.InputSchema
		if tool.Type != "function" || tool.Description == "" || tool.Namespace != nil || f.registered[tool.Name] ||
			tool.DeferLoading == nil || *tool.DeferLoading || schema.Type != "object" ||
			schema.AdditionalProperties == nil || *schema.AdditionalProperties {
			return errors.New("invalid or duplicate dynamic function")
		}
		var properties map[string]string
		required := []string{"prompt"}
		switch tool.Name {
		case "task":
			if f.setup.Behavior == "workflow" {
				required = []string{"action"}
				properties = map[string]string{
					"action": "string", "state_seq": "string", "after_id": "string", "node_id": "string",
					"task_id": "string", "model": "string", "edge_id": "string", "review_seq": "string",
					"brief": "string", "attempt_no": "integer", "port_id": "string", "question": "string",
					"issue": "string", "basis": "string", "scope": "string", "checks": "array", "outputs": "array",
				}
			} else {
				properties = map[string]string{"prompt": "string", "kind": "string", "model": "string", "effort": "string", "task_id": "string", "independent": "boolean", "worktree": "boolean", "profile_ref": "object"}
			}
		case "list_models":
			required = nil
			properties = map[string]string{"profile_ref": "object", "kind": "string", "worktree": "boolean", "offset": "integer"}
		case "task_batch":
			required = []string{"tasks"}
			properties = map[string]string{"tasks": "array"}
			tasks := schema.Properties["tasks"]
			item := tasks.Items
			independent := item.Properties["independent"]
			if i != 2 || !f.registered["task"] || !f.registered["list_models"] ||
				tasks.MinItems != 2 || tasks.MaxItems != 8 || item.AdditionalProperties == nil || *item.AdditionalProperties ||
				!slices.Equal(item.Required, []string{"prompt", "independent"}) || len(item.Properties) != 7 ||
				item.Properties["prompt"].Type != "string" || item.Properties["task_id"].Type != "" ||
				independent.Type != "boolean" || len(independent.Enum) != 1 || string(independent.Enum[0]) != "true" {
				return errors.New("invalid task batch registration")
			}
		case "generate_image":
			properties = map[string]string{"prompt": "string", "use_attachment": "boolean"}
		case "recall_context":
			if i != len(list)-1 && (i != len(list)-2 || list[i+1].Name != "task_notebook") || schema.Required != nil {
				return errors.New("unexpected recall registration order or required fields")
			}
			required = nil
			properties = map[string]string{"run_id": "string", "path": "string", "keyword": "string", "ref": "string", "offset": "integer"}
		case "task_notebook":
			if i != len(list)-1 {
				return errors.New("unexpected notebook registration order")
			}
			required = []string{"action"}
			properties = map[string]string{"action": "string", "section": "string", "offset": "integer", "expected_version": "integer", "text": "string"}
			if f.setup.Behavior == "workflow" {
				properties["through_seq"], properties["attempt_no"] = "string", "integer"
				properties["node_id"], properties["port_id"], properties["sha256"] = "string", "string", "string"
			}
		default:
			return errors.New("unexpected registered tool")
		}
		if !slices.Equal(schema.Required, required) || len(schema.Properties) != len(properties) ||
			(properties["prompt"] != "" && schema.Properties["prompt"].MinLength != 1) {
			return errors.New("invalid dynamic tool schema")
		}
		for name, kind := range properties {
			if schema.Properties[name].Type != kind {
				return fmt.Errorf("invalid %s schema property %s", tool.Name, name)
			}
		}
		f.registered[tool.Name] = true
	}
	if f.registered["list_models"] && !f.registered["task"] ||
		f.setup.Behavior == "workflow" && (!f.registered["task"] || len(list) != 1 && (len(list) != 2 || !f.registered["task_notebook"])) {
		return errors.New("invalid dynamic tool set")
	}
	return nil
}

func (call HostCall) tool() string {
	if call.Tool == "" {
		return "task"
	}
	return call.Tool
}

func (f *fakeCodexServer) sendHostCall(call HostCall) (fixtureRequest, error) {
	if !f.registered[call.tool()] && call.Fault != "unregistered" {
		return fixtureRequest{}, errors.New("attempted a fixture call without a stored registration")
	}
	if call.Fault != "missing-item" && call.Fault != "duplicate" {
		if err := f.startItem("dynamicToolCall", call.CallID, map[string]any{"tool": call.tool(), "arguments": call.Arguments, "namespace": nil}); err != nil {
			return fixtureRequest{}, err
		}
	}
	params := map[string]any{"callId": call.CallID, "tool": call.tool(), "arguments": call.Arguments}
	if f.setup.Behavior == "workflow" || call.tool() == "task_notebook" {
		params["namespace"], params["supportedResultFormat"] = nil, "structuredContent"
	}
	switch call.Fault {
	case "null-namespace":
		params["namespace"] = nil
	case "namespace":
		params["namespace"] = "unexpected"
	case "alias":
		params["CallId"] = call.CallID
	case "agent":
		params["agentId"] = "child"
	case "switch-tool":
		params["tool"] = "task"
	case "tool":
		params["tool"] = "unknown-task"
	case "turn":
		params["turnId"] = "unexpected-turn"
	case "thread":
		params["threadId"] = AltThread
	}
	req := fixtureRequest{method: fixtureTaskCall, id: call.ID, params: params}
	return req, f.sendInteraction(req)
}

func (f *fakeCodexServer) finishHostItem(call HostCall) error {
	return f.announce("item/completed", map[string]any{"item": map[string]any{
		"type": "dynamicToolCall", "id": call.CallID, "tool": call.tool(), "contentItems": []string{RPCSentinel},
	}})
}

func (f *fakeCodexServer) receiveHostResponse(req fixtureRequest, call HostCall, supervisor *testdata.Supervisor) error {
	reply, err := f.receive()
	if err != nil {
		return err
	}
	if call.Expect == "rpc error" {
		if reply.Error == nil {
			return errors.New("fixture expected a correlated task RPC error")
		}
		return f.recordInteractionReply(req, reply)
	}
	var response map[string]json.RawMessage
	var content []map[string]json.RawMessage
	var text string
	if json.Unmarshal(reply.Result, &response) != nil || len(response) != 2 ||
		string(response["success"]) != fmt.Sprint(call.Expect != "failure") ||
		json.Unmarshal(response["contentItems"], &content) != nil || len(content) != 1 || len(content[0]) != 2 ||
		string(content[0]["type"]) != `"inputText"` || json.Unmarshal(content[0]["text"], &text) != nil ||
		len(text) > 64<<10 && call.tool() != "task_batch" {
		return errors.New("invalid task response shape")
	}
	if supervisor != nil && call.tool() == "task" {
		if call.ID == `"state"` {
			var body map[string]string
			if json.Unmarshal([]byte(text), &body) != nil || body["error"] != "" {
				return errors.New("invalid workflow state response")
			}
			*supervisor = testdata.Supervisor{}
			text = body["result"]
		}
		if err := supervisor.Advance(text); err != nil {
			return err
		}
	} else if call.tool() == "task_batch" && call.Expect != "failure" {
		var page struct {
			Results []struct {
				Index  int
				Status string
			}
		}
		var args struct{ Tasks []json.RawMessage }
		if json.Unmarshal([]byte(text), &page) != nil || json.Unmarshal(call.Arguments, &args) != nil || len(page.Results) != len(args.Tasks) {
			return errors.New("invalid task batch response")
		}
		for i, item := range page.Results {
			if item.Index != i || item.Status == "" {
				return errors.New("invalid task batch receipt")
			}
		}
	} else if call.tool() == "list_models" && call.Expect != "failure" {
		var page struct{ Models []json.RawMessage }
		if json.Unmarshal([]byte(text), &page) != nil || page.Models == nil {
			return errors.New("invalid model directory response content")
		}
	} else if call.tool() == "recall_context" {
		if err := checkRecallResponse(text, call.Expect == "failure"); err != nil {
			return err
		}
	} else if call.tool() == "task_notebook" && call.Expect != "failure" {
		var page struct {
			Section string
			Version int64
			Items   []json.RawMessage
		}
		if len(text) > 10000 || json.Unmarshal([]byte(text), &page) != nil || page.Section == "" || page.Items == nil || page.Version < 0 {
			return errors.New("invalid notebook response")
		}
	} else {
		var body map[string]string
		if json.Unmarshal([]byte(text), &body) != nil || (call.Expect == "failure") != (body["error"] != "") ||
			(call.Expect != "failure" && call.tool() == "task" && body["task_id"] == "") ||
			(call.Expect != "failure" && call.tool() == "generate_image" && (len(body) != 1 || body["result"] == "")) {
			return errors.New("invalid task response content")
		}
	}
	if err := f.recordInteractionReply(req, reply); err != nil {
		return err
	}
	if (supervisor != nil || call.tool() == "recall_context" || call.tool() == "task_notebook") && call.Expect != "failure" && call.Fault != "no-echo" {
		return f.announce("item/completed", map[string]any{"item": map[string]any{
			"type": "dynamicToolCall", "id": call.CallID, "tool": call.tool(), "status": "completed",
			"namespace": nil, "arguments": call.Arguments, "success": true, "contentItems": content,
		}})
	}
	return f.finishHostItem(call)
}

func checkRecallResponse(text string, failed bool) error {
	invalid := errors.New("invalid recall response")
	if failed {
		var body map[string]string
		if json.Unmarshal([]byte(text), &body) != nil || body["error"] != "context_recall_failed" || body["result"] != "" {
			return invalid
		}
		return nil
	}
	var page struct {
		Items []struct {
			Ref     string `json:"ref"`
			Run     string `json:"run_id"`
			Kind    string `json:"kind"`
			Path    string `json:"path"`
			Excerpt string `json:"excerpt"`
		} `json:"items"`
		Next *int `json:"next_offset"`
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if len(text) > 10000 || !json.Valid([]byte(text)) || decoder.Decode(&page) != nil || page.Items == nil ||
		len(page.Items) > 8 || page.Next != nil && (*page.Next < len(page.Items) || len(page.Items) == 0) {
		return invalid
	}
	for _, item := range page.Items {
		if item.Ref == "" || item.Run == "" || item.Kind == "" || item.Excerpt == "" {
			return invalid
		}
	}
	return nil
}

func (f *fakeCodexServer) runWorkflow(input string) error {
	var supervisor testdata.Supervisor
	if err := supervisor.Advance(input); err != nil {
		return err
	}
	invoke := func(call HostCall) error {
		req, err := f.sendHostCall(call)
		if err != nil {
			return err
		}
		return f.receiveHostResponse(req, call, &supervisor)
	}
	if f.registered["task_notebook"] {
		if err := invoke(HostCall{ID: `"state"`, CallID: "item-state", Arguments: json.RawMessage(`{"action":"state"}`)}); err != nil {
			return err
		}
		if err := invoke(HostCall{ID: `"requirements"`, CallID: "item-requirements", Tool: "task_notebook", Arguments: json.RawMessage(`{"action":"read","section":"requirements"}`)}); err != nil {
			return err
		}
	}
	for supervisor.Action != "" {
		if err := invoke(HostCall{ID: fmt.Sprintf("%q", supervisor.Action), CallID: "item-" + supervisor.Action, Arguments: supervisor.Arguments}); err != nil {
			return err
		}
	}
	return f.terminal("completed")
}

func (f *fakeCodexServer) hostApproval() (fixtureRequest, error) {
	const item = "host-approval"
	cwd, _ := os.Getwd()
	req := commandFixture("31", item, "", "host-approved")
	if err := f.startItem("commandExecution", item, map[string]any{"cwd": cwd}); err != nil {
		return req, err
	}
	return req, f.sendInteraction(req)
}

func (f *fakeCodexServer) runHostTurn(turn HostTurn) error {
	if turn.Behavior == "frame-limit" {
		err := f.output.Encode(map[string]any{"method": fixtureTaskCall, "id": 1,
			"params": map[string]string{"arguments": strings.Repeat("q", 1<<20)}})
		return err
	}
	var requests []fixtureRequest
	var approval, question fixtureRequest
	for i, call := range turn.Calls {
		var err error
		if (i == 1 && turn.Behavior == "interleave") ||
			(i == 0 && (turn.Behavior == "queued-withdraw" || turn.Behavior == "duplicate-rpc-queued")) {
			approval, err = f.hostApproval()
			if err != nil {
				return err
			}
		}
		if i == 1 && turn.Behavior == "interleave" {
			question = questionFixture()
			question.params["questions"] = question.params["questions"].([]map[string]any)[:1]
			if err := f.sendInteraction(question); err != nil {
				return err
			}
		}
		req, err := f.sendHostCall(call)
		if err != nil {
			return err
		}
		requests = append(requests, req)
	}
	if turn.Behavior == "approval" {
		req, err := f.hostApproval()
		if err != nil {
			return err
		}
		return f.collectInteractions(req)
	}
	if turn.Behavior == "interleave" {
		if err := f.record(Record{Method: "host-queue-sent"}); err != nil {
			return err
		}
		if err := fakeCodexAwaitFile(".allow-parallel-notices"); err != nil {
			return err
		}
	}
	if turn.Tokens > 0 {
		if err := f.hostUsage(turn.Tokens); err != nil {
			return err
		}
	}
	if turn.UsageGate != "" {
		if err := fakeCodexAwaitFile(turn.UsageGate); err != nil {
			return err
		}
		if err := f.hostUsage(turn.NextTokens); err != nil {
			return err
		}
	}
	if turn.Text != "" && turn.Behavior == "interleave" {
		if err := f.announce("item/agentMessage/delta", map[string]any{"itemId": "host-result", "delta": turn.Text[:len(turn.Text)/2]}); err != nil {
			return err
		}
		if err := f.notificationBarrier(); err != nil {
			return err
		}
		if err := f.record(Record{Method: "host-notices-sent"}); err != nil {
			return err
		}
	}
	switch turn.Behavior {
	case "withdraw", "queued-withdraw", "item-completed", "turn-completed", "eof", "overlong", "write-withdraw", "duplicate-rpc-writing":
		return f.stopHostTurn(turn)
	case "duplicate", "duplicate-rpc-queued":
		return f.receiveHostResponse(requests[1], turn.Calls[1], nil)
	}
	for i, req := range requests {
		if i == 1 && turn.Behavior == "interleave" {
			for _, human := range []fixtureRequest{approval, question} {
				reply, err := f.receive()
				if err != nil {
					return err
				}
				if err := f.recordInteractionReply(human, reply); err != nil {
					return err
				}
			}
		}
		if err := f.receiveHostResponse(req, turn.Calls[i], nil); err != nil || turn.Calls[i].Expect == "rpc error" {
			return err
		}
	}
	if turn.Behavior == "duplicate-rpc-written" {
		repeat := turn.Calls[0]
		repeat.Fault = "duplicate"
		_, err := f.sendHostCall(repeat)
		return err
	}
	if turn.Text != "" {
		phase := "final_answer"
		if turn.Behavior == "commentary" {
			phase = "commentary"
		}
		if err := f.announce("item/completed", map[string]any{"item": map[string]string{"id": "host-result", "type": "agentMessage", "phase": phase, "text": turn.Text}}); err != nil {
			return err
		}
	}
	switch turn.Behavior {
	case "interrupted":
		return f.terminal("interrupted")
	case "interrupted-hold-exit":
		if err := f.terminal("interrupted"); err != nil {
			return err
		}
		return fakeCodexAwaitFile(".allow-interrupted-exit")
	}
	return f.terminal("completed")
}

func (f *fakeCodexServer) hostUsage(tokens int) error {
	usage := fakeCodexTokens{input: tokens}
	return f.announce("thread/tokenUsage/updated", map[string]any{"tokenUsage": map[string]any{
		"total": usage.wire(), "last": usage.wire(),
	}})
}

func (f *fakeCodexServer) stopHostTurn(turn HostTurn) error {
	call := turn.Calls[0]
	if turn.Behavior == "write-withdraw" || turn.Behavior == "duplicate-rpc-writing" {
		prefix, err := f.input.Peek(64)
		if err != nil || !strings.Contains(string(prefix), `"id":`+call.ID) {
			return errors.New("fixture expected the start of the task response write")
		}
		if err := f.record(Record{Method: "task-response-prefix", ID: call.ID}); err != nil {
			return err
		}
	}
	if err := f.record(Record{Method: "task-trigger-ready"}); err != nil {
		return err
	}
	if err := fakeCodexAwaitFile(".allow-task-trigger"); err != nil {
		return err
	}
	switch turn.Behavior {
	case "item-completed":
		return f.finishHostItem(call)
	case "turn-completed":
		return f.terminal("completed")
	case "eof":
		os.Exit(0)
	case "overlong":
		_, err := os.Stdout.Write(bytes.Repeat([]byte{'q'}, (1<<20)+32))
		return err
	case "write-withdraw", "duplicate-rpc-writing":
		var err error
		if turn.Behavior == "duplicate-rpc-writing" {
			call.Fault = "duplicate"
			_, err = f.sendHostCall(call)
		} else {
			err = f.resolveInteraction(call.ID)
		}
		if err != nil {
			return err
		}
		time.Sleep(time.Minute)
		return errors.New("fixture was not reclaimed with a partially read task response")
	default:
		return f.resolveInteraction(call.ID)
	}
	return nil
}
