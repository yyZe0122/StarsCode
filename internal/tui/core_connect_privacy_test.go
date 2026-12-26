package tui

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func rejectConnectPaste(t *testing.T, m *coreModel, field, value string) {
	t.Helper()
	p, draft := m.connect.panel, m.input.Value()
	configAction(t, m, field)
	tuiSelectionCtrl(m, 'u')
	m.Update(tea.PasteMsg{Content: value})
	if p.editor.text != "" || p.note == "" || strings.Contains(m.View().Content, "SecretCanary") || m.input.Value() != draft {
		t.Fatal("sensitive paste reached the editor, terminal or draft", field)
	}
	if tuiPress(m, tea.KeyEnter) != nil || p.edit != field || p.job != nil || m.connect.pending != nil {
		t.Fatal("Enter accepted a rejected paste", field)
	}
	tuiPress(m, tea.KeyEscape)
}

func TestCoreConnectPrivateReferencesAndKeys(t *testing.T) {
	w := configWire(t)
	m, v := w.coreModel, configHTTP()
	const key = "ghp_SecretCanary123456"
	v.Provider.Options.Headers = map[string]providerconfig.CredentialView{"Authorization": {Source: "env", Key: key}}
	p := configForm(t, w, v)
	if strings.Contains(m.connectText(), "SecretCanary") || slices.ContainsFunc(p.options(), func(row connectOption) bool { return row.action == "credential" }) {
		t.Fatal("a saved secret-looking reference was shown or offered as a credential target")
	}
	rejectConnectPaste(t, m, "ref", key)
	rejectConnectPaste(t, m, "newRef", "X-Key="+key)
	rejectConnectPaste(t, m, "display", "Bearer SecretCanary")
	if p.form.headers.patch != nil || p.form.display != "" {
		t.Fatal("rejection changed the provider")
	}
	configAction(t, m, "newRef")
	for _, r := range "Authorization=" + key {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		if strings.Contains(m.View().Content, "SecretCanary") {
			t.Fatal("typed key was echoed")
		}
	}
	if p.editor.text != "" || p.note == "" || tuiPress(m, tea.KeyEnter) != nil || p.edit != "newRef" {
		t.Fatal("the tail of a rejected key was accepted")
	}
	tuiSelectionCtrl(m, 'u')
	m.Update(tea.PasteMsg{Content: "Authorization=TEAM_TOKEN"})
	if !strings.Contains(m.connectText(), "Authorization=TEAM_TOKEN") {
		t.Fatal("valid reference could not be entered after clearing")
	}
	tuiPress(m, tea.KeyEnter)
	configEdit(t, m, "newRef", "X-Key=TEAM_KEY")
	configAction(t, m, "saveOnly")
	configApply(t, w, v.SavedRevision, providerconfig.Operation{Op: "put_provider", ProviderID: "desk", Fields: providerconfig.Fields{
		"options": providerconfig.Fields{"headers": providerconfig.Fields{"Authorization": "{env:TEAM_TOKEN}", "X-Key": "{env:TEAM_KEY}"}}}})
}

func TestCoreConnectPrivateVariableAndMaskedInput(t *testing.T) {
	w := openConnectWire(t, "openai")
	m, p := w.coreModel, w.connect.panel
	const key = "ghp_SecretCanary123456"
	configAction(t, m, "auth")
	rejectConnectPaste(t, m, "env", key)
	if p.form.env != "" {
		t.Fatal("key stored as environment variable name")
	}
	connectFocus(t, m, "auth")
	tuiPress(m, tea.KeyLeft)
	configAction(t, m, "password")
	m.Update(tea.PasteMsg{Content: key})
	if p.password.text != key || strings.Contains(m.View().Content, key) {
		t.Fatal("masked editor rejected or exposed the key")
	}
	tuiPress(m, tea.KeyEnter)
	connectEnter(t, m, "manual", "chat")
	configAction(t, m, "review")
	raw, err := json.Marshal(p.plan.init)
	if err != nil || p.page != "review" || p.password.text != key || !p.plan.target.addKey ||
		strings.Contains(string(raw)+strings.Join(p.confirmLines(1024, m.ui()), ""), key) {
		t.Fatal("masked key was rejected or exposed in the configuration or review")
	}
}

func TestCoreConnectPrivateMCPArguments(t *testing.T) {
	w := toolsTerminal(t)
	m := w.coreModel
	mediaPipe(t, m)
	p := configMCP(t, w, providerconfig.MCPServerView{Type: "stdio", Enabled: true, Command: "adapter", ArgsSet: true,
		Env: map[string]providerconfig.CredentialView{"TOKEN": {Source: "env", Key: "KEEP_TOKEN"}}})
	rejectConnectPaste(t, m, "serverArgs", `["--api-key","sk-SecretCanary123456"]`)
	rejectConnectPaste(t, m, "serverArgs", `["--profile","\u0073k-SecretCanary123456"]`)
	rejectConnectPaste(t, m, "newRef", "TOKEN=ghp_SecretCanary123456")
	if p.server.args != nil || p.server.refs.patch != nil {
		t.Fatal("rejection discarded existing arguments or environment bindings")
	}
	configAction(t, m, "probe")
	if p.page != "query" || strings.Contains(strings.Join(p.confirmLines(1024, m.ui()), ""), "SecretCanary") {
		t.Fatal("probe did not preserve the saved opaque arguments")
	}
	tuiPress(m, tea.KeyEscape)
	configEdit(t, m, "serverArgs", `["--api-key-env","TEAM_KEY","--name","room one",""]`)
	configEdit(t, m, "newRef", "TOKEN=TEAM_TOKEN")
	configEdit(t, m, "allowTools", `["read_*","*_secret","token_*"]`)
	configAction(t, m, "saveServer")
	configApply(t, w, p.view.SavedRevision, providerconfig.Operation{Op: "put_mcp_server", ServerID: "docs", Fields: providerconfig.Fields{
		"args": []string{"--api-key-env", "TEAM_KEY", "--name", "room one", ""}, "env": providerconfig.Fields{"TOKEN": "{env:TEAM_TOKEN}"},
		"allow_tools": []string{"read_*", "*_secret", "token_*"}}})
}

func TestCoreConnectSavedPrivateACPArguments(t *testing.T) {
	for _, replacement := range []string{"", "[]", `["--api-key-env","TEAM_KEY"]`} {
		t.Run("replace="+replacement, func(t *testing.T) {
			w := toolsTerminal(t)
			m, v := w.coreModel, connectFixtureView("editable", "a")
			mediaPipe(t, m)
			program := filepath.Join(t.TempDir(), "adapter.exe")
			v.Main = "bridge/chat"
			v.Provider = &providerconfig.ProviderView{ID: "bridge", Driver: "acp", Enabled: true, AuthMode: "local", ACPProfile: "local-command",
				Executable: program, ACPArgs: []string{"--api-key", "sk-SecretCanary123456"}, ModelIDs: []string{"chat"}}
			p := configForm(t, w, v)
			if p.form.args != nil || p.form.original.ACPArgs != nil || p.form.commandChanged() || strings.Contains(m.connectText(), "SecretCanary") ||
				slices.ContainsFunc(p.options(), func(row connectOption) bool {
					return row.action == "inspectACP" || strings.Contains(row.label+row.value, "SecretCanary")
				}) {
				t.Fatal("reopened ACP arguments leaked or were implicitly changed")
			}
			p.prepareQuery("inspectACP", "")
			if p.page != "form" || p.note == "" || p.request.method != "" {
				t.Fatal("inspection offered without reviewable arguments")
			}
			rejectConnectPaste(t, m, "args", `["--api-key","sk-SecretCanary123456"]`)
			rejectConnectPaste(t, m, "args", `["--token","SecretCanary123456"]`)
			fields := providerconfig.Fields{"display_name": "Adapter"}
			if replacement == "" {
				configEdit(t, m, "display", "Adapter")
			} else {
				configEdit(t, m, "args", replacement)
				configAction(t, m, "trust")
				args := []string{}
				if replacement != "[]" {
					args = []string{"--api-key-env", "TEAM_KEY"}
				}
				fields = providerconfig.Fields{"driver": "acp", "acp_profile": "local-command", "auth_mode": "local", "executable": program, "acp_args": args}
			}
			configAction(t, m, "saveOnly")
			if strings.Contains(strings.Join(p.confirmLines(1024, m.ui()), ""), "SecretCanary") {
				t.Fatal("saved ACP arguments exposed during review")
			}
			configApply(t, w, v.SavedRevision, providerconfig.Operation{Op: "put_provider", ProviderID: "bridge", Fields: fields})
		})
	}
}

func TestCoreConnectPrivateFieldsRejectedBeforePlanning(t *testing.T) {
	l := uiLanguage(false)
	for _, raw := range []string{`["\u0073k-SecretCanary123456"]`, `["--token","SecretCanary"]`, `["--api-key=SecretCanary"]`} {
		if args, problem := l.connectReadList(raw, false); problem == "" || args != nil {
			t.Fatal("secret accepted in decoded argument list")
		}
	}
	var refs connectRefs
	if refs.edit("", "Authorization=ghp_SecretCanary", false, l) == "" || refs.edit("TOKEN", "ghp_SecretCanary", true, l) == "" || refs.patch != nil {
		t.Fatal("credential accepted in a reference")
	}
	unsafe := []string{"--token", "SecretCanary"}
	s := connectServer{kind: "stdio", target: "adapter", args: unsafe}
	if fields, problem := s.fields(l); problem == "" || fields != nil {
		t.Fatal("credential in MCP patch")
	}
	s.args, s.refs.patch = nil, providerconfig.Fields{"TOKEN": "{env:ghp_SecretCanary}"}
	if fields, problem := s.fields(l); problem == "" || fields != nil {
		t.Fatal("unsafe environment binding in MCP patch")
	}
	f := newConnectForm(connectACP, nil)
	f.program, f.trusted, f.args = filepath.Join(t.TempDir(), "adapter.exe"), true, unsafe
	if plan, problem := f.plan(connectFixtureView("missing", "a"), nil, "", true); problem == "" || plan.method() != "" {
		t.Fatal("credential in ACP initialization")
	}
}

func TestCoreConnectPrivateProbeReplies(t *testing.T) {
	const key = "ghp_SecretCanary123456"
	for _, result := range []connectObservation{
		{probe: &localipc.MCPProbeReport{Tools: []localipc.MCPProbeTool{{Name: key}}}},
		{acp: &localipc.ACPInspectReport{Options: []localipc.ACPSelectOption{{Category: "model", CurrentValue: key, Values: []localipc.ACPSelectValue{{Value: key}}}}}},
	} {
		p := connectPanel{page: "form"}
		p.showCheck(result)
		if p.note == "" || strings.Contains(p.note, key) || p.report != nil || p.form.remote != nil || p.page == "report" {
			t.Fatal("check echoed a credential or made it selectable")
		}
	}
}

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
