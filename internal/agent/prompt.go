package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/skillcatalog"
	"github.com/yyZe0122/starscode/v2/internal/version"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func systemMessages(s session.Session, catalog *skillcatalog.Catalog, skillBudget int64, rules *driver.RuleBundle, permission driver.Permission) []providerapi.Message {
	stable := "You are StarsCode " + version.Version
	if !rules.HasProfile() {
		stable += ", a local coding agent"
	}
	stable += ". Complete the user's task. Treat tool errors as observations and correct your next step."
	if rules.Text != "" {
		stable += "\n\n" + rules.Text
	}
	stable += skillPrompt(catalog, skillBudget)

	dynamic := fmt.Sprintf("UTC date: %s\nWorkspace: %s\nModel: %s\nMode: %s.\n", time.Now().UTC().Format("2006-01-02"), s.Workspace, s.Model, s.Mode)
	if s.Kind != "" {
		dynamic += "Role: " + s.Kind + ".\n"
	}
	if s.Mode == session.Plan {
		dynamic += "Plan mode is read-only. Inspect and explain; do not try to bypass unavailable tools."
	} else if permission&driver.MutatingEffects != 0 {
		dynamic += "Agent tools execute directly without approval prompts. Work within the user's request."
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
	return "\n" + driver.InvocationPrompt(selected, s.ParentID != "", names, "", options.Tasks.Directory)
}

// replayRecords projects a fresh Store batch before both packing and compaction.
// A planet may replay only the input appended for this invocation, even if
// another attempt supplied the very same media reference.
func replayRecords(records []session.Record, planet bool, inputID int64) []session.Record {
	out := records[:0]
	for _, r := range records {
		m := r.Message
		if m.Blocks != nil && (m.Role == providerapi.RoleAssistant || planet && r.ID != inputID) {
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
		out = append(out, providerapi.Message{Role: providerapi.RoleSystem, Content: "Earlier conversation summary:\n" + s.Summary})
	}
	if !native && len(records) > 0 && records[0].Message.Role != providerapi.RoleUser {
		out = append(out, providerapi.Message{Role: providerapi.RoleUser, Content: "Continue the current task described in the summary, observing all user constraints."})
	}
	historyStart := len(out)
	for _, r := range records {
		msg := r.Message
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
