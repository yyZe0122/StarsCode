package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestCoreConnectMissingGrantsInvalidAndStaleReads(t *testing.T) {
	for _, persistent := range []bool{true, false} {
		w := tuiOpenSelectionWire(t, CoreTarget{}, "", persistent)
		w.Init()
		if w.openConnect("codex", false) != nil || !strings.Contains(w.connectText(), "profiles") {
			t.Fatal("connection opened without grants")
		}
		tuiPress(w.coreModel, tea.KeyEscape)
	}
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	w.Init()
	cmd := runConnectCmd(t, w.openConnect("codex", false))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: connectFixtureView("invalid", "a")})
	finishConnectCmd(t, w, cmd)
	if !strings.Contains(w.connectText(), "损坏") || tuiPress(w.coreModel, tea.KeyEnter) != nil {
		t.Fatal("attempted to overwrite damaged config")
	}
	old := runConnectCmd(t, w.openConnect("codex", false))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: connectFixtureView("missing", "b")})
	late := <-old
	cmd = runConnectCmd(t, w.openConnect("claude", false))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: connectFixtureView("missing", "c")})
	finishConnectCmd(t, w, cmd)
	w.Update(late)
	p := w.connect.panel
	if p.form.product.id != "claude" || p.inspection || p.view.SavedRevision != strings.Repeat("c", 64) {
		t.Fatal("stale panel took over the current target")
	}
	p.prepareQuery("browse", "")
	if p.page == "query" {
		t.Fatal("offered inspection without permission")
	}
}

func TestCoreConnectApplyConflictNeverOverwrites(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	m := w.coreModel
	m.Init()
	done := runConnectCmd(t, m.openConnect("codex", false))
	existing := connectFixtureView("editable", "a")
	existing.Main = "codex/old"
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: existing})
	item := localipc.CatalogItem{Enabled: true, ProviderID: "codex", Driver: "codex", Model: existing.Main}
	connectReply(t, w, localipc.ConfigCatalog, localipc.ConfigCatalogResult{Catalog: localipc.CatalogPage{View: "saved", Basis: "saved", Main: existing.Main, Items: []localipc.CatalogItem{item}}})
	finishConnectCmd(t, w, done)
	connectEnter(t, m, "manual", "vendor/new")
	done = confirmConnect(t, m)
	req := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: existing})
	if req.Params.(localipc.ConfigGetParams).ProviderID != "codex-2" {
		t.Fatal("missing unique ID check")
	}
	write := tuiRequest(t, w.peer, localipc.ConfigApply)
	patch := write.Params.(localipc.ConfigApplyParams)
	if patch.ExpectedRevision != existing.SavedRevision || len(patch.Ops) != 1 || patch.Ops[0].ProviderID != "codex-2" {
		t.Fatal("not a sparse patch")
	}
	tuiSend(t, w.peer, localipc.Error{RequestID: write.RequestID, Code: "config_conflict", Detail: connectFixtureKey})
	finishConnectCmd(t, w, done)
	if !strings.Contains(m.connectText(), "冲突") || strings.Contains(m.connectText(), connectFixtureKey) || m.connect.pending != nil || m.selections[""].model != nil || m.connect.panel.form.use != "vendor/new" {
		t.Fatal("conflict was retried, exposed details or lost draft")
	}
}

func TestCoreConnectUnknownWriteOnlyChecksOriginalReceipt(t *testing.T) {
	w := openConnectWire(t, "openai")
	m := w.coreModel
	connectEnter(t, m, "password", connectFixtureKey)
	connectEnter(t, m, "manual", "vendor/chat")
	done := confirmConnect(t, m)
	write := tuiRequest(t, w.peer, localipc.ConfigInit)
	tuiSend(t, w.peer, localipc.Error{RequestID: write.RequestID, Code: "run_unresolved", Detail: connectFixtureKey})
	late := <-done
	m.resetView(CoreTarget{TreeID: tuiTreeB})
	if m.openConnect("claude", false) != nil {
		t.Fatal("lost lock on navigation")
	}
	m.Update(late)
	key := localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: write.RequestID, Method: localipc.ConfigInit}
	if m.connect.pending == nil || m.connect.pending.query != key || strings.Contains(fmt.Sprintf("%+v", m.connect.pending), connectFixtureKey) {
		t.Fatal("lost or exposed original write")
	}
	for _, state := range []string{"pending", "unknown", "missing", "wrong id", "stale", "refused"} {
		tuiPress(m, tea.KeyEscape)
		if m.openConnect("", true) != nil {
			t.Fatal("new read or write while locked")
		}
		done = runConnectCmd(t, tuiPress(m, tea.KeyEnter))
		query := tuiRequest(t, w.peer, localipc.GetCommandReceipt)
		if query.Params != key {
			t.Fatal("receipt identity changed")
		}
		receipt := localipc.CommandReceipt{State: state}
		if state == "missing" {
			tuiSend(t, w.peer, localipc.Error{RequestID: query.RequestID, Code: "not_found"})
		} else {
			if state == "wrong id" || state == "stale" || state == "refused" {
				var frame localipc.Frame = localipc.Error{RequestID: write.RequestID, Code: "config_conflict"}
				if state == "wrong id" {
					frame = localipc.Error{RequestID: query.RequestID, Code: "config_conflict"}
				}
				if state == "stale" {
					frame = localipc.Result{RequestID: write.RequestID, Value: connectReceipt(strings.Repeat("b", 64))}
				}
				raw, err := localipc.EncodeFrame(frame)
				if err != nil {
					t.Fatal(err)
				}
				receipt = localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}
			}
			tuiSend(t, w.peer, localipc.Result{RequestID: query.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: receipt}})
			if state == "stale" {
				v := connectFixtureView("editable", "c")
				v.Main = "openai/vendor/chat"
				v.Provider = &providerconfig.ProviderView{ID: "openai", Enabled: true, Options: &providerconfig.OptionsView{APIKey: providerconfig.CredentialView{Source: "env", Key: m.connect.pending.target.env}}}
				connectSaved(t, w, v)
			}
		}
		finishConnectCmd(t, w, done)
		if state == "refused" {
			if m.connect.pending != nil {
				t.Fatal("terminal refusal remained locked")
			}
		} else if m.connect.pending == nil || m.connect.pending.query != key {
			t.Fatal("nonterminal receipt released the write", state)
		}
		if len(m.selections) != 0 || w.starts.Load() != 0 {
			t.Fatal("changed conversation on receipt lookup")
		}
	}
}

func TestCoreConnectCredentialPreconditions(t *testing.T) {
	for _, scenario := range []string{"override", "existing", "wrong key", "wrong revision", "wrong provider"} {
		t.Run(scenario, func(t *testing.T) {
			w := openConnectWire(t, "openai")
			m := w.coreModel
			connectEnter(t, m, "password", connectFixtureKey)
			connectEnter(t, m, "manual", "m")
			done := confirmConnect(t, m)
			saved := connectFixtureView("editable", "b")
			saved.Main = "openai/m"
			cred := providerconfig.CredentialView{Source: "env", Key: m.connect.panel.form.env, LocalSet: scenario == "existing", ProcessOverride: scenario == "override"}
			if scenario == "wrong key" {
				cred.Key = "WRONG"
			}
			saved.Provider = &providerconfig.ProviderView{ID: "openai", Enabled: true, Options: &providerconfig.OptionsView{APIKey: cred}}
			connectReply(t, w, localipc.ConfigInit, connectReceipt(saved.SavedRevision))
			if scenario == "wrong revision" {
				saved.SavedRevision = strings.Repeat("d", 64)
			}
			item := localipc.CatalogItem{Enabled: true, ProviderID: "openai", Model: saved.Main, Driver: "native"}
			connectReply(t, w, localipc.ConfigCatalog, localipc.ConfigCatalogResult{Catalog: localipc.CatalogPage{View: "saved", Basis: "saved", Main: saved.Main, Items: []localipc.CatalogItem{item}}})
			if scenario == "wrong provider" {
				saved.Provider.ID = "wrong"
			}
			connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: saved})
			finishConnectCmd(t, w, done)
			if m.selections[""].model != nil || !m.connectActive() || m.connect.panel.password.text != "" || m.connect.panel.page != "stop" {
				t.Fatal("unsafe key target was used")
			}
		})
	}
}

func TestCoreConnectCancellationAndSecrets(t *testing.T) {
	w := openConnectWire(t, "openai")
	m := w.coreModel
	m.input.SetValue("original")
	connectFocus(t, m, "password")
	tuiPress(m, tea.KeyEnter)
	p := m.connect.panel
	m.Update(tea.PasteMsg{Content: connectFixtureKey + "\nnext"})
	if p.password.text != "" {
		t.Fatal("multiline paste accepted")
	}
	m.Update(tea.PasteMsg{Content: connectFixtureKey})
	tuiPress(m, tea.KeyEscape)
	if p.password.text != "" || m.input.Value() != "original" {
		t.Fatal("secret remained after edit cancellation")
	}
	connectEnter(t, m, "password", connectFixtureKey)
	connectFocus(t, m, "protocol")
	tuiPress(m, tea.KeyRight)
	if p.password.text != "" || p.form.protocol != "openai-chat" {
		t.Fatal("secret retained across target switch")
	}
	connectEnter(t, m, "password", connectFixtureKey)
	m.setPanel(coreTasksPanel)
	if p.password.text != "" || m.connectActive() || m.input.Value() != "original" {
		t.Fatal("secret retained across panels")
	}
}

func TestCoreConnectUnknownCredentialCanOnlyResumeSecondStep(t *testing.T) {
	w := openConnectWire(t, "openai")
	m := w.coreModel
	connectEnter(t, m, "password", connectFixtureKey)
	connectEnter(t, m, "manual", "chat")
	done := confirmConnect(t, m)
	saved := connectFixtureView("editable", "b")
	saved.Main = "openai/chat"
	saved.Provider = &providerconfig.ProviderView{ID: "openai", Enabled: true, Options: &providerconfig.OptionsView{
		APIKey: providerconfig.CredentialView{Source: "env", Key: m.connect.panel.form.env},
	}}
	connectReply(t, w, localipc.ConfigInit, connectReceipt(saved.SavedRevision))
	connectSaved(t, w, saved)
	write := tuiRequest(t, w.peer, localipc.CredentialSet)
	tuiSend(t, w.peer, localipc.Error{RequestID: write.RequestID, Code: "run_unresolved"})
	finishConnectCmd(t, w, done)
	original := localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: write.RequestID, Method: localipc.CredentialSet}
	for _, state := range []string{"pending", "done"} {
		receipt := localipc.CommandReceipt{State: state}
		if state == "done" {
			raw, err := localipc.EncodeFrame(localipc.Error{RequestID: write.RequestID, Code: "credential_invalid"})
			if err != nil {
				t.Fatal(err)
			}
			receipt.Reply = string(raw[4:])
		}
		done = runConnectCmd(t, tuiPress(m, tea.KeyEnter))
		req := connectReply(t, w, localipc.GetCommandReceipt, localipc.GetCommandReceiptResult{CommandReceipt: receipt})
		if req.Params != original {
			t.Fatal("checked configuration instead of credential receipt")
		}
		finishConnectCmd(t, w, done)
	}
	p := m.connect.panel
	if !p.repair || p.plan.method() != localipc.CredentialSet || p.plan.apply.ExpectedRevision != saved.SavedRevision || p.password.text != "" || m.connect.pending != nil {
		t.Fatal("unknown credential revived an earlier config edit or retained a secret")
	}
}

func TestCoreConnectChangedConnectionDiscardsEditorAndCapturesPaste(t *testing.T) {
	w := openConnectWire(t, "gemini")
	m := w.coreModel
	m.input.SetValue("draft")
	connectFocus(t, m, "password")
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: connectFixtureKey})
	replacement := tuiOpenSelectionWire(t, CoreTarget{}, "", true)
	m.client = replacement.client
	m.Update(tea.PasteMsg{Content: connectFixtureKey})
	if !m.connectActive() || m.connect.panel.password.text != "" || m.input.Value() != "draft" || strings.Contains(m.View().Content, connectFixtureKey) {
		t.Fatal("lost grants escaped the masked editor")
	}
	tuiPress(m, tea.KeyEscape)
	if m.connectActive() {
		t.Fatal("Esc did not close invalidated editor")
	}
}

func TestCoreConnectPassThroughOnlyPublishesExplicitChanges(t *testing.T) {
	v := connectFixtureView("editable", "a")
	v.Main = "router/bound"
	v.Provider = &providerconfig.ProviderView{ID: "router", Enabled: true, Options: &providerconfig.OptionsView{BaseURL: "https://example.invalid"}}
	items := []localipc.CatalogItem{{ProviderID: "router", Driver: "native", Manual: true, Model: v.Main, Enabled: true}}
	f, problem := savedConnectForm(v, items)
	if problem != "" {
		t.Fatal(problem)
	}
	plan, problem := f.plan(v, items, "", false)
	if problem != "" || plan.method() != "" {
		t.Fatal("choosing a binding silently restricted the provider")
	}
	f.selectModel("vendor/new", true)
	plan, problem = f.plan(v, items, "", false)
	if problem != "" || len(plan.apply.Ops) != 2 || plan.apply.Ops[0].ModelKey != "bound" || plan.apply.Ops[1].ModelKey != "vendor/new" {
		t.Fatal("first list discarded a binding")
	}
}

func TestCoreConnectOfficialStagesWithoutSendingOrLeavingScrollback(t *testing.T) {
	for _, product := range connectProducts[:4] {
		t.Run(product.id, func(t *testing.T) {
			w := openConnectWire(t, product.id)
			m := w.coreModel
			p := m.connect.panel
			if product.id == "kimi" {
				p.form.program = filepath.Join(t.TempDir(), "kimi.exe")
			}
			m.binding.selection = localipc.HandoffSelection{Driver: "native", Provider: "other", Model: "other/current"}
			for i := range 50 {
				m.addOutput(int64(i+1), "tool_start", "read", "", true)
			}
			m.refresh(true)
			m.viewport.offset = 4
			anchor := m.outputAnchor()
			connectFocus(t, m, "model")
			tuiPress(m, tea.KeySpace)
			if len(p.form.selected) != 1 {
				t.Fatal("space did not select model")
			}
			done := confirmConnect(t, m)
			v := connectFixtureView("editable", "b")
			v.Main = p.form.id + "/" + p.form.use
			v.Provider = &providerconfig.ProviderView{ID: p.form.id, Enabled: true, Driver: product.driverID(), Executable: p.form.program, ModelIDs: p.form.selected}
			if product.id == "kimi" {
				v.Provider.ACPProfile = "kimi-code"
			}
			connectReply(t, w, localipc.ConfigInit, connectReceipt(v.SavedRevision))
			connectSaved(t, w, v)
			finishConnectCmd(t, w, done)
			s := m.selections[""]
			if m.hasPanel() || s.model == nil || s.model.ref != v.Main || !s.needsHandoff(m.binding.selection) || w.starts.Load() != 0 || m.outputAnchor() != anchor {
				t.Fatal("saved model lost scrollback or bypassed handoff")
			}
		})
	}
}
