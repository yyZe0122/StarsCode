package tui

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func toolsDraftWindow(t *testing.T, dir, ws string) *tuiSelectionWire {
	t.Helper()
	w := tuiOpenSelectionWire(t, CoreTarget{}, dir, true)
	w.cfg.Workspace = ws
	w.Init()
	return w
}

func toolsDraftFile(t *testing.T, dir string, want map[string]string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "tui-preferences.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file preferenceFile
	if err := json.Unmarshal(raw, &file); err != nil || file.SaveDrafts != (want != nil) || !maps.Equal(file.Drafts, want) {
		t.Fatalf("unexpected opt-in or draft scope: %s, err=%v", raw, err)
	}
	return raw
}

func TestWorkbenchToolsDraftOptInAndPrivacy(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	m := toolsDraftWindow(t, dir, ws).coreModel
	m.input.SetValue("only this text")
	toolsPalette(t, m, "明文草稿")
	tuiPress(m, tea.KeyEnter)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 || m.preferences.SaveDrafts {
		t.Fatal("persisted text before explicit consent")
	}
	m.selections[""] = coreTurnSelection{systemPrompt: new("hidden-prompt")}
	m.chatMedia.drafts = map[agentScope]*chatMediaDraft{m.agentScope(): {files: []*chatMediaFile{{path: "hidden-file.png"}}}}
	m.agentControl.drafts = map[agentScope]*agentGuide{m.agentScope(): {editor: coreAnswerEditor{text: "hidden-guide"}}}
	m.questionGroups[coreQuestionGroupKey{}] = &coreQuestionGroup{drafts: []coreAnswerDraft{{editor: coreAnswerEditor{text: "hidden-answer"}}}}
	tuiPress(m, tea.KeyRight)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeyEscape)
	want := map[string]string{draftFileKey(m.agentScope()): "only this text"}
	original := toolsDraftFile(t, dir, want)
	if bytes.Contains(original, []byte("hidden-")) {
		t.Fatal("non-chat fields leaked into the draft file")
	}
	ephemeral := openGraphWire(t, false, localipc.ModeEphemeral).m
	ephemeral.cfg.ConfigDir, ephemeral.cfg.Workspace = dir, ws
	ephemeral.Init()
	if ephemeral.input.Value() != "" || ephemeral.preferences.SaveDrafts {
		t.Fatal("ephemeral window loaded a saved draft")
	}
	ephemeral.input.SetValue("session only")
	toolsPreference(t, ephemeral, "界面语言", "ui")
	toolsPalette(t, ephemeral, "save drafts")
	if ephemeral.palette.panel.action != "" || ephemeral.preferences.SaveDrafts {
		t.Fatal("ephemeral window offered persistent drafts")
	}
	if err := ephemeral.close(); err != nil || !bytes.Equal(original, toolsDraftFile(t, dir, want)) {
		t.Fatalf("ephemeral window changed preferences: %v", err)
	}
	for _, text := range []string{"example\n{\"api_key\":\"hidden-key\"}", "密码：hidden-password", " /quit"} {
		m.input.SetValue(text)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m.Update(draftSaveMsg{at: m.preferences.lastEdit})
		if m.input.Value() != text || bytes.Contains(toolsDraftFile(t, dir, map[string]string{}), []byte("hidden-")) {
			t.Fatal("excluded content was saved or lost in memory")
		}
		if text != " /quit" && m.preferenceWarning() == "" {
			t.Fatal("no warning for sensitive text")
		}
	}
}

func TestWorkbenchToolsDraftConflict(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	first, second := toolsDraftWindow(t, dir, ws), toolsDraftWindow(t, dir, ws)
	first.input.SetValue("first writer")
	toolsPreference(t, first.coreModel, "save drafts", "drafts")
	second.input.SetValue("second writer")
	toolsPreference(t, second.coreModel, "save drafts", "drafts")
	if !second.preferences.failed || second.preferenceWarning() == "" || second.input.Value() != "second writer" {
		t.Fatal("stale writer did not fall back to memory with a warning")
	}
	toolsDraftFile(t, dir, map[string]string{draftFileKey(first.agentScope()): "first writer"})
}

func TestWorkbenchToolsDraftProjectsAndBlankPages(t *testing.T) {
	dir, a, b := t.TempDir(), t.TempDir(), t.TempDir()
	w := toolsDraftWindow(t, dir, a)
	m := w.coreModel
	m.input.SetValue("blank A")
	toolsPreference(t, m, "save drafts", "drafts")
	root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 3)
	openTree := func(w *tuiSelectionWire) {
		tuiReplyRoot(t, w.coreModel, w.peer, w.enterView(CoreTarget{TreeID: tuiTreeA}), root)
		tuiSubscribe(t, w.peer, tuiTreeA, 3, 3)
	}
	openTree(w)
	if m.input.Value() != "" {
		t.Fatal("blank draft followed the tree")
	}
	m.Update(tea.PasteMsg{Content: "tree A"})
	m.switchWorkspace(b, CoreTarget{})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if m.cfg.Workspace != b || m.input.Value() != "" {
		t.Fatal("blank page inherited another project's draft")
	}
	m.Update(tea.PasteMsg{Content: "blank B"})
	m.Update(draftSaveMsg{at: m.preferences.lastEdit})
	toolsDraftFile(t, dir, map[string]string{
		draftFileKey(agentScope{a, ""}):       "blank A",
		draftFileKey(agentScope{a, tuiTreeA}): "tree A",
		draftFileKey(agentScope{b, ""}):       "blank B",
	})
	next := toolsDraftWindow(t, dir, a)
	if next.input.Value() != "blank A" {
		t.Fatal("failed to restore the original blank page")
	}
	openTree(next)
	other := toolsDraftWindow(t, dir, b)
	if next.input.Value() != "tree A" || other.input.Value() != "blank B" || next.starts.Load()+other.starts.Load() != 0 {
		t.Fatal("restored the wrong draft or sent without confirmation")
	}
	toolsPreference(t, other.coreModel, "save drafts", "drafts")
	toolsDraftFile(t, dir, nil)
	if other.input.Value() != "blank B" {
		t.Fatal("turning off persistence cleared the editor")
	}
}

func TestWorkbenchToolsDraftStartAndExit(t *testing.T) {
	for _, code := range []string{"run_busy", "run_unresolved"} {
		t.Run(code, func(t *testing.T) {
			dir, ws := t.TempDir(), t.TempDir()
			w := toolsDraftWindow(t, dir, ws)
			m := w.coreModel
			m.input.SetValue("submitted once")
			toolsPreference(t, m, "save drafts", "drafts")
			key := draftFileKey(m.agentScope())
			toolsDraftFile(t, dir, map[string]string{key: "submitted once"})
			cmd := tuiPress(m, tea.KeyEnter)
			toolsDraftFile(t, dir, map[string]string{})
			req := w.startRequest(t, localipc.StartTurnParams{Input: "submitted once"})
			tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: code})
			// Bubble Tea exits after the worker finishes but before Update.
			if cmd() != m.work {
				t.Fatal("missing undispatched start receipt")
			}
			if err := m.close(); err != nil {
				t.Fatal(err)
			}
			want := ""
			if code == "run_busy" {
				want = "submitted once"
			}
			if reopened := toolsDraftWindow(t, dir, ws); reopened.input.Value() != want || w.starts.Load() != 1 || reopened.starts.Load() != 0 {
				t.Fatalf("restored %q after %s, want %q and no resend", reopened.input.Value(), code, want)
			}
		})
	}
}

func TestWorkbenchToolsDraftStarAsyncSuccess(t *testing.T) {
	dir, ws := t.TempDir(), t.TempDir()
	w := tuiOpenSelectionWire(t, CoreTarget{}, dir, true, localipc.GroupProfiles)
	m := w.coreModel
	m.cfg.Workspace = ws
	detail, check := starChoose(t, w)
	toolsPreference(t, m, "save drafts", "drafts")
	key := draftFileKey(m.agentScope())
	toolsDraftFile(t, dir, map[string]string{key: "ordinary draft"})
	cmd := starInspect(t, w, tuiPress(m, tea.KeyEnter), detail, check)
	toolsDraftFile(t, dir, map[string]string{})
	done := runConnectCmd(t, cmd)
	req := w.startRequest(t, localipc.StartTurnParams{Input: "ordinary draft", ProfileRef: &check.Ref})
	tuiPress(m, tea.KeyEscape)
	m.input.Reset()
	m.Update(tea.PasteMsg{Content: "newer draft"})
	reply := localipc.Result{RequestID: req.RequestID, Value: localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiRun1}}
	tuiSend(t, w.peer, reply)
	m.Update(<-done)
	if !m.starStartPending() || m.input.Value() != "newer draft" {
		t.Fatal("late success consumed the new draft or unlocked the closed review")
	}
	tuiPress(m, tea.KeyEnter)
	done = runConnectCmd(t, tuiPress(m, 'r'))
	raw, err := localipc.EncodeFrame(reply)
	if err != nil {
		t.Fatal(err)
	}
	query := connectReply(t, w, localipc.GetCommandReceipt, localipc.GetCommandReceiptResult{
		CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])},
	})
	if query.Params != (localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, Method: "start_turn", RequestID: req.RequestID}) {
		t.Fatal("did not verify the original launch")
	}
	m.Update(<-done)
	if m.starStartPending() || m.selections[""].profile != nil || !m.blankStarDraft() || m.input.Value() != "newer draft" || w.starts.Load() != 1 {
		t.Fatal("verified launch failed to retire only the original selection")
	}
	m.Update(draftSaveMsg{at: m.preferences.lastEdit})
	toolsDraftFile(t, dir, map[string]string{key: "newer draft"})
}
