package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func toolsPalette(t *testing.T, m *coreModel, query string) tea.Cmd {
	t.Helper()
	tuiPress(m, tea.KeyF1)
	if m.palette.panel == nil {
		t.Fatal("F1 did not open the command palette")
	}
	m.Update(tea.PasteMsg{Content: query})
	if rows := m.palette.panel.matches(); len(rows) != 1 {
		t.Fatalf("search %q matched %v", query, rows)
	}
	return tuiPress(m, tea.KeyEnter)
}

func toolsPreference(t *testing.T, m *coreModel, query, action string) {
	t.Helper()
	toolsPalette(t, m, query)
	if p := m.palette.panel; p == nil || p.action != action || p.armed {
		t.Fatalf("missing review for %s", action)
	}
	tuiPress(m, tea.KeyRight)
	tuiPress(m, tea.KeyEnter)
	if m.palette.panel.action != "" {
		t.Fatalf("could not confirm %s", action)
	}
	tuiPress(m, tea.KeyEscape)
}

func toolsPlainView(t *testing.T, m *coreModel) {
	t.Helper()
	view := m.View().Content
	if strings.ContainsRune(view, '\x1b') || strings.Count(view, "\n") >= m.height {
		t.Fatalf("expected plain view within %d rows:\n%s", m.height, view)
	}
	for line := range strings.SplitSeq(view, "\n") {
		if ansi.StringWidth(line) > m.width {
			t.Fatalf("line exceeds %d columns: %q", m.width, line)
		}
	}
}

func TestWorkbenchToolsPaletteSearchAndEscape(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	w := tuiOpenSelectionWire(t, CoreTarget{}, t.TempDir(), true)
	m := w.coreModel
	m.cfg.Workspace = t.TempDir()
	m.configureTerminal()
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 22, Height: 7})
	m.input.SetValue("keep this draft")
	tuiPress(m, tea.KeyF1)
	for _, query := range []string{"/new\n/quit", "api_key=example", strings.Repeat("x", 513)} {
		m.Update(tea.PasteMsg{Content: query})
		if tuiPress(m, tea.KeyEnter) != nil || m.palette.panel == nil || !m.palette.panel.invalid ||
			strings.Contains(m.View().Content, "api_key") {
			t.Fatal("unsafe search escaped or executed a command")
		}
		tuiSelectionCtrl(m, 'u')
	}
	m.Update(tea.PasteMsg{Content: "复制 draft"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true})
	if m.palette.panel.action != "" {
		t.Fatal("repeated Enter selected a result")
	}
	tuiPress(m, tea.KeyEnter)
	toolsPlainView(t, m)
	tuiPress(m, tea.KeyEscape)
	if m.palette.panel == nil || m.palette.panel.action != "" {
		t.Fatal("Esc did not return to search")
	}
	toolsPlainView(t, m)
	tuiPress(m, tea.KeyEscape)
	if m.hasPanel() || w.starts.Load() != 0 || m.input.Value() != "keep this draft" {
		t.Fatal("search changed the chat")
	}
	tuiPress(m, tea.KeyHome)
	tuiSelectionCtrl(m, 'k')
	if m.input.Value() != "" {
		t.Fatal("Ctrl+K no longer edits the composer")
	}
}

func TestWorkbenchToolsCopyFailure(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, t.TempDir(), true)
	m := w.coreModel
	m.cfg.Workspace = t.TempDir()
	m.Init()
	m.input.SetValue("local text")
	toolsPalette(t, m, "Copy chat draft")
	p := m.palette.panel
	if tuiPress(m, tea.KeyEnter) != nil || m.palette.copying != nil {
		t.Fatal("copy bypassed confirmation")
	}
	tuiPress(m, tea.KeyRight)
	m.input.SetValue("changed after review")
	if tuiPress(m, tea.KeyEnter) != nil || m.palette.copying != nil {
		t.Fatal("copy accepted a changed source")
	}
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyRight)
	// Do not run the command that would touch the system clipboard.
	if tuiPress(m, tea.KeyEnter) == nil || m.palette.copying != p {
		t.Fatal("expected a pending clipboard operation")
	}
	m.Update(paletteCopyMsg{panel: p, ok: false})
	tuiViewContains(t, m, "复制失败")
	if m.palette.copying != nil || strings.Contains(m.View().Content, "已复制") {
		t.Fatal("failed copy remained pending or reported success")
	}
}

func TestWorkbenchToolsLanguagePreferences(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	w := toolsDraftWindow(t, dir, ws)
	m := w.coreModel
	m.input.SetValue("保留 original text")
	toolsPreference(t, m, "interface language", "ui")
	if !m.englishUI() || m.modelTurnParams("text", coreTurnSelection{}).PromptLanguage != "" {
		t.Fatal("display language changed the default wire value")
	}
	toolsPreference(t, m, "内置提示词语言", "prompts")
	if !m.englishUI() || m.promptLanguage() != promptlang.ZH || m.input.Value() != "保留 original text" {
		t.Fatal("prompt language changed the display or draft")
	}
	next := toolsDraftWindow(t, dir, ws)
	if !next.englishUI() || next.input.Value() != "" {
		t.Fatal("language preference failed to persist or enabled drafts")
	}
	next.input.SetValue("new turn")
	write := tuiPress(next.coreModel, tea.KeyEnter)
	req := next.startRequest(t, localipc.StartTurnParams{Input: "new turn", PromptLanguage: promptlang.ZH})
	tuiSend(t, next.peer, localipc.Error{RequestID: req.RequestID, Code: "run_busy"})
	tuiStep(t, next.coreModel, write)
}
