package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/skillcatalog"
	"github.com/yyZe0122/starscode/v2/internal/version"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func systemMessages(lang promptlang.Language, s session.Session, catalog *skillcatalog.Catalog, skillBudget int64, rules *driver.RuleBundle, permission driver.Permission) []providerapi.Message {
	stable := lang.Text("你是 StarsCode ", "You are StarsCode ") + version.Version
	if !rules.HasProfile() {
		stable += lang.Text("，一个本地编程代理", ", a local coding agent")
	}
	stable += lang.Text("。请完成用户的任务。根据工具报错调整下一步操作。",
		". Complete the user's task. Treat tool errors as observations and correct your next step.")
	if rules.Text != "" {
		stable += "\n\n" + rules.Text
	}
	stable += skillPrompt(lang, catalog, skillBudget)

	dynamic := fmt.Sprintf(lang.Text("UTC 日期：%s\n工作区：%s\n模型：%s\n模式：%s。\n",
		"UTC date: %s\nWorkspace: %s\nModel: %s\nMode: %s.\n"), time.Now().UTC().Format("2006-01-02"), s.Workspace, s.Model, s.Mode)
	if s.Kind != "" {
		dynamic += fmt.Sprintf(lang.Text("职责：%s。\n", "Role: %s.\n"), s.Kind)
	}
	if s.Mode == session.Plan {
		dynamic += lang.Text("plan 模式只读。请检查并说明情况，禁止绕过工具限制。",
			"Plan mode is read-only. Inspect and explain; do not try to bypass unavailable tools.")
	} else if permission&driver.MutatingEffects != 0 {
		dynamic += lang.Text("agent 模式的工具会直接执行，无需审批。请仅在用户要求的范围内操作。",
			"Agent tools execute directly without approval prompts. Work within the user's request.")
	}
	return []providerapi.Message{
		{Role: providerapi.RoleSystem, Content: stable},
		{Role: providerapi.RoleSystem, Content: dynamic},
	}
}

func invocationPrompt(s session.Session, options RunOptions, permission driver.Permission, defs []providerapi.ToolDefinition) string {
	if options.Tasks.WorkflowStar || options.WorkflowPlanet {
		return ""
	}
	selected := driver.Selection{Driver: driver.NativeID, Model: s.Model, Mode: driver.Mode(s.Mode), Role: s.Kind, Permission: permission}
	if selected.Role == "" {
		selected.Role = driver.RoleGeneral
	}
	names := make([]string, len(defs))
	for i, def := range defs {
		names[i] = def.Name
	}
	return "\n" + driver.InvocationPromptFor(options.PromptLanguage, selected, s.ParentID != "", names, "", options.Tasks.Directory)
}

// replayRecords projects a fresh Store batch before both packing and compaction.
// A planet may replay only the input appended for this invocation, even if
// another attempt supplied the very same media reference.
func replayRecords(records []session.Record, skipHistoryMedia bool, inputID int64) []session.Record {
	out := records[:0]
	for _, r := range records {
		m := r.Message
		if m.Blocks != nil && (m.Role == providerapi.RoleAssistant || skipHistoryMedia && r.ID != inputID) {
			text := m.Text()
			if text == "" {
				continue
			}
			r.Message = providerapi.Message{Role: m.Role, Content: text}
		}
		out = append(out, r)
	}
	return out
}

// appendHistory returns the provider view and the index where stored records begin.
func appendHistory(dst []providerapi.Message, s session.Session, records []session.Record, model providerconfig.Resolved) ([]providerapi.Message, int) {
	return appendHistoryFor("", dst, s, records, model, nil)
}

func appendHistoryFor(lang promptlang.Language, dst []providerapi.Message, s session.Session, records []session.Record, model providerconfig.Resolved, view notebookView) ([]providerapi.Message, int) {
	out := dst
	replayProtocol := string(model.Protocol)
	switch model.Protocol {
	case providerconfig.ProtocolAnthropicMessages:
		replayProtocol = "anthropic"
	case providerconfig.ProtocolGeminiGenerate:
		replayProtocol = "gemini"
	}
	replayProvider := model.ProviderID + "/" + replayProtocol
	replay := s.SummaryReplay
	native := model.Protocol == providerconfig.ProtocolOpenAIResponses && replay != nil &&
		replay.Provider == replayProvider && replay.Model == model.ModelID && validResponsesSummaryReplay(replay)
	if native {
		out = append(out, providerapi.Message{Role: providerapi.RoleAssistant, Replay: replay})
	}
	if !native && s.Summary != "" {
		out = append(out, providerapi.Message{Role: providerapi.RoleSystem, Content: lang.Text("此前的对话摘要：\n", "Earlier conversation summary:\n") + s.Summary})
	}
	if !native && len(records) > 0 && records[0].Message.Role != providerapi.RoleUser {
		out = append(out, providerapi.Message{Role: providerapi.RoleUser, Content: lang.Text("请继续摘要中所述的当前任务，遵守用户提出的所有约束。",
			"Continue the current task described in the summary, observing all user constraints.")})
	}
	historyStart := len(out)
	for _, r := range records {
		msg := r.Message
		if original, ok := view[r.ID]; ok {
			msg = original
		}
		if msg.Replay != nil && !providerapi.HasReplayContent(msg.Replay) {
			msg.Replay = nil
		}
		if msg.Role == providerapi.RoleAssistant && msg.Content == "" && len(msg.ToolCalls) == 0 &&
			msg.ReplayFor(replayProvider, model.ModelID) == nil {
			continue
		}
		out = append(out, msg)
	}
	return out, historyStart
}

func validResponsesSummaryReplay(replay *providerapi.Replay) bool {
	var items []map[string]json.RawMessage
	if !utf8.Valid(replay.Data) || json.Unmarshal(replay.Data, &items) != nil || len(items) == 0 {
		return false
	}
	for _, fields := range items {
		var itemType string
		if json.Unmarshal(fields["type"], &itemType) != nil || strings.TrimSpace(itemType) == "" {
			return false
		}
	}
	return true
}
