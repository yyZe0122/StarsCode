package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestCoreTUIModelFilterOwnsKeysAndPreservesReadingPosition(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, tuiPickerConfig(t), true)
	m := w.coreModel
	m.Init()
	m.replaceRoot(tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 1))
	m.switchDraft(tuiTreeA)
	m.binding = coreRootBinding{runID: tuiRun1, selection: m.root.Selection, running: true}
	m.saveSelection(tuiTreeA, coreTurnSelection{mode: new(driver.Plan), role: new("general")})
	m.input.SetValue("保留这份草稿\nsecond line")
	m.input.CursorUp()
	m.input.SetCursorColumn(2)
	input, cursor := m.input.Value(), *m.input.Cursor()
	for i := range 50 {
		m.addOutput(int64(i+2), "tool_start", "read", "", true)
	}
	m.refresh(true)
	tuiPress(m, tea.KeyPgUp)
	anchor, binding := m.outputAnchor(), m.binding
	if m.atOutputBottom() || anchor.id.seq == 0 {
		t.Fatal("fixture did not enter scrollback")
	}
	tuiSelectionCtrl(m, 'l')
	p := m.modelPicker
	m.Update(tea.KeyPressMsg{Code: 'l', Mod: tea.ModCtrl, IsRepeat: true})
	if m.modelPicker != p {
		t.Fatal("holding Ctrl+L immediately dismissed the picker")
	}
	tuiPress(m, tea.KeyPgDown)
	if p.focus == 0 {
		t.Fatal("PgDn did not advance within the picker")
	}
	tuiPress(m, tea.KeyPgUp)
	if p.focus != 0 {
		t.Fatal("PgUp did not return to the first candidate")
	}
	m.Update(tea.PasteMsg{Content: "不存在的 MODEL"})
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyTab)
	tuiPress(m, tea.KeyEnter)
	if len(p.rows) != 0 || m.modelPicker != p || p.editor != nil || m.selections[tuiTreeA].model != nil {
		t.Fatal("an empty search staged a hidden row")
	}
	tuiViewContains(t, m, "无匹配")
	tuiPress(m, tea.KeyEscape)
	if m.modelPicker != p || len(p.rows) != len(p.all) || p.search.text != "" || m.confirm.gen != 0 {
		t.Fatal("first Esc did not clear only the search")
	}
	m.Update(tea.KeyPressMsg{Code: 'K', Text: "K"})
	m.Update(tea.PasteMsg{Content: "iMi BRIDGE"})
	tuiViewContains(t, m, "Kimi Code", "实例 bridge · acp")
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "vendor/a+b"})
	tuiPress(m, tea.KeyEnter)
	next := m.selections[tuiTreeA]
	if m.hasPanel() || next.model == nil || next.model.ref != "bridge/vendor/a+b" || next.model.driverID != "acp" ||
		*next.mode != driver.Plan || *next.role != "general" || m.binding != binding {
		t.Fatalf("unexpected model/role/mode or binding after manual entry: %+v", next)
	}
	tuiSelectionCtrl(m, 'l')
	m.Update(tea.PasteMsg{Content: "router vendor/MODEL"})
	tuiPress(m, tea.KeyEnter)
	if m.hasPanel() || m.selections[tuiTreeA].model.ref != "router/vendor/model" {
		t.Fatal("Enter did not stage the visible filtered model")
	}
	if m.input.Value() != input || *m.input.Cursor() != cursor || m.outputAnchor() != anchor ||
		m.confirm.gen != 0 || w.starts.Load() != 0 || m.work != nil {
		t.Fatal("picker changed the draft, cursor, reading position or running turn")
	}
}

func TestCoreTUIModelLayoutAndAliases(t *testing.T) {
	m := tuiOpenSelectionWire(t, CoreTarget{}, tuiPickerConfig(t), true).coreModel
	m.cfg.Workspace = "中文项目"
	m.Init()
	m.binding.selection = tuiBoundRoot(tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 3), "native", "router/vendor/model").Selection
	tuiSelectionSlash(m, "/model codex build-room/shared")
	tuiSelectionCtrl(m, 'l')
	tuiViewContains(t, m, "中文项目", "›", "[当前]", "[下轮]", "+ 添加", "F2 管理")
	for _, size := range []tea.WindowSizeMsg{{Width: 42, Height: 18}, {Width: 80, Height: 24}, {Width: 120, Height: 30}} {
		m.Update(size)
		text := ansi.Strip(m.View().Content)
		if strings.Contains(text, " │ ") != (size.Width >= corePickerColumns) {
			t.Fatalf("wrong picker layout at width %d:\n%s", size.Width, text)
		}
		if n := strings.Count(text, "\n") + 1; n != size.Height {
			t.Fatalf("view has %d rows, want %d:\n%s", n, size.Height, text)
		}
		for _, line := range strings.Split(text, "\n") {
			if ansi.StringWidth(line) > size.Width {
				t.Fatalf("row exceeds %d cells: %q", size.Width, line)
			}
		}
	}
	long := strings.Repeat("中文模型", 25)
	for _, width := range []int{20, 39, 80} {
		text := coreAbbreviate("router/"+long+"/alpha", width)
		if !strings.HasPrefix(text, "router/") || !strings.HasSuffix(text, "/alpha") || !strings.Contains(text, "…") || ansi.StringWidth(text) > width {
			t.Fatalf("lost identity of truncated model: %q", text)
		}
	}
}

func TestCoreTUIModelConnectionRoutesAndIsolation(t *testing.T) {
	// No profiles grant. Opening an entry point cannot write a config or
	// launch a client, but still owns input until it is dismissed.
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true)
	m := w.coreModel
	m.Init()
	m.input.SetValue("normal draft")
	for _, key := range []tea.KeyPressMsg{{Code: '+', Text: "+"}, {Code: tea.KeyF2}} {
		tuiSelectionCtrl(m, 'l')
		m.Update(key)
		m.Update(tea.PasteMsg{Content: "never chat"})
		if !m.connectActive() || m.modelPicker != nil || m.input.Value() != "normal draft" || m.View().Cursor != nil {
			t.Fatal("connection shortcut failed to take exclusive focus")
		}
		tuiPress(m, tea.KeyEscape)
		if m.hasPanel() || m.confirm.gen != 0 {
			t.Fatal("Esc fell through to chat cancellation")
		}
	}
	for _, arg := range []string{"add", "manage", "add codex", "add claude", "add kimi", "add antigravity", "add openai", "add anthropic", "add gemini", "add deepseek", "add custom"} {
		tuiSelectionSlash(m, "/model "+arg)
		if !m.connectActive() || m.input.Value() != "" {
			t.Fatalf("did not open /model %s", arg)
		}
		tuiSelectionCtrl(m, 'l')
		if m.connectActive() || m.modelPicker == nil {
			t.Fatal("Ctrl+L did not release the connection panel")
		}
		tuiPress(m, tea.KeyEscape)
	}
	for _, arg := range []string{"add unknown", "add codex extra", "manage extra"} {
		tuiSelectionSlash(m, "/model "+arg)
		if m.hasPanel() || m.input.Value() != "/model "+arg || m.selections[""].model != nil || w.starts.Load() != 0 {
			t.Fatalf("invalid subcommand was accepted: %s", arg)
		}
	}
	for _, ref := range []string{"add/vendor/model", "add team/vendor/chat", "manage  部门/vendor/中文 模型"} {
		tuiSelectionSlash(m, "/model "+ref)
		if next := m.selections[""].model; next == nil || next.ref != ref || m.hasPanel() || m.input.Value() != "" || w.starts.Load() != 0 {
			t.Fatalf("model reference %q was changed or parsed as a subcommand", ref)
		}
	}
}

func TestCoreTUIFirstSetupRequiresPersistentCore(t *testing.T) {
	for _, persistent := range []bool{true, false} {
		w := tuiOpenSelectionWire(t, CoreTarget{}, "", persistent)
		w.cfg.FirstSetup = true
		w.Init()
		if w.connectActive() != persistent || w.starts.Load() != 0 {
			t.Fatalf("wrong first setup state for persistent=%t", persistent)
		}
	}
}
