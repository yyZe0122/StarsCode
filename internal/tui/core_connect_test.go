package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const connectFixtureKey = "synthetic-connection-secret"

func connectFixtureView(state string, digit string) localipc.ConfigView {
	return localipc.ConfigView{Inspection: providerconfig.Inspection{State: state}, SavedRevision: strings.Repeat(digit, 64)}
}

func TestCoreConnectProductsAndSparseChanges(t *testing.T) {
	for _, product := range connectProducts {
		t.Run(product.id, func(t *testing.T) {
			f := newConnectForm(product, nil)
			if product.id == "kimi" {
				f.program = filepath.Join(t.TempDir(), "kimi.exe")
			}
			if product.id == "custom" {
				f.address = "http://example.invalid:8000/v1"
			}
			f.selectModel("vendor/model", true)
			f.selectModel("other/model", false)
			if !f.native() {
				f.permission = "approval"
			}
			if providerconfig.OfficialEffortDriver(product.id) {
				f.levels[f.use] = []string{"medium", "high"}
				f.efforts[f.use] = "high"
			}
			first := connectFixtureView("missing", "a")
			init, problem := f.plan(first, nil, connectFixtureKey, true)
			if problem != "" || init.method() != localipc.ConfigInit || init.init.ExpectedRevision != first.SavedRevision || init.init.Main != product.id+"/vendor/model" || init.target.driver != product.driverID() {
				t.Fatal("wrong initialization", problem)
			}
			fields := init.init.Provider.Fields
			if !fields.ValidProviderSettings(false) {
				t.Fatal("invalid initialization fields")
			}
			if f.native() {
				opts := fields["options"].(providerconfig.Fields)
				if len(fields["models"].(providerconfig.Fields)) != 2 || opts["baseURL"] != f.address {
					t.Fatal("missing native models/endpoint")
				}
				if product.id == "custom" {
					if _, set := opts["apiKey"]; set {
						t.Fatal("key injected for anonymous endpoint")
					}
				} else {
					preset, _ := providerconfig.ModelListPreset(f.preset())
					if preset.Protocol != fields["protocol"] || preset.BaseURL != f.address || opts["apiKey"] != "{env:"+f.env+"}" ||
						!connectEnvName.MatchString(f.env) || f.env == connectNewEnv() {
						t.Fatal("wrong preset or reference")
					}
				}
			} else if fields["permission_mode"] != "approval" || fields["auth_mode"] != "local" || fields["driver"] != product.driverID() ||
				product.id == "kimi" && fields["acp_profile"] != "kimi-code" || !slices.Equal(fields["model_ids"].([]string), f.selected) {
				t.Fatal("wrong official declaration")
			}
			existing := connectFixtureView("editable", "b")
			existing.Main = "other/original"
			patch, problem := f.plan(existing, nil, connectFixtureKey, true)
			if problem != "" || patch.method() != localipc.ConfigApply || patch.apply.ExpectedRevision != existing.SavedRevision || patch.target.main != existing.Main ||
				slices.ContainsFunc(patch.apply.Ops, func(op providerconfig.Operation) bool { return op.Op == "set_binding" }) {
				t.Fatal("existing default changed", problem)
			}
			f.bind = true
			patch, problem = f.plan(existing, nil, connectFixtureKey, true)
			if problem != "" || patch.apply.Ops[len(patch.apply.Ops)-1].Op != "set_binding" || patch.target.main != init.init.Main {
				t.Fatal("explicit default ignored")
			}
			for _, v := range []any{init.init, patch.apply} {
				raw, err := json.Marshal(v)
				if err != nil || strings.Contains(string(raw), connectFixtureKey) {
					t.Fatal("unsafe config payload")
				}
			}
		})
	}
}

func TestCoreConnectSavedModesAndCandidates(t *testing.T) {
	view := connectFixtureView("editable", "b")
	view.Main = "other/one"
	view.Provider = &providerconfig.ProviderView{ID: "desk", Driver: "codex", Enabled: true, Executable: "codex",
		ModelIDs: []string{"keep", "remove"}, ModelEfforts: map[string]string{"keep": "high", "remove": "medium"},
		SupportedEfforts: map[string][]string{"keep": {"high", "medium"}, "remove": {"medium"}}}
	f, problem := savedConnectForm(view, nil)
	if problem != "" || f.login != "isolated" || f.permission != "full" {
		t.Fatal("wrong product defaults")
	}
	f.toggleModel("remove")
	f.selectModel("more", false)
	plan, problem := f.plan(view, nil, "", false)
	if problem != "" || len(plan.apply.Ops) != 1 || len(plan.apply.Ops[0].Fields) != 1 || !slices.Equal(plan.apply.Ops[0].Fields["model_ids"].([]string), []string{"keep", "more"}) {
		t.Fatal("unrelated fields rewritten", problem)
	}
	f.login = "local"
	f.resetSource()
	if _, problem = f.plan(view, nil, "", false); problem == "" {
		t.Fatal("changed source retained stale effort without inspection")
	}
	plan, problem = f.plan(view, nil, "", true)
	if problem != "" || len(plan.apply.Ops[0].Fields["model_efforts"].(map[string]string)) != 0 {
		t.Fatal("source change did not clear stale efforts")
	}
	view.Provider = &providerconfig.ProviderView{ID: "adapter", Enabled: true, Driver: "acp", ACPProfile: "local-command"}
	if _, problem = savedConnectForm(view, nil); problem == "" {
		t.Fatal("generic ACP treated as Kimi")
	}
	items := []localipc.CatalogItem{{ProviderID: "codex"}, {ProviderID: "codex-2"}}
	f = newConnectForm(connectProducts[0], items)
	if f.id != "codex-3" || f.validateID("codex", items) == "" {
		t.Fatal("existing ID reused")
	}
	for _, s := range []string{"https://user:p@example.invalid", "https://example.invalid/?", "https://example.invalid#", "https://example.invalid/?x=y", "http://", "https://:80", "file:///root", "https://example.invalid/\nextra"} {
		if connectAddress(s) {
			t.Fatal("unsafe address accepted")
		}
	}
}

func TestCoreConnectOfficialInstallationSelection(t *testing.T) {
	p := connectPanel{form: newConnectForm(connectProducts[0], nil), inspection: true}
	p.prepareQuery("browse", "")
	a, b := filepath.Join(t.TempDir(), "first.exe"), filepath.Join(t.TempDir(), "second.exe")
	result := localipc.OfficialModelsDiscoverReport{Product: "codex", State: "ok", InstallationID: "first",
		Programs: []localipc.OfficialProgram{{State: "verified", ID: "first", Executable: a}, {State: "verified", ID: "second", Executable: b}},
		Models:   []localipc.OfficialModel{{ID: "vendor/chat", Efforts: []string{"high", "max"}}}}
	p.applyObservation(connectObservation{official: &result})
	if p.form.program != "codex" || len(p.form.programs) != 2 || len(p.form.remote) != 0 {
		t.Fatal("silently used first installation")
	}
	p.prepareQuery("install", "second")
	result.InstallationID = "second"
	p.applyObservation(connectObservation{official: &result})
	if p.form.program != b || !slices.Equal(p.effortChoices("vendor/chat"), []string{"high", "max"}) {
		t.Fatal("explicit verified program not selected")
	}
	p.form = newConnectForm(connectProducts[0], nil)
	p.prepareQuery("browse", "")
	result.Programs = result.Programs[:1]
	p.applyObservation(connectObservation{official: &result})
	if p.form.program != "codex" {
		t.Fatal("mismatched installation used")
	}
	result.InstallationID = "first"
	p.applyObservation(connectObservation{official: &result})
	if p.form.program != a || len(p.form.remote) != 1 {
		t.Fatal("unique verified installation not carried over")
	}
}

func runConnectCmd(t *testing.T, cmd tea.Cmd) <-chan tea.Msg {
	t.Helper()
	if cmd == nil {
		t.Fatal("missing command")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	return done
}

func finishConnectCmd(t *testing.T, w *tuiSelectionWire, done <-chan tea.Msg) {
	t.Helper()
	msg := (<-done).(coreConnectMsg)
	if strings.Contains(fmt.Sprintf("%+v", msg), connectFixtureKey) {
		t.Fatal("key escaped in event")
	}
	if _, next := w.Update(msg); next != nil {
		t.Fatal("unexpected action after reply")
	}
}

func connectReply(t *testing.T, w *tuiSelectionWire, method string, value any) localipc.Request {
	t.Helper()
	req := tuiRequest(t, w.peer, method)
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: value})
	return req
}

func openConnectWire(t *testing.T, product string) *tuiSelectionWire {
	t.Helper()
	w := tuiOpenSelectionWire(t, CoreTarget{}, "", true, localipc.GroupProfiles)
	w.Init()
	done := runConnectCmd(t, w.openConnect(product, false))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: connectFixtureView("missing", "a")})
	finishConnectCmd(t, w, done)
	return w
}

func connectFocus(t *testing.T, m *coreModel, action string) {
	t.Helper()
	rows := m.connect.panel.options()
	i := slices.IndexFunc(rows, func(row connectOption) bool { return row.action == action })
	if i < 0 {
		t.Fatal("missing field", action)
	}
	tuiPress(m, tea.KeyHome)
	for range i {
		tuiPress(m, tea.KeyDown)
	}
}

func connectEnter(t *testing.T, m *coreModel, action, value string) {
	t.Helper()
	connectFocus(t, m, action)
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: value})
	if strings.Contains(m.View().Content, connectFixtureKey) {
		t.Fatal("unmasked key")
	}
	tuiPress(m, tea.KeyEnter)
}

func confirmConnect(t *testing.T, m *coreModel) <-chan tea.Msg {
	t.Helper()
	connectFocus(t, m, "review")
	tuiPress(m, tea.KeyEnter)
	if m.connect.panel.page != "review" {
		t.Fatal("review blocked", m.connect.panel.note)
	}
	if tuiPress(m, tea.KeyEnter) != nil || m.connect.pending != nil {
		t.Fatal("Enter alone wrote before arming")
	}
	tuiPress(m, tea.KeyRight)
	cmd := tuiPress(m, tea.KeyEnter)
	if m.connect.panel.password.text != "" || tuiPress(m, tea.KeyEnter) != nil {
		t.Fatal("retained key or repeated write")
	}
	return runConnectCmd(t, cmd)
}

func connectSaved(t *testing.T, w *tuiSelectionWire, v localipc.ConfigView) {
	t.Helper()
	item := localipc.CatalogItem{Enabled: true, ProviderID: v.Provider.ID, Driver: v.Provider.Driver, Model: v.Main}
	if item.Driver == "" {
		item.Driver = "native"
	}
	connectReply(t, w, localipc.ConfigCatalog, localipc.ConfigCatalogResult{Catalog: localipc.CatalogPage{View: "saved", Basis: "saved", Main: v.Main, Items: []localipc.CatalogItem{item}}})
	req := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
	if req.Params.(localipc.ConfigGetParams).ProviderID != item.ProviderID {
		t.Fatal("read wrong instance")
	}
}

func connectReceipt(revision string) localipc.ConfigWriteResult {
	return localipc.ConfigWriteResult{ConfigWrite: localipc.ConfigWriteReceipt{SavedRevision: revision}}
}

func TestCoreConnectKeyboardAndCredentialRepair(t *testing.T) {
	w := openConnectWire(t, "openai")
	m := w.coreModel
	m.input.SetValue("草稿")
	m.input.SetCursorColumn(1)
	cursor := *m.input.Cursor()
	role, mode := "reviewer", driver.Plan
	m.saveSelection("", coreTurnSelection{role: &role, mode: &mode})
	for _, width := range []int{42, 120} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 26})
		for _, line := range strings.Split(m.connectText(), "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatal("line overflow")
			}
		}
	}
	connectEnter(t, m, "password", connectFixtureKey)
	connectEnter(t, m, "manual", "vendor/chat")
	p := m.connect.panel
	done := confirmConnect(t, m)
	saved := connectFixtureView("editable", "b")
	saved.Main = "openai/vendor/chat"
	saved.Provider = &providerconfig.ProviderView{Enabled: true, ID: "openai", Protocol: "openai-responses", Options: &providerconfig.OptionsView{BaseURL: p.form.address, APIKey: providerconfig.CredentialView{Source: "env", Key: p.form.env}}}
	init := connectReply(t, w, localipc.ConfigInit, connectReceipt(saved.SavedRevision))
	raw, err := json.Marshal(init.Params)
	if err != nil || strings.Contains(string(raw), connectFixtureKey) || !strings.Contains(string(raw), "{env:"+p.form.env+"}") {
		t.Fatal("unsafe first write")
	}
	connectSaved(t, w, saved)
	set := tuiRequest(t, w.peer, localipc.CredentialSet)
	req := set.Params.(localipc.CredentialSetParams)
	if req.ExpectedRevision != saved.SavedRevision || req.Value != connectFixtureKey || req.Key != p.form.env || req.Target.ProviderID != "openai" || req.Target.Field != "apiKey" {
		t.Fatal("unverified credential destination")
	}
	tuiSend(t, w.peer, localipc.Error{RequestID: set.RequestID, Code: "credential_invalid", Detail: connectFixtureKey})
	finishConnectCmd(t, w, done)
	if !p.repair || m.selections[""].model != nil || strings.Contains(m.View().Content, connectFixtureKey) {
		t.Fatal("failed key was staged or exposed")
	}
	connectEnter(t, m, "password", connectFixtureKey)
	done = confirmConnect(t, m)
	connectSaved(t, w, saved)
	saved.SavedRevision = strings.Repeat("c", 64)
	connectReply(t, w, localipc.CredentialSet, connectReceipt(saved.SavedRevision))
	saved.Provider.Options.APIKey.LocalSet = true
	connectSaved(t, w, saved)
	finishConnectCmd(t, w, done)
	selection := m.selections[""]
	if m.hasPanel() || m.connect.pending != nil || selection.model == nil || selection.model.ref != saved.Main || selection.model.driverID != "native" ||
		selection.role != &role || selection.mode != &mode || *m.input.Cursor() != cursor || m.input.Value() != "草稿" || w.starts.Load() != 0 {
		t.Fatal("repair lost draft state or sent a turn")
	}
}

func TestCoreConnectExplicitInspectionUsesSeparatePipe(t *testing.T) {
	ctx := tuiTestContext(t)
	main, peer := tuiPipe(t, ctx)
	extra, check := tuiPipe(t, ctx)
	handshake := coreclient.Handshake{Capabilities: []string{localipc.GroupCore}, OptionalCapabilities: []string{localipc.GroupProfiles, localipc.GroupInspection}}
	hello := func(conn net.Conn) {
		h := tuiRead(t, conn).(localipc.Hello)
		tuiSend(t, conn, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: h.Capabilities, InstanceID: tuiInstance})
	}
	ready := make(chan *coreclient.Client, 1)
	go func() {
		c, err := coreclient.Open(ctx, main, handshake, nil)
		if err != nil {
			t.Error(err)
		}
		ready <- c
	}()
	hello(peer)
	client := <-ready
	if client == nil {
		t.Fatal("could not open fixture")
	}
	dial := func(context.Context) (net.Conn, error) { return extra, nil }
	m := tuiTestModel(t, ctx, tuiConfig(t, client, CoreTarget{}, dial))
	w := &tuiSelectionWire{coreModel: m, peer: peer}
	m.Init()
	done := runConnectCmd(t, m.openConnect("deepseek", false))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: connectFixtureView("missing", "a")})
	finishConnectCmd(t, w, done)
	connectEnter(t, m, "password", connectFixtureKey)
	connectFocus(t, m, "discover")
	if tuiPress(m, tea.KeyEnter) != nil || tuiPress(m, tea.KeyEnter) != nil || !strings.Contains(m.connectText(), "api.deepseek.com") || strings.Contains(m.connectText(), connectFixtureKey) {
		t.Fatal("query started without explicit recipient confirmation")
	}
	tuiPress(m, tea.KeyRight)
	done = runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	hello(check)
	req := tuiRequest(t, check, localipc.PresetModelsDiscover)
	params := req.Params.(localipc.PresetModelsDiscoverParams)
	if params.PresetID != "deepseek" || params.APIKey != connectFixtureKey {
		t.Fatal("preset target was changed")
	}
	tuiSend(t, check, localipc.Result{RequestID: req.RequestID, Value: localipc.PresetModelsDiscoverResult{
		PresetModelsDiscover: localipc.PresetModelsDiscoverReport{PresetID: "deepseek", CheckedAt: "2026-12-12T00:00:00Z", State: "complete", IDs: []string{"vendor/new"}},
	}})
	finishConnectCmd(t, w, done)
	if !slices.Equal(m.connect.panel.form.remote, []string{"vendor/new"}) || len(m.connect.panel.form.selected) != 0 {
		t.Fatal("unexpected discovery result")
	}
	done = runConnectCmd(t, m.openConnect("custom", false))
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: connectFixtureView("missing", "b")})
	finishConnectCmd(t, w, done)
	p := m.connect.panel
	p.form.address = "https://api.deepseek.com/v1"
	p.prepareQuery("discover", "")
	if p.page == "query" || p.password.text != "" {
		t.Fatal("custom URL promoted to a preset or inherited the key")
	}
}
