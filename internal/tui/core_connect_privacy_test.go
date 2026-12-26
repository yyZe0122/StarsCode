package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestCoreConnectLateResumeCapturesSecretUntilEscape(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	m := w.coreModel
	m.Init()
	root := tuiRoot(tuiTreeB, tuiRun2, "completed", "previous reply", 1, 4)
	m.drafts[root.TreeID] = "saved draft"
	resume := tuiSelectionSlash(m, "/resume "+root.TreeID)
	lookup := tuiRequest(t, w.peer, localipc.RootView)

	open := runConnectCmd(t, tuiSelectionSlash(m, "/model add openai"))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: connectFixtureView("missing", "a")})
	finishConnectCmd(t, w, open)
	connectFocus(t, m, "password")
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: connectFixtureKey})
	p := m.connect.panel
	if p.password.text != connectFixtureKey {
		t.Fatal("masked input was not active during the lookup")
	}

	tuiSend(t, w.peer, localipc.Result{RequestID: lookup.RequestID, Value: localipc.RootViewResult{RootView: root}})
	tuiStep(t, m, resume)
	tuiSubscribe(t, w.peer, root.TreeID, root.HeadSeq, root.HeadSeq)
	if m.root.TreeID != root.TreeID || p.password.text != "" {
		t.Fatal("resume did not switch sessions and immediately clear the editor")
	}
	m.Update(tea.PasteMsg{Content: connectFixtureKey})
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	view := m.View()
	if p.password.text != "" || m.input.Value() != "saved draft" || len(m.drafts) != 0 ||
		view.Cursor != nil || strings.Contains(view.Content, connectFixtureKey) {
		t.Fatal("late resume retained the secret or released input to the new draft")
	}
	if tuiPress(m, tea.KeyEnter) != nil || m.work != nil || w.starts.Load() != 0 {
		t.Fatal("Enter submitted the draft after an asynchronous switch")
	}
	tuiPress(m, tea.KeyEscape)
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m.hasPanel() || m.input.Value() != "saved drafty" {
		t.Fatal("Esc did not return editing to the resumed draft")
	}
}

func TestCoreConnectTargetChangeRequiresFreshEnv(t *testing.T) {
	for _, change := range []struct{ field, value string }{
		{"url", "https://b.example.invalid"}, {"protocol", providerconfig.ProtocolAnthropicMessages}, {"id", "second"},
	} {
		t.Run(change.field, func(t *testing.T) {
			w := openConnectWire(t, "custom")
			m, p := w.coreModel, w.connect.panel
			connectEnter(t, m, "url", "https://a.example.invalid")
			connectFocus(t, m, "auth")
			tuiPress(m, tea.KeyLeft)
			connectEnter(t, m, "env", "A_KEY")
			connectEnter(t, m, "manual", "vendor/chat")
			connectFocus(t, m, "review")
			tuiPress(m, tea.KeyEnter)
			if p.page != "review" || p.plan.target.env != "A_KEY" {
				t.Fatal("missing original environment reference")
			}
			tuiPress(m, tea.KeyEscape)
			connectFocus(t, m, change.field)
			if change.field == "protocol" {
				tuiPress(m, tea.KeyRight)
			} else {
				tuiPress(m, tea.KeyEnter)
				tuiSelectionCtrl(m, 'u')
				m.Update(tea.PasteMsg{Content: change.value})
				tuiPress(m, tea.KeyEnter)
			}
			if p.form.env != "" || p.plan.target.env != "" || p.plan.method() != "" {
				t.Fatal("target change retained the old reference or review plan")
			}
			connectFocus(t, m, "review")
			tuiPress(m, tea.KeyEnter)
			if p.page != "form" || p.note == "" {
				t.Fatal("new target was reviewable without a fresh reference")
			}
			connectEnter(t, m, "env", "B_KEY")
			done := confirmConnect(t, m)
			req := tuiRequest(t, w.peer, localipc.ConfigInit)
			raw, err := json.Marshal(req.Params)
			if err != nil || strings.Contains(string(raw), "A_KEY") || !strings.Contains(string(raw), "{env:B_KEY}") ||
				!strings.Contains(string(raw), change.value) {
				t.Fatal("new target did not receive only the replacement reference")
			}
			tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: "config_conflict"})
			finishConnectCmd(t, w, done)
		})
	}
}

func TestCoreConnectKeepAndFillSavedReference(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	m := w.coreModel
	m.Init()
	v := connectFixtureView("editable", "a")
	v.Main = "desk/chat"
	item := localipc.CatalogItem{ProviderID: "desk", Driver: "native", Enabled: true, Model: v.Main}
	open := runConnectCmd(t, tuiSelectionSlash(m, "/model manage"))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
	connectReply(t, w, localipc.ConfigCatalog, localipc.ConfigCatalogResult{Catalog: localipc.CatalogPage{
		View: "saved", Basis: "saved", Main: v.Main, Items: []localipc.CatalogItem{item},
	}})
	finishConnectCmd(t, w, open)
	v.Provider = &providerconfig.ProviderView{ID: item.ProviderID, Enabled: true, Options: &providerconfig.OptionsView{
		BaseURL: "https://a.example.invalid", APIKey: providerconfig.CredentialView{Source: "env", Key: "A_KEY"},
	}}
	edit := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
	finishConnectCmd(t, w, edit)
	p := m.connect.panel
	connectFocus(t, m, "review")
	tuiPress(m, tea.KeyEnter)
	if p.page != "review" || p.form.auth != "keep" || p.plan.method() != "" {
		t.Fatal("unchanged connection did not preserve the stored authentication")
	}
	tuiPress(m, tea.KeyEscape)
	connectFocus(t, m, "auth")
	tuiPress(m, tea.KeyRight)
	connectEnter(t, m, "password", connectFixtureKey)
	connectFocus(t, m, "review")
	tuiPress(m, tea.KeyEnter)
	if p.page != "review" || p.plan.method() != localipc.CredentialSet || p.plan.target.env != "A_KEY" {
		t.Fatal("credential repair did not retain the original variable and skip configuration changes")
	}
}
