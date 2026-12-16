package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestTextCompactPromptLanguage(t *testing.T) {
	const prior, focus = "Previous summary:\n原文", "Focus:\n保留 <&> 😀"
	head := []providerapi.Message{{Role: providerapi.RoleUser, Content: "继续 <&>"}, {Role: providerapi.RoleAssistant, Content: "原答"}}
	raw, _ := json.Marshal(head)
	for _, lang := range []promptlang.Language{"", promptlang.EN, promptlang.ZH} {
		compact := func(window contextpack.Budget) (providerapi.CompletionRequest, int, error) {
			return textCompactionRequest(lang, "keep/model-id", 2048, window, head, []int{1, 2}, prior, focus)
		}
		req, count, err := compact(contextpack.Budget{})
		if err != nil || count != 2 || req.Model != "keep/model-id" || req.MaxOutputTokens != 2048 ||
			!strings.HasPrefix(req.Messages[0].Content, lang.Text("请简要总结这段对话", summaryInstruction)) ||
			req.Messages[1].Content != lang.Text("此前的摘要：\n", "Previous summary:\n")+prior+lang.Text("\n对话：\n", "\nConversation:\n")+string(raw)+lang.Text("\n压缩重点：\n", "\nFocus:\n")+focus {
			t.Fatal(lang, req.Messages, err)
		}
		budget := contextpack.Budget{Known: true, Tokens: contextpack.EstimateMessages(req.Messages)}
		if _, n, err := compact(budget); n != 2 || err != nil {
			t.Fatal("exact fit", lang, n, err)
		}
		budget.Tokens--
		if smaller, n, err := compact(budget); n != 1 || err != nil || contextpack.EstimateMessages(smaller.Messages) > budget.Tokens {
			t.Fatal("escaped JSON exceeded budget", lang, n, err)
		}
	}
}

func TestNativeCompactPromptLanguage(t *testing.T) {
	const focus = " Keep 原文\nFocus: <&> "
	const encrypted = `[{"type":"compaction","encrypted_content":"Keep-密文","extra":1}]`
	b := httpTestBinding(t, providerconfig.ProtocolOpenAIResponses, func(w http.ResponseWriter, r *http.Request) {
		var wire struct {
			Input        json.RawMessage
			Instructions string
		}
		if r.URL.Path != "/v1/responses/compact" || json.NewDecoder(r.Body).Decode(&wire) != nil ||
			wire.Instructions != "请保留用户的任务和约束。压缩重点："+focus || !strings.Contains(string(wire.Input), "old-ciphertext") || !strings.Contains(string(wire.Input), "原答 reply") {
			t.Error(wire.Instructions, string(wire.Input))
		}
		_, _ = io.WriteString(w, `{"output":`+encrypted+`}`)
	})
	b.config.NativeCompaction = true
	e, s := newTestEngine(t, b)
	s = seedCompactionSummary(t, e, s, "Earlier summary 原文", oldCompactionReplay())
	appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, Content: "原答 reply"})
	current, token, records, release := lockCompactionHistory(t, e, s.ID)
	defer release()
	changed, err := e.compact(t.Context(), &current, token, records, focus, RunOptions{PromptLanguage: promptlang.ZH}, nil)
	if err != nil || !changed || current.SummaryReplay == nil || string(current.SummaryReplay.Data) != encrypted ||
		!strings.HasPrefix(current.Summary, s.Summary+"\n压缩重点：\n"+focus+"\n会话上下文摘要") ||
		!strings.Contains(current.Summary, "助手：原答 reply") {
		t.Fatal(current.Summary, current.SummaryReplay, err)
	}
	for _, room := range []int{1, 4, 10, 79, 80, 180} {
		prior := strings.Repeat("a", nativeSummaryBytes-room-1)
		got, err := nativeSummaryText(promptlang.ZH, prior, "", []providerapi.Message{{Role: providerapi.RoleUser, Content: strings.Repeat("😀界", 400)}})
		if err != nil || !strings.HasPrefix(got, prior) || len(got) > nativeSummaryBytes || !utf8.ValidString(got) || strings.Contains(got, "truncated") {
			t.Fatal(room, len(got), err)
		}
	}
}

func TestRunRecoversToolsInTurnLanguage(t *testing.T) {
	e, s := newTestEngine(t, testBinding(providerapi.CompletionResponse{Content: "done", FinishReason: "stop", Outcome: providerapi.CompletionComplete}))
	call := questionCall("missing")
	appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleUser, Content: "old input"})
	appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, ToolCalls: []providerapi.ToolCall{call}})
	for _, lang := range []promptlang.Language{promptlang.ZH, promptlang.EN} {
		if _, err := e.Run(t.Context(), s.ID, "continue", RunOptions{PromptLanguage: lang}); err != nil {
			t.Fatal(err)
		}
		got := sessionRecords(t, e, s.ID)[2].Message
		if got.ToolCallID != call.ID || got.Content != contextpack.UnknownToolResultFor(promptlang.ZH, call).Content {
			t.Fatal("wrong recovery language or rewritten history", got)
		}
	}
}
