package core

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

func TestToolIssuesNativeTaskResult(t *testing.T) {
	for _, lang := range []promptlang.Language{promptlang.EN, promptlang.ZH} {
		body := tools.BoundTextFor(lang, strings.Repeat("a", 10001), 10000)
		raw, err := json.Marshal(map[string]string{"result": body, "task_id": "child"})
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{body, "\t " + string(raw) + "\n"} {
			if got := toolIssues(text, true); !slices.Equal(got, []string{"truncated"}) {
				t.Fatalf("%s task truncation = %v", lang, got)
			}
		}
	}
}

func TestToolIssuesDisplayText(t *testing.T) {
	for _, tc := range []struct {
		text   string
		result bool
		want   []string
	}{
		{"  error: failed \n", true, []string{"failed"}},
		{"\ufeff\t error: warning ", false, []string{"error"}},
		{"  结果未知：等待  ", true, []string{"unknown"}},
		{"output [truncated]\t", true, []string{"truncated"}},
		{"a\n...[middle output omitted]...\nb", false, []string{"truncated"}},
		{`{"error":"failed","result":"a\n... 输出已截断 ...\nb"}`, true, []string{"failed", "truncated"}},
		{`{"result":{"nested":"a\n... output truncated ...\nb"}}`, true, nil},
		{`{"arguments":"a\n... output truncated ...\nb","result":"error: child text"}`, true, nil},
		{`{"result":"quoted ... output truncated ... inline"}`, true, nil},
	} {
		if got := toolIssues(tc.text, tc.result); !slices.Equal(got, tc.want) {
			t.Errorf("toolIssues(%q, %t) = %v, want %v", tc.text, tc.result, got, tc.want)
		}
	}
}

func TestConversationProjectionToolIssuesIgnorePrivateFields(t *testing.T) {
	var projection ConversationProjection
	projection.apply("tree", 1, "", startRecord{RunID: "run"}, nil)
	const hidden = `{"error":"secret","result":"a\n... output truncated ...\nb"}`
	for i, event := range []driver.Event{
		{Type: "tool_start", Tool: "task", Text: hidden},
		{Type: "tool_end", Tool: "ask_user", Text: hidden},
		{Type: "tool_end", Tool: "shell", Text: "ok", ToolEvidence: &driver.ToolEvidence{State: "failed", ExitCode: new(1)}},
	} {
		projection.apply("tree", int64(i+2), "", outputRecord{Event: event}, nil)
	}
	turn := projection.turns[0]
	if len(turn.meta.Process.Issues) != 0 || len(turn.process) != 3 ||
		turn.process[0].Text != "" || turn.process[1].Text != "" || turn.process[2].Text != "ok" {
		t.Fatalf("private fields affected the projection: %+v", turn)
	}
}
