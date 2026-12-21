package codex

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestCodexToolCallMarkerIsLocalToTurn(t *testing.T) {
	const id = "private-backend-id"
	var events []driver.Event
	for i := range 2 {
		p := turnProjection{items: map[string]*projectedItem{}, emit: func(e driver.Event) { events = append(events, e) }}
		item := itemNotice{ID: id, Type: "webSearch"}
		if err := p.lifecycle(item, false); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := p.lifecycle(item, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(events) != 3 || events[0].ToolCall == nil || events[1].ToolCall == nil ||
		events[0].ToolCall == events[1].ToolCall || events[2].ToolCall != events[1].ToolCall {
		t.Fatal("a reused backend ID settled an incomplete call from another turn")
	}
	raw, err := json.Marshal(events)
	if err != nil || strings.Contains(string(raw), id) || strings.Contains(string(raw), "tool_call") || strings.Contains(string(raw), "StartSeq") {
		t.Fatal("an internal identifier or marker escaped the driver")
	}
}

func TestCodexMessagePhases(t *testing.T) {
	var events []driver.Event
	p := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{},
		emit: func(e driver.Event) { events = append(events, e) }}
	send := func(method, fields string) {
		t.Helper()
		raw := json.RawMessage(`{"threadId":"thread","turnId":"turn",` + fields + `}`)
		if _, err := p.project(rpcMessage{Method: method, Params: raw}); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(want ...driver.Event) {
		t.Helper()
		if !slices.Equal(events, want) {
			t.Fatalf("got %+v, want %+v", events, want)
		}
		events = nil
	}
	send("item/started", `"item":{"type":"agentMessage","id":"a","phase":"commentary"}`)
	send("item/agentMessage/delta", `"itemId":"a","delta":"Plan"`)
	expect(driver.Event{Type: "thinking", Text: "Plan"})
	send("item/started", `"item":{"type":"agentMessage","id":"b","phase":"final_answer"}`)
	send("item/agentMessage/delta", `"itemId":"b","delta":"VIO"`)
	expect(driver.Event{Type: "delta", Text: "VIO"})
	send("item/completed", `"item":{"type":"agentMessage","id":"a","phase":null,"text":"Plan…"}`)
	send("item/started", `"item":{"type":"webSearch","id":"tool"}`)
	send("item/agentMessage/delta", `"itemId":"b","delta":"LET"`)
	send("item/completed", `"item":{"type":"agentMessage","id":"b","text":"VIOLET-65"}`)
	expect(driver.Event{Type: "thinking", Text: "…"}, driver.Event{Type: "tool_start", Tool: "web", ToolCall: p.items["tool"].marker},
		driver.Event{Type: "delta", Text: "LET"}, driver.Event{Type: "delta", Text: "-65"})

	send("item/started", `"item":{"type":"agentMessage","id":"c","phase":null}`)
	send("item/agentMessage/delta", `"itemId":"c","delta":"次"`)
	send("item/agentMessage/delta", `"itemId":"c","delta":"条"`)
	foreign := json.RawMessage(`{"threadId":"foreign","turnId":"turn","item":{"type":"agentMessage","id":"c","phase":"commentary","text":"wrong"}}`)
	if _, err := p.project(rpcMessage{Method: "item/completed", Params: foreign}); err != nil {
		t.Fatal(err)
	}
	expect(driver.Event{Type: driver.EventMessagePreview, Text: "次"}, driver.Event{Type: driver.EventMessagePreview, Text: "条"})
	send("item/completed", `"item":{"type":"agentMessage","id":"c","phase":"final_answer","text":"次条！"}`)
	send("item/completed", `"item":{"type":"agentMessage","id":"c","phase":"final_answer","text":"次条！"}`)
	send("item/agentMessage/delta", `"itemId":"c","delta":"stale"`)
	expect(driver.Event{Type: driver.EventMessagePreview}, driver.Event{Type: "delta", Text: "\n\n次条！"})

	send("item/started", `"item":{"type":"agentMessage","id":"q","questions":[{"title":"private"}]}`)
	send("item/agentMessage/delta", `"itemId":"q","delta":"private"`)
	send("item/completed", `"item":{"type":"agentMessage","id":"q","text":"private"}`)
	send("item/completed", `"item":{"type":"agentMessage","id":"q2","questions":[{}],"text":"private"}`)
	expect()
	send("item/completed", `"item":{"type":"agentMessage","id":"one","text":"one"}`)
	send("item/completed", `"item":{"type":"agentMessage","id":"two","phase":null,"text":"two"}`)
	send("turn/completed", `"turn":{"id":"turn","status":"completed"}`)
	send("item/agentMessage/delta", `"itemId":"late","delta":"late"`)
	expect(driver.Event{Type: "delta", Text: "\n\none"}, driver.Event{Type: "delta", Text: "\n\ntwo"})
	if p.text.String() != "VIOLET-65\n\n次条！\n\none\n\ntwo" {
		t.Fatalf("answer = %q", p.text.String())
	}
}

func TestCodexOverlappingAnswersKeepOrderAndSeparateEvidence(t *testing.T) {
	var events []driver.Event
	p := turnProjection{childFinal: true, items: map[string]*projectedItem{},
		emit: func(e driver.Event) { events = append(events, e) }}
	start := itemNotice{ID: "first", Type: "agentMessage", Phase: json.RawMessage(`"final_answer"`)}
	if err := p.lifecycle(start, false); err != nil {
		t.Fatal(err)
	}
	if err := p.delta(start.ID, start.Type, 0, "A"); err != nil {
		t.Fatal(err)
	}
	second := start
	second.ID = "second"
	if err := p.lifecycle(second, false); err != nil {
		t.Fatal(err)
	}
	second.Text, second.Phase = "B", json.RawMessage("null")
	if err := p.lifecycle(second, true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []driver.Event{{Type: "delta", Text: "A"}}) || p.final != "" {
		t.Fatalf("second answer split the first or supplied unverified evidence: %+v, %q", events, p.final)
	}
	start.Text = "A1"
	if err := p.lifecycle(start, true); err != nil {
		t.Fatal(err)
	}
	want := []driver.Event{{Type: "delta", Text: "A"}, {Type: "delta", Text: "1"}, {Type: "delta", Text: "\n\nB"}}
	if !slices.Equal(events, want) || p.text.String() != "A1\n\nB" || p.final != "" {
		t.Fatalf("events=%+v, answer=%q, evidence=%q", events, p.text.String(), p.final)
	}
}

func TestCodexPendingTextSettlesOnce(t *testing.T) {
	for _, state := range []string{"completed", "failed", "interrupted"} {
		t.Run(state, func(t *testing.T) {
			var events []driver.Event
			p := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{},
				emit: func(e driver.Event) { events = append(events, e) }}
			if err := p.delta("one", "agentMessage", 0, "pending"); err != nil {
				t.Fatal(err)
			}
			want := []driver.Event{{Type: driver.EventMessagePreview, Text: "pending"}}
			if p.text.Len() != 0 || !slices.Equal(events, want) {
				t.Fatal("unclassified delta became a reply")
			}
			done, err := p.project(rpcMessage{Method: "turn/completed", Params: json.RawMessage(
				`{"threadId":"thread","turn":{"id":"turn","status":"` + state + `"}}`)})
			want = append(want, driver.Event{Type: driver.EventMessagePreview})
			var answer string
			if state == "completed" {
				answer = "pending"
				want = append(want, driver.Event{Type: "delta", Text: answer})
			}
			if !done || (err == nil) != (state == "completed") || !slices.Equal(events, want) || p.text.String() != answer {
				t.Fatalf("done=%v, err=%v, events=%+v, answer=%q", done, err, events, p.text.String())
			}
		})
	}
}

func TestCodexAbortedTurnKeepsQueuedAnswers(t *testing.T) {
	notice := func(method, fields string) rpcMessage {
		return rpcMessage{Method: method, Params: json.RawMessage(`{"threadId":"thread","turnId":"turn",` + fields + `}`)}
	}
	for _, tc := range []struct {
		exit  string
		cause error
		code  string
	}{
		{"failed", nil, "turn_failed"},
		{"interrupted", ErrInterrupted, ""},
		{"invalid", nil, "protocol_invalid"},
		{"eof", errAppServerExit, ""},
		{"cancel", context.Canceled, ""},
		{"bad prefix", nil, ""},
	} {
		t.Run(tc.exit, func(t *testing.T) {
			var events []driver.Event
			p := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{},
				emit: func(e driver.Event) { events = append(events, e) }}
			for _, msg := range []rpcMessage{
				notice("item/completed", `"item":{"id":"first","type":"agentMessage","text":"first"}`),
				notice("item/agentMessage/delta", `"itemId":"a","delta":"preview"`),
				notice("item/completed", `"item":{"id":"b","type":"agentMessage","phase":"final_answer","text":"答案"}`),
				notice("item/started", `"item":{"id":"c","type":"agentMessage","phase":"final_answer"}`),
				notice("item/agentMessage/delta", `"itemId":"c","delta":"partial"`),
				notice("item/completed", `"item":{"id":"d","type":"agentMessage","phase":null,"text":"last"}`),
			} {
				if _, err := p.project(msg); err != nil {
					t.Fatal(err)
				}
			}
			want := []driver.Event{{Type: "delta", Text: "first"}, {Type: driver.EventMessagePreview, Text: "preview"}}
			if !slices.Equal(events, want) || p.text.String() != "first" {
				t.Fatal("overtook the unclassified message", events, p.text.String())
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h := Handle{rpc: &transport{incoming: make(chan rpcRead)}}
			close(h.rpc.incoming)
			var end []rpcMessage
			switch tc.exit {
			case "cancel":
				cancel()
			case "bad prefix":
				end = []rpcMessage{notice("item/completed", `"item":{"id":"a","type":"agentMessage","phase":"final_answer","text":"different"}`)}
			case "failed", "interrupted", "invalid":
				end = []rpcMessage{notice("turn/completed", `"turn":{"id":"turn","status":"`+tc.exit+`"}`)}
			}
			err := h.receiveTurn(ctx, &p, end, nil, nil, driver.TaskHooks{})
			if err == nil || tc.cause != nil && !errors.Is(err, tc.cause) ||
				tc.exit == "bad prefix" && !strings.Contains(err.Error(), "streamed prefix") {
				t.Fatalf("unexpected turn result: %v", err)
			}
			if tc.code != "" && !reflect.DeepEqual(providerapi.FailureOf(err), providerapi.OfficialFailure(ID, tc.code)) {
				t.Fatalf("lost failure %s: %v", tc.code, err)
			}
			want = append(want, driver.Event{Type: driver.EventMessagePreview}, driver.Event{Type: "delta", Text: "\n\n答案"},
				driver.Event{Type: "delta", Text: "\n\npartial"}, driver.Event{Type: "delta", Text: "\n\nlast"})
			if !slices.Equal(events, want) || p.text.String() != "first\n\n答案\n\npartial\n\nlast" {
				t.Fatalf("events=%+v, answer=%q", events, p.text.String())
			}
		})
	}
}

func TestCodexLatePhaseUTF8AndPrefix(t *testing.T) {
	var preview, process strings.Builder
	p := turnProjection{items: map[string]*projectedItem{}, emit: func(e driver.Event) {
		if !utf8.ValidString(e.Text) || len(e.Text) > 32<<10 {
			t.Fatalf("invalid chunk of %d bytes", len(e.Text))
		}
		switch e.Type {
		case driver.EventMessagePreview:
			preview.WriteString(e.Text)
		case "thinking":
			process.WriteString(e.Text)
		default:
			t.Fatalf("unexpected event %s", e.Type)
		}
	}}
	text := strings.Repeat("中🙂", 10000)
	if err := p.delta("one", "agentMessage", 0, text); err != nil {
		t.Fatal(err)
	}
	item := itemNotice{ID: "one", Type: "agentMessage", Phase: json.RawMessage(`"commentary"`), Text: text + "！"}
	if err := p.lifecycle(item, true); err != nil || preview.String() != text || process.String() != item.Text || p.text.Len() != 0 {
		t.Fatalf("invalid completed commentary: %v", err)
	}
	if err := p.delta("two", "agentMessage", 0, "prefix"); err != nil {
		t.Fatal(err)
	}
	item.ID, item.Text = "two", "mismatch"
	if err := p.lifecycle(item, true); err == nil || process.String() != text+"！" || p.text.Len() != 0 {
		t.Fatal("accepted a different prefix while classifying commentary")
	}
}

func TestCodexToolStatusMatchesSettlement(t *testing.T) {
	var events []driver.Event
	p := turnProjection{threadID: "thread", turnID: "turn", items: map[string]*projectedItem{},
		emit: func(e driver.Event) { events = append(events, e) }}
	project := func(method, id, status string, exit *int) {
		t.Helper()
		item := map[string]any{
			"type": "commandExecution", "id": id, "exitCode": exit, "command": "private-command",
			"aggregatedOutput": "private-output", "error": "private-error", "cwd": "private-path",
		}
		if status != "" {
			item["status"] = status
		}
		params, err := json.Marshal(map[string]any{"threadId": "thread", "turnId": "turn", "item": item})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.project(rpcMessage{Method: method, Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	project("item/started", "one", "inProgress", nil)
	project("item/started", "two", "inProgress", nil)
	if err := p.progress("one", "commandExecution"); err != nil {
		t.Fatal(err)
	}
	project("item/completed", "two", "completed", new(0))
	project("item/completed", "one", "completed", new(1))
	project("item/completed", "one", "completed", new(0))
	if len(events) != 5 || events[0].ToolCall == nil || events[1].ToolCall == nil || events[0].ToolCall == events[1].ToolCall ||
		events[2].ToolCall != events[0].ToolCall || events[3].ToolCall != events[1].ToolCall || events[4].ToolCall != events[0].ToolCall {
		t.Fatal("interleaved command events did not retain their item identity")
	}
	project("item/completed", "three", "failed", new(0))
	project("item/completed", "four", "interrupted", nil)
	project("item/completed", "five", "declined", nil)
	project("item/completed", "six", "", nil)
	project("item/completed", "seven", "private-status", nil)
	var statuses []string
	var proofs []driver.ToolEvidence
	for _, e := range events {
		if e.Type == "tool_end" {
			statuses = append(statuses, e.Text)
			proofs = append(proofs, *e.ToolEvidence)
		}
	}
	want := []driver.ToolEvidence{
		{Kind: "shell", State: "completed", ExitCode: new(0)},
		{Kind: "shell", State: "failed", ExitCode: new(1), Reason: "nonzero_exit"},
		{Kind: "shell", State: "failed", ExitCode: new(0)},
		{Kind: "shell", State: "interrupted"}, {Kind: "shell", State: "declined"},
		{Kind: "shell", State: "unknown"}, {Kind: "shell", State: "unknown"},
	}
	if !reflect.DeepEqual(proofs, want) || !reflect.DeepEqual(statuses, []string{"completed", "failed", "failed", "interrupted", "declined", "", ""}) {
		t.Fatalf("public=%q private=%+v", statuses, proofs)
	}
	raw, err := json.Marshal(events)
	if err != nil || strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "nonzero_exit") {
		t.Fatal("private tool details reached the public projection")
	}
}
