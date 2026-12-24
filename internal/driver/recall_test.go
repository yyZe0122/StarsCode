package driver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRecallArgs(t *testing.T) {
	run := strings.Repeat("1a", 16)
	keyword := strings.Repeat("文", 85) + "!"
	for raw, want := range map[string]RecallArgs{
		`{"ref":"2:3:1"}`: {Ref: "2:3:1"},
		`{"run_id":"` + run + `","path":"目录/a b.go","keyword":"` + keyword + `","offset":1}`: {RunID: run, Path: "目录/a b.go", Keyword: keyword, Offset: 1},
		`{"keyword":"\\ud800","offset":0}`: {Keyword: `\ud800`},
		`{"keyword":"\ud83d\ude80"}`:       {Keyword: "🚀"},
	} {
		if got, err := ParseRecallArgs([]byte(raw)); err != nil || got != want {
			t.Fatalf("valid query rejected %q: %+v %v", raw, got, err)
		}
	}
	for _, raw := range []string{
		`{}`, `null`, `{"offset":0}`, `{"keyword":" "}`, `{"keyword":null}`, `{"keyword":"x","keyword":"y"}`,
		`{"keyword":"\ud800"}`, `{"keyword":"` + string([]byte{0xff}) + `"}`, `{"keyword":"` + keyword + `x"}`,
		`{"ref":"1:1:1","offset":0}`, `{"ref":"1:1:1","keyword":"x"}`, `{"ref":"1:01:1"}`, `{"ref":"3:1:1"}`,
		`{"ref":"1:1:0"}`, `{"ref":"1:1:1:1"}`, `{"ref":"1::3"}`, `{"ref":"1:1:9223372036854775808"}`,
		`{"run_id":"` + strings.ToUpper(run) + `"}`, `{"run_id":"1"}`, `{"keyword":"x","run_id":""}`,
		`{"keyword":"x","offset":-1}`, `{"keyword":"x","offset":1.0}`, `{"keyword":"x","offset":null}`,
		`{"keyword":"x","tree_id":"x"}`, `{"keyword":"x","op":"restore"}`, `{"keyword":"x","target":{}}`,
		`{"keyword":"x","permission":0}`, `{"keyword":"x","path":""}`, `{"path":"../file"}`, `{"path":".git/config"}`,
		`{"path":"a//b"}`, `{"path":"a:b"}`, `{"path":"a\\b"}`, `{"path":"a\tb"}`, `{"path":"/a"}`,
	} {
		if got, err := ParseRecallArgs([]byte(raw)); err != InvalidSelection || got != (RecallArgs{}) {
			t.Errorf("invalid query accepted: %q", raw)
		}
	}
}

func TestRecallRegistration(t *testing.T) {
	tools := HostTools{RecallRegistered: true}
	raw, _ := json.Marshal(tools)
	var decoded HostTools
	if json.Unmarshal(raw, &decoded) != nil || decoded != tools || !tools.Allows("recall_context") || tools.Allows("task") {
		t.Fatal("invalid independent registration", string(raw))
	}
	for _, invalid := range []string{`{"task":false,"list_models":true,"recall_context":true}`, `{"task":false,"list_models":false,"recall_context":null}`, `{"task":false,"list_models":false,"recall_context":true,"recall_context":true}`} {
		if json.Unmarshal([]byte(invalid), &decoded) == nil {
			t.Fatal("accepted invalid registration", invalid)
		}
	}
	legacy := HostTools{TaskRegistered: true, ListModelsRegistered: true}
	if raw, _ := json.Marshal(legacy); string(raw) != `{"task":true,"list_models":true}` {
		t.Fatal(string(raw))
	}
	opts := TurnOptions{RecallContext: func(context.Context, RecallArgs) (RecallResult, error) { return RecallResult{}, nil }}
	if !tools.Ready(opts) || tools.Ready(TurnOptions{}) || (HostTools{}).Ready(opts) {
		t.Fatal("registration and hook drift")
	}
	spec := TurnSpec{HostTools: tools}
	caps := Capabilities{Effects: AllEffects, ContextRecall: true, CanBeChild: true, HostTasks: true, Workflow: WorkflowScoped}
	if spec.CheckHostTools(caps) != nil || !strings.Contains(spec.InvocationPrompt("mcp__starscode__"), "mcp__starscode__recall_context") || !strings.Contains(spec.InvocationPrompt(""), "cannot delegate") {
		t.Fatal("invalid recall-only prompt")
	}
	for _, spec := range []TurnSpec{{HostTools: tools, Child: true}, {HostTools: tools, Child: true, WorkflowPlanet: true}, {HostTools: tools, WorkflowStar: true, Selection: Selection{Permission: Task}}, {HostTools: legacy, Selection: Selection{Driver: NativeID, Permission: Task}}} {
		if spec.CheckHostTools(caps) != PermissionUnsupported {
			t.Error("invalid registration", spec)
		}
	}
}

func TestRecallReceiptRequiresFullWrittenReply(t *testing.T) {
	const page = `{"items":[{"excerpt":"private"}]}`
	for _, mode := range []string{"match", "expired", "cancelled", "write error", "wrong echo", "commit error"} {
		ctx, cancel := context.WithCancel(t.Context())
		deadline := time.Now().Add(time.Minute)
		if mode == "expired" {
			deadline = time.Now().Add(-time.Minute)
		}
		if mode == "cancelled" {
			cancel()
		}
		var received int
		p := RecallResult{JSON: page, Received: func() error {
			received++
			if mode == "commit error" {
				return errors.New("private")
			}
			return nil
		}}
		echo := page
		if mode == "wrong echo" {
			echo += " "
		}
		err := p.Receipt(ctx, deadline, func() error {
			if mode == "write error" {
				return errors.New("write failed")
			}
			return nil
		})(echo)
		cancel()
		if (received == 1) != (mode == "match" || mode == "commit error") || (err != nil) != (mode == "write error" || mode == "commit error") || err != nil && strings.Contains(err.Error(), "private") {
			t.Fatal(mode, received, err)
		}
	}
}
