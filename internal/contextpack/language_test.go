package contextpack

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestPackPromptLanguage(t *testing.T) {
	big := strings.Repeat("😀原文", 500)
	history := []providerapi.Message{
		{Role: providerapi.RoleUser, Content: "original"},
		{Role: providerapi.RoleAssistant, ToolCalls: []providerapi.ToolCall{{ID: "old", Name: "third_party"}}},
		{Role: providerapi.RoleTool, ToolCallID: "old", Content: big},
		{Role: providerapi.RoleAssistant, ToolCalls: []providerapi.ToolCall{{ID: "new", Name: "third_party"}}},
	}
	for _, lang := range []promptlang.Language{"", promptlang.EN, promptlang.ZH} {
		view := Pack(history, PackOptions{PromptLanguage: lang, MaxToolResultRunes: 256})
		if view.TrimmedBodies != 1 || utf8.RuneCountInString(view.Messages[2].Content) > 256 ||
			!strings.Contains(view.Messages[2].Content, lang.Text("已省略", "trimmed")) ||
			!strings.Contains(view.Messages[4].Content, lang.Text("重试前请核实", "Verify actual state")) ||
			!strings.Contains(view.Messages[4].Content, "third_party") {
			t.Fatal(view.Messages)
		}
		view = Pack(history, PackOptions{PromptLanguage: lang, Budget: Budget{Known: true, Tokens: 250}, ToolProtectTokens: 1, ToolReclaimMin: 1})
		if view.ClearedTools != 1 || !strings.Contains(view.Messages[2].Content, lang.Text("已清除工具结果", "cleared tool result")) ||
			!strings.Contains(view.Messages[2].Content, "id=old") || view.EstimateTokens != EstimateMessages(view.Messages) || history[2].Content != big {
			t.Fatal(view)
		}
		if got := ImportSummaryFor(lang, nil, 128); got != lang.Text("[无共享资料。]", "[No shared context.]") {
			t.Fatal(got)
		}
		if got := ExtractiveSummary(lang, history[:2], 256); !strings.Contains(got, lang.Text("用户：original", "user: original")) ||
			!strings.Contains(got, lang.Text("工具：third_party", "tools=third_party")) {
			t.Fatal(got)
		}
	}
}
