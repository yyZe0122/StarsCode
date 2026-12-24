package codex

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestCodexDynamicRPCEnvelope(t *testing.T) {
	const line = `{"id":"17","method":"item/tool/call","params":{"arguments":{"prompt":1,"prompt":2}},"extra":true}`
	var m rpcMessage
	if !m.decode([]byte(line), false) || string(m.ID) != `"17"` || string(m.Params) != `{"arguments":{"prompt":1,"prompt":2}}` {
		t.Fatal("the RPC envelope changed or interpreted business arguments")
	}
	for _, change := range [][2]string{
		{`"id":"17",`, ""}, {`"17"`, `null`}, {`"17"`, `1.5`}, {`"17"`, `"\ud800"`},
		{`"id"`, `"ID"`}, {`"method"`, `"Method"`}, {`"params"`, `"Params"`},
		{`"extra"`, `"i\u0064"`}, {`"extra":true`, `"method":"ignored"`},
		{`"extra":true`, `"params":{}`}, {`"extra":true`, `"result":{}`},
	} {
		var bad rpcMessage
		if bad.decode([]byte(strings.Replace(line, change[0], change[1], 1)), false) {
			t.Error("accepted ambiguous RPC envelope", change)
		}
	}
}

func TestCodexDynamicCallFields(t *testing.T) {
	h := Handle{ref: "thread", taskRegistered: true, permission: driver.Task}
	hooks := driver.TaskHooks{Dispatch: func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
		panic("unexpected dispatch")
	}}
	turn := turnProjection{threadID: h.ref, turnID: "turn", items: map[string]*projectedItem{}}
	if _, err := turn.project(rpcMessage{Method: "item/started", Params: json.RawMessage(`{"threadId":"thread","turnId":"turn","item":{"type":"dynamicToolCall","id":"one","tool":"task"}}`)}); err != nil {
		t.Fatal(err)
	}
	const params = `{"threadId":"thread","turnId":"turn","callId":"one","tool":"task","arguments":{"prompt":"hello"}`
	call := rpcMessage{Method: taskCall, ID: json.RawMessage("17")}
	for _, fields := range []string{"", `,"namespace":null,"supportedResultFormat":"structuredContent"`,
		`,"futureMetadata":{"agentId":"ignored","arguments":null}`} {
		call.Params = json.RawMessage(params + fields + "}")
		req, err := h.interaction(&turn, call, rpcID{}, hooks)
		if err != nil || req.task == nil || req.task.Prompt != "hello" || req.message.Params != nil {
			t.Fatal("ordinary task needed an unannounced input proof or kept raw metadata", err)
		}
	}
	for _, field := range []string{
		`"threadId":"thread"`, `"turnId":"turn"`, `"\u0063allId":"one"`, `"tool":"task"`, `"arguments":{}`,
		`"ThreadId":"thread"`, `"TURNID":"turn"`, `"CallID":"one"`, `"Tool":"task"`, `"Arguments":{}`,
		`"namespace":"other"`, `"Namespace":null`, `"agentId":"child"`, `"AgentID":null`,
		`"supportedResultFormat":null`, `"supportedResultFormat":"text"`, `"SupportedResultFormat":"structuredContent"`,
		`"futureMetadata":1,"futureMetadata":2`,
	} {
		call.Params = json.RawMessage(params + "," + field + "}")
		if _, err := h.interaction(&turn, call, rpcID{}, hooks); err == nil {
			t.Error("accepted ambiguous tool call", field)
		}
	}
}

func TestCodexDynamicCompletionProof(t *testing.T) {
	const args = `{"action":"read","section":"requirements"}`
	const owner = `"threadId":"thread","turnId":"turn"`
	const item = `{"type":"dynamicToolCall","id":"one","tool":"task_notebook","arguments":` + args
	const echo = `,"success":true,"status":"completed","contentItems":[{"type":"inputText","text":"page"}]`
	h := Handle{ref: "thread", notebookRegistered: true}
	hooks := driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}}
	call := rpcMessage{Method: taskCall, ID: json.RawMessage("1"), Params: json.RawMessage(`{` + owner + `,"callId":"one","tool":"task_notebook","arguments":` + args + `}`)}
	for _, tc := range []struct {
		change, replacement string
		invalid, received   bool
	}{
		{"requirements", "notes", true, false},
		{"task_notebook", "task", true, false},
		{`"success":true`, `"Success":true`, true, false},
		{`"contentItems"`, `"contentItems":[],"contentItems"`, true, false},
		{`"text":"page"`, `"text":"wrong","text":"page"`, false, false},
		{`"text":"page"`, `"text":"page","url":"extra"`, false, false},
		{args, `{"section":"requirements","action":"read"}`, false, true},
	} {
		turn := turnProjection{threadID: h.ref, turnID: "turn", items: map[string]*projectedItem{}}
		start := rpcMessage{Method: "item/started", Params: json.RawMessage(`{` + owner + `,"item":` + item + `}}`)}
		if _, err := turn.project(start); err != nil {
			t.Fatal(err)
		}
		if _, err := h.interaction(&turn, call, rpcID{}, hooks); err != nil {
			t.Fatal(err)
		}
		got := false
		turn.items["one"].recall = func(text string) error { got = text == "page"; return nil }
		raw := strings.Replace(`{`+owner+`,"item":`+item+echo+`}}`, tc.change, tc.replacement, 1)
		_, err := turn.project(rpcMessage{Method: "item/completed", Params: json.RawMessage(raw)})
		if (err != nil) != tc.invalid || got != tc.received {
			t.Error("wrong receipt or completion status", tc, got, err)
		}
	}
}

func TestCodexDynamicItemOwnership(t *testing.T) {
	const notice = `{"threadId":"thread","turnId":"turn","futureMetadata":true,"item":{"type":"dynamicToolCall","id":"one","tool":"task_notebook","namespace":null,"arguments":{"action":"read","section":"requirements"}}}`
	for _, method := range []string{"item/started", "item/completed"} {
		for _, change := range [][2]string{
			{`"futureMetadata":true`, `"agentId":"child"`}, {`"futureMetadata":true`, `"THREADID":"thread"`},
			{`"item":`, `"item":{},"item":`}, {`"namespace":null`, `"agentId":"child"`},
			{`"namespace":null`, `"namespace":"foreign"`}, {`"namespace":null`, `"id":"one"`},
			{`"namespace":null`, `"Tool":"task_notebook"`}, {`"namespace":null`, `"AGENTID":null`},
			{`"namespace":null`, `"Arguments":null`}, {`"namespace":null`, `"Namespace":null`},
		} {
			turn := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{}}
			if method == "item/completed" {
				if _, err := turn.project(rpcMessage{Method: "item/started", Params: json.RawMessage(notice)}); err != nil {
					t.Fatal(err)
				}
			}
			raw := strings.Replace(notice, change[0], change[1], 1)
			_, err := turn.project(rpcMessage{Method: method, Params: json.RawMessage(raw)})
			if f := providerapi.FailureOf(err); f == nil || f.Source != "codex" || f.Code != "protocol_invalid" {
				t.Error("wrong dynamic item rejection", method, change, err)
			}
		}
	}
}
