package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestWorkbenchConfigModelRules(t *testing.T) {
	for _, scope := range []driver.Scope{driver.GlobalScope, driver.ProjectScope} {
		t.Run(string(scope), func(t *testing.T) {
			w := configWire(t)
			m := w.coreModel
			wire := tuiFeatureWire{t: t, m: m, peer: w.peer}
			m.input.SetValue("unsent message")
			m.openModelOptions()
			o := m.modelPicker.options
			o.focused = modelRef(configModel("team/one"))
			target := localipc.ModelRuleTarget{Model: o.focused.Model, Workspace: m.cfg.Workspace, Scope: scope}
			rule := localipc.ModelRuleView{Scope: scope, Model: target.Model, Driver: o.focused.Driver, Text: "old", Mapped: true, Revision: strings.Repeat("a", 64)}
			wire.turnRead(m.openModelRule(scope), localipc.ModelRuleGet, target)(localipc.ModelRuleGetResult{Rule: rule})
			if o.editor == nil || o.editor.text != rule.Text {
				t.Fatal("wrong rule layer loaded", o.note)
			}
			const edited = "only for this model"
			tuiSelectionCtrl(m, 'u')
			m.Update(tea.PasteMsg{Content: edited})
			preview := func(digit string) localipc.ModelRuleSaveParams {
				t.Helper()
				draft := localipc.ModelRuleDraft{Target: target, ExpectedRevision: rule.Revision, Text: edited}
				summary := localipc.ModelRuleSummary{Role: driver.RoleGeneral, ExpectedRevision: rule.Revision, PreviewRevision: strings.Repeat(digit, 64),
					SHA256: strings.Repeat("f", 64), Bytes: len(edited), Truncated: true,
					Sources:   []driver.RuleSource{{Level: driver.GlobalModelRules, File: "global.md"}, {Level: driver.ProjectModelRules, File: "project.md"}},
					Overrides: []driver.RuleOverride{{Name: "format", From: driver.GlobalModelRules, To: driver.ProjectModelRules}}}
				if next := wire.turnRead(tuiPress(m, tea.KeyEnter), localipc.ModelRulePreview, draft)(localipc.ModelRulePreviewResult{Preview: summary}); next != nil || m.connect.pending != nil {
					t.Fatal("preview triggered a write")
				}
				review := strings.Join(o.review, "\n")
				for _, s := range []string{target.Model, target.Workspace, "global.md", "project.md", "format", "截断", rule.Revision, summary.PreviewRevision} {
					if !strings.Contains(review, s) {
						t.Fatalf("missing %q in rule review: %s", s, review)
					}
				}
				return localipc.ModelRuleSaveParams{Draft: draft, PreviewRevision: summary.PreviewRevision}
			}
			preview("b")
			tuiPress(m, tea.KeyEscape)
			if o.editor == nil || o.editor.text != edited || o.review != nil || m.connect.pending != nil {
				t.Fatal("escaping preview lost the draft or saved it")
			}
			params := preview("c")
			save := func(code string) localipc.Request {
				t.Helper()
				cmd := workbenchConfirm(t, m)
				if m.connect.pending == nil || tuiPress(m, tea.KeyEnter) != nil {
					t.Fatal("save did not lock before dispatch")
				}
				done := runConnectCmd(t, cmd)
				req := tuiRequest(t, w.peer, localipc.ModelRuleSave)
				if req.Params != params {
					t.Fatalf("save changed target, revision or reviewed text: %+v", req.Params)
				}
				tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: code, Detail: connectFixtureKey})
				if _, next := m.Update(<-done); next != nil || strings.Contains(m.View().Content, connectFixtureKey) {
					t.Fatal("save automatically retried or disclosed the diagnostic")
				}
				return req
			}
			save(localipc.CodeConfigConflict)
			if !strings.Contains(o.note, "冲突") || m.connect.pending != nil || o.editor == nil || o.editor.text != edited {
				t.Fatal("revision conflict lost the edit or left a pending save")
			}
			rule.Revision, rule.Text = strings.Repeat("d", 64), "other client's change"
			wire.turnRead(tuiSelectionCtrl(m, 'r'), localipc.ModelRuleGet, target)(localipc.ModelRuleGetResult{Rule: rule})
			compare := strings.Join(o.review, "\n")
			if !strings.Contains(compare, rule.Text) || !strings.Contains(compare, edited) || workbenchConfirm(t, m) != nil || o.editor.text != edited {
				t.Fatal("reload overwrote the draft or saved without another preview")
			}
			params = preview("e")
			write := save(localipc.CodeRunUnresolved)
			key := localipc.GetCommandReceiptParams{OriginInstance: write.InstanceID, Method: localipc.ModelRuleSave, RequestID: write.RequestID}
			tuiPress(m, tea.KeyEscape)
			m.switchWorkspace(t.TempDir(), CoreTarget{})
			if m.openConnect("", true) != nil || m.connect.pending == nil || m.connect.pending.query != key || m.connect.panel.page != "receipt" {
				t.Fatal("closing and switching projects lost the write lock")
			}
			for _, receipt := range []struct {
				id, preview string
				complete    bool
			}{
				{tuiRun1, params.PreviewRevision, false},
				{write.RequestID, strings.Repeat("c", 64), false},
				{write.RequestID, params.PreviewRevision, true},
			} {
				frame, err := localipc.EncodeFrame(localipc.Result{RequestID: receipt.id, Value: localipc.ModelRuleSaveResult{
					Receipt: localipc.ModelRuleReceipt{PreviewRevision: receipt.preview, Revision: strings.Repeat("1", 64)}}})
				if err != nil {
					t.Fatal(err)
				}
				done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
				query := connectReply(t, w, localipc.GetCommandReceipt, localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(frame[4:])}})
				finishConnectCmd(t, w, done)
				if query.Params != key || (m.connect.pending == nil) != receipt.complete || w.starts.Load() != 0 {
					t.Fatal("lookup changed the original request or accepted an unrelated receipt")
				}
			}
			tuiPress(m, tea.KeyEscape)
			m.switchWorkspace(target.Workspace, CoreTarget{})
			if m.input.Value() != "unsent message" || m.selections[""] != (coreTurnSelection{}) {
				t.Fatal("editing model rules changed the conversation draft")
			}
		})
	}
}
