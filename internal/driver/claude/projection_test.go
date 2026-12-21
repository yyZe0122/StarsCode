package claude

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestClaudeToolStatusMatchesExplicitResult(t *testing.T) {
	var events []driver.Event
	p := turnProjection{tools: map[string]*toolCall{}, publish: func(e driver.Event) { events = append(events, e) }}
	if err := p.assistant(streamFrame{Message: json.RawMessage(`{"role":"assistant","content":[
		{"type":"tool_use","id":"a","name":"Bash","input":{"command":"private-command"}},
		{"type":"tool_use","id":"b","name":"Read","input":{"file_path":"private-path"}},
		{"type":"tool_use","id":"c","name":"Write","input":{}},
		{"type":"tool_use","id":"d","name":"Glob","input":{}},
		{"type":"tool_use","id":"e","name":"Grep","input":{}},
		{"type":"tool_use","id":"q","name":"AskUserQuestion","input":{}},
		{"type":"tool_use","id":"unfinished","name":"Edit","input":{}}
	]}`)}); err != nil {
		t.Fatal(err)
	}
	if err := p.toolResults(json.RawMessage(`{"role":"user","content":[
		{"type":"tool_result","tool_use_id":"b","is_error":false,"content":"private-output"},
		{"type":"tool_result","tool_use_id":"a","is_error":true,"content":"private-error"},
		{"type":"tool_result","tool_use_id":"a","is_error":false},
		{"type":"tool_result","tool_use_id":"c","content":"success"},
		{"type":"tool_result","tool_use_id":"d","is_error":null},
		{"type":"tool_result","tool_use_id":"e","is_error":"private-status"},
		{"type":"tool_result","tool_use_id":"q","is_error":true,"content":"private-answer"},
		{"type":"tool_result","tool_use_id":"orphan","is_error":true}
	]}`)); err != nil {
		t.Fatal(err)
	}
	var statuses, proofs []string
	if len(events) != 13 || events[0].ToolCall == nil || events[1].ToolCall == nil || events[0].ToolCall == events[1].ToolCall ||
		events[7].ToolCall != events[1].ToolCall || events[8].ToolCall != events[0].ToolCall {
		t.Fatal("tool results were not bound to the corresponding tool_use")
	}
	for _, e := range events {
		if e.Type == "tool_end" {
			statuses = append(statuses, e.Tool+"/"+e.Text)
			if e.ToolEvidence != nil {
				proofs = append(proofs, e.ToolEvidence.Kind+"/"+e.ToolEvidence.State)
			}
		}
	}
	if !slices.Equal(statuses, []string{"Read/completed", "Bash/failed", "Write/", "Glob/", "Grep/", "AskUserQuestion/"}) ||
		!slices.Equal(proofs, []string{"read/completed", "shell/failed", "write/unknown", "search/unknown", "search/unknown"}) {
		t.Fatalf("public=%q private=%q", statuses, proofs)
	}
	raw, err := json.Marshal(events)
	if err != nil || strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "unknown") {
		t.Fatal("private tool details reached the public projection")
	}
}

func TestClaudeCancellationDoesNotCompletePendingTool(t *testing.T) {
	f := scriptedFixture(t, initPolicy(), toolUse("pending", "Bash", wireObject{"command": wireSentinel}), finishTurn("interrupted"))
	h := f.open(t)
	var stages []string
	_, err := runWithBridge(h, t.Context(), turnInput, driver.TurnOptions{Emit: func(e driver.Event) {
		if e.Tool != "" {
			stages = append(stages, e.Type+"/"+e.Tool+"/"+e.Text)
		}
	}})
	if !errors.Is(err, context.Canceled) || !slices.Equal(stages, []string{"tool_start/Bash/"}) {
		t.Fatalf("stages=%q err=%v", stages, err)
	}
	closeTree(t, h)
}
