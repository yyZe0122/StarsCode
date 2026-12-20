package codex

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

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
	project("item/completed", "two", "completed", new(0))
	project("item/completed", "one", "completed", new(1))
	project("item/completed", "one", "completed", new(0))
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
