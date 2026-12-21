package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestACPCommandOverflowClearsSnapshot(t *testing.T) {
	commands := make([]wireObject, 129)
	for i := range commands {
		commands[i] = wireObject{"name": fmt.Sprintf("cmd%d", i), "description": "display"}
	}
	update := func(rows []wireObject) json.RawMessage {
		return asJSON(wireObject{"sessionUpdate": "available_commands_update", "availableCommands": rows})
	}
	s := turnScenario("script")
	s.BindingUpdates = []json.RawMessage{update(commands[:128])}
	commands[128]["description"] = wireSecret
	s.Updates = []json.RawMessage{update(commands), messageChunk("agent_message_chunk", "ok")}
	f := newFixture(t, s)
	h := f.open(t, t.Context())
	var log eventLog
	got, err := h.RunTurn(t.Context(), turnInput, driver.TurnOptions{Approve: unexpectedFixtureApproval, Emit: log.emit})
	events := log.snapshot()
	if err != nil || got != "ok" || len(events) != 3 || events[0].Type != driver.EventCommands || len(events[0].Commands.Commands) != 128 ||
		events[1].Type != driver.EventCommands || events[1].Commands.Commands == nil || len(events[1].Commands.Commands) != 0 ||
		strings.Contains(string(asJSON(events)), wireSecret) {
		t.Fatalf("large command list: reply=%q, events=%d, err=%v", got, len(events), err)
	}
	requireTreeClose(t, h)
	f.requests(t, "initialize", "session/new", "session/prompt")
	p := turnProjection{staging: true}
	for _, invalid := range []wireObject{nil, {"name": "cmd0"}, {"name": "bad name"}, {"name": "last", "input": 42}, {"name": "last", "description": strings.Repeat("a", 4097)}} {
		commands[128] = invalid
		fields, _ := decodeObject(update(commands))
		if _, err := p.update(fields); !errors.Is(err, errInvalidUpdate) || len(p.staged) != 0 {
			t.Fatalf("bad command in oversized list: %v", err)
		}
	}
}

func TestACPToolStatusByProfile(t *testing.T) {
	for _, tc := range []struct {
		name, instance string
		kimi           bool
		want           []string
	}{
		{"Kimi", "", true, []string{"read/completed", "execute/failed"}},
		{"local command", "local", false, []string{"read/completed", "execute/failed"}},
		{"other ACP", "", false, []string{"read/", "execute/"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := turnProjection{kimi: tc.kimi, instance: tc.instance, tools: map[string]toolProjection{}, staging: true}
			for _, raw := range []string{
				`{"sessionUpdate":"tool_call","toolCallId":"1:a","title":"private-title","kind":"execute","rawInput":{"command":"private-command"}}`,
				`{"sessionUpdate":"tool_call","toolCallId":"1:b","title":"private-title","kind":"read"}`,
				`{"sessionUpdate":"tool_call","toolCallId":"1:c","title":"private-title","kind":"read"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"1:b","status":"completed","rawOutput":"private-output"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"1:a","status":"failed","content":[],"error":"private-error"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"1:a","status":"failed"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"1:c","rawOutput":"success"}`,
			} {
				fields, ok := decodeObject([]byte(raw))
				if !ok {
					t.Fatal("invalid test update")
				}
				if _, err := p.update(fields); err != nil {
					t.Fatal(err)
				}
			}
			var statuses, proofs []string
			if len(p.staged) != 5 || p.staged[0].ToolCall == nil || p.staged[1].ToolCall == nil || p.staged[0].ToolCall == p.staged[1].ToolCall ||
				p.staged[3].ToolCall != p.staged[1].ToolCall || p.staged[4].ToolCall != p.staged[0].ToolCall {
				t.Fatal("interleaved settlements did not retain their toolCall identity")
			}
			for _, e := range p.staged {
				if e.Type == "tool_end" {
					statuses = append(statuses, e.Tool+"/"+e.Text)
					proofs = append(proofs, e.ToolEvidence.Kind+"/"+e.ToolEvidence.State)
				}
			}
			if !slices.Equal(statuses, tc.want) || !slices.Equal(proofs, []string{"read/completed", "shell/failed"}) {
				t.Fatalf("public=%q private=%q", statuses, proofs)
			}
			if strings.Contains(string(asJSON(p.staged)), "private-") {
				t.Fatal("private tool details reached the public projection")
			}
		})
	}
}

func TestKimiCancelledTurnOnlyPublishesOwnedSettlements(t *testing.T) {
	s := turnScenario("script")
	s.SessionResult = bindingResult(opaqueRef, kimiModeOptions(testModel, "mode", "mode", kimiDefaultMode))
	s.Updates = []json.RawMessage{
		json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"1:pending","kind":"read"}`),
		json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"1:finished","kind":"edit","status":"failed","rawOutput":"private-error"}`),
		json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"2:foreign","kind":"execute","status":"completed"}`),
		json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"1:thought","kind":"think","status":"completed"}`),
	}
	s.PromptResult = json.RawMessage(`{"stopReason":"cancelled"}`)
	f := namedKimi(t, newFixture(t, s), true)
	h := f.open(t, t.Context())
	var log eventLog
	_, err := h.RunTurn(t.Context(), turnInput, driver.TurnOptions{Emit: log.emit, Approve: unexpectedFixtureApproval})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	requireTreeClose(t, h)
	var statuses []string
	for _, e := range log.snapshot() {
		if (e.Type == "tool_start" || e.Type == "tool_end") && (e.ToolCall != nil) != (e.Tool != "execute") {
			t.Fatalf("wrong marker ownership for %s/%s", e.Tool, e.Type)
		}
		if e.Type == "tool_end" {
			statuses = append(statuses, e.Tool+"/"+e.Text)
		}
	}
	if !slices.Equal(statuses, []string{"edit/failed", "execute/", "think/"}) {
		t.Fatalf("unexpected settlements %q", statuses)
	}
}
