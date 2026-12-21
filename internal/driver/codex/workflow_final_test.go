package codex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestWorkflowFinalCodex(t *testing.T) {
	notice := func(method, fields string) rpcMessage {
		return rpcMessage{Method: method, Params: json.RawMessage(`{"threadId":"thread","turnId":"turn",` + fields + `}`)}
	}
	old := notice("item/completed", `"item":{"id":"old","type":"agentMessage","text":"{\"review\":\"approved\"}"}`)
	tool := notice("item/completed", `"item":{"id":"tool","type":"commandExecution","aggregatedOutput":"{\"review\":\"approved\"}"}`)
	delta := notice("item/agentMessage/delta", `"itemId":"next","delta":" 前缀"`)
	final := notice("item/completed", `"item":{"id":"next","type":"agentMessage","phase":"final_answer","text":" 前缀 {\"outputs\":[]}\n"}`)
	foreign := rpcMessage{Method: "item/completed", Params: json.RawMessage(`{"threadId":"thread","turnId":"other","item":{"id":"stale","type":"agentMessage","text":"stale"}}`)}
	end := notice("turn/completed", `"turn":{"id":"turn","status":"completed"}`)
	const answer = " 前缀 {\"outputs\":[]}\n"
	const display = `{"review":"approved"}` + "\n\n" + answer
	for _, planet := range []bool{true, false} {
		var visible strings.Builder
		p := turnProjection{threadID: "thread", turnID: "turn", workflowPlanet: planet, items: map[string]*projectedItem{}, emit: func(e driver.Event) {
			if e.Type == "delta" {
				visible.WriteString(e.Text)
			}
		}}
		for _, message := range []rpcMessage{old, tool, delta, final, old, foreign, end} {
			if done, err := p.project(message); err != nil || done != (message.Method == "turn/completed") {
				t.Fatalf("%s: done=%v, err=%v", message.Method, done, err)
			}
		}
		if visible.String() != display || planet && p.final != answer || !planet && p.text.String() != display {
			t.Fatalf("planet=%v: visible=%q, final=%q, text=%q", planet, visible.String(), p.final, p.text.String())
		}
	}

	for name, messages := range map[string][]rpcMessage{
		"stream only": {delta},
		"tool":        {tool},
		"commentary":  {notice("item/completed", `"item":{"id":"next","type":"agentMessage","phase":"commentary","text":"{}"}`)},
		"started as commentary": {
			notice("item/started", `"item":{"id":"next","type":"agentMessage","phase":"commentary"}`),
			notice("item/completed", `"item":{"id":"next","type":"agentMessage","text":"{}"}`),
		},
		"question": {notice("item/completed", `"item":{"id":"next","type":"agentMessage","questions":[{}],"text":"{}"}`)},
		"prefix":   {delta, notice("item/completed", `"item":{"id":"next","type":"agentMessage","text":"other"}`)},
	} {
		p := turnProjection{threadID: "thread", turnID: "turn", workflowPlanet: true, items: map[string]*projectedItem{}, emit: func(driver.Event) {}}
		if _, err := p.project(old); err != nil || p.final == "" {
			t.Fatalf("unphased message: %v", err)
		}
		h := Handle{}
		if err := h.receiveTurn(t.Context(), &p, append(messages, end), nil, nil, driver.TaskHooks{}); err == nil || p.final != "" {
			t.Fatalf("%s accepted earlier or incomplete answer %q", name, p.final)
		}
	}
}
