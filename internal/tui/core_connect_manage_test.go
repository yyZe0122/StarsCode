package tui

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func configAction(t *testing.T, m *coreModel, action string) tea.Cmd {
	t.Helper()
	connectFocus(t, m, action)
	return tuiPress(m, tea.KeyEnter)
}

func configEdit(t *testing.T, m *coreModel, action, value string) {
	t.Helper()
	configAction(t, m, action)
	tuiSelectionCtrl(m, 'u')
	m.Update(tea.PasteMsg{Content: value})
	tuiPress(m, tea.KeyEnter)
	if p := m.connect.panel; p.edit != "" {
		t.Fatalf("editing %s: %s", action, p.note)
	}
}

func configManage(t *testing.T, w *tuiSelectionWire, v localipc.ConfigView, items ...localipc.CatalogItem) *connectPanel {
	t.Helper()
	done := runConnectCmd(t, tuiSelectionSlash(w.coreModel, "/model manage"))
	v.Provider, v.Model, v.Roles, v.MCP = nil, nil, nil, nil
	connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
	configCatalog(t, w, "saved", items...)
	finishConnectCmd(t, w, done)
	return w.connect.panel
}

func configHTTP() localipc.ConfigView {
	v := connectFixtureView("editable", "a")
	v.Main = "desk/chat"
	v.Provider = &providerconfig.ProviderView{ID: "desk", Enabled: true, Protocol: providerconfig.ProtocolOpenAIResponses,
		Options: &providerconfig.OptionsView{BaseURL: "https://example.invalid/v1"}}
	return v
}

func configForm(t *testing.T, w *tuiSelectionWire, v localipc.ConfigView) *connectPanel {
	t.Helper()
	item := configModel(v.Main)
	if v.Provider.Driver != "" {
		item.Driver = v.Provider.Driver
	}
	p := configManage(t, w, v, item)
	done := runConnectCmd(t, configAction(t, w.coreModel, "instance"))
	req := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
	finishConnectCmd(t, w, done)
	if req.Params != (localipc.ConfigGetParams{ProviderID: v.Provider.ID}) || p.page != "form" {
		t.Fatal("did not load the selected provider", p.note)
	}
	return p
}

// Compare the complete patch on the wire, including omitted and explicitly cleared fields.
func configApply(t *testing.T, w *tuiSelectionWire, revision string, ops ...providerconfig.Operation) {
	t.Helper()
	m := w.coreModel
	input, selection := m.input.Value(), m.selections[m.draftKey]
	p := m.connect.panel
	if p == nil || p.page != "review" || p.armed || m.connect.pending != nil {
		t.Fatalf("missing unarmed review: %s", m.View().Content)
	}
	done := runConnectCmd(t, workbenchConfirm(t, m))
	if m.connect.pending == nil || tuiPress(m, tea.KeyEnter) != nil {
		t.Fatal("configuration submission did not lock")
	}
	req := connectReply(t, w, localipc.ConfigApply, connectReceipt(strings.Repeat("b", 64)))
	got, err := json.Marshal(req.Params)
	want, errWant := json.Marshal(localipc.ConfigApplyParams{ExpectedRevision: revision, Ops: ops})
	if err != nil || errWant != nil || !bytes.Equal(got, want) {
		t.Fatalf("wrong configuration patch: %s, want %s", got, want)
	}
	finishConnectCmd(t, w, done)
	if p.page != "stop" || m.connect.pending != nil || m.input.Value() != input || m.selections[m.draftKey] != selection || w.starts.Load() != 0 {
		t.Fatal("management write altered the conversation or remained locked", p.note)
	}
}

func TestWorkbenchConfigSaveOnly(t *testing.T) {
	w := configWire(t)
	m, v := w.coreModel, configHTTP()
	p := configForm(t, w, v)
	m.input.SetValue("keep me")
	m.saveSelection("", coreTurnSelection{model: modelRef(configModel("other/chat")).target()})
	connectEnter(t, m, "display", "研发")
	configAction(t, m, "enabled")
	configAction(t, m, "review")
	if p.page != "form" || p.note == "" {
		t.Fatal("disabled connection selectable for a new turn")
	}
	configAction(t, m, "saveOnly")
	review := strings.Join(p.confirmLines(512, m.ui()), "\n")
	if !strings.Contains(review, "研发") || !strings.Contains(review, v.Provider.ID) || !strings.Contains(review, "停用") {
		t.Fatalf("changes missing from review: %s", review)
	}
	workbenchNarrow(t, m)
	tuiPress(m, tea.KeyRight)
	tuiPress(m, tea.KeyEscape)
	if p.page != "form" || p.armed || m.connect.pending != nil {
		t.Fatal("escaping review submitted the edit or retained confirmation")
	}
	configAction(t, m, "saveOnly")
	configApply(t, w, v.SavedRevision, providerconfig.Operation{Op: "put_provider", ProviderID: "desk", Fields: providerconfig.Fields{"display_name": "研发", "enabled": false}})
}

func TestWorkbenchConfigDeleteAndRebind(t *testing.T) {
	for _, kind := range []string{"provider", "model"} {
		t.Run(kind, func(t *testing.T) {
			w := configWire(t)
			m, v := w.coreModel, configHTTP()
			v.Models = map[string]string{"subagent": "desk/chat", "web": "desk/desk/chat", "compact": "other/keep", "image": "desk/draw"}
			disabled := configModel("disabled/chat")
			disabled.Enabled = false
			p := configManage(t, w, v, configModel(v.Main), configModel("desk/desk/chat"), configModel("desk/draw"), configModel("other/keep"), disabled)
			done := runConnectCmd(t, configAction(t, m, "instance"))
			connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
			// The bound short key is only an alias for the prefixed declaration.
			lookup := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
			finishConnectCmd(t, w, done)
			if lookup.Params != (localipc.ConfigGetParams{ProviderID: "desk", ModelKey: "chat"}) {
				t.Fatal("ambiguous key was not resolved before deletion")
			}
			remove := providerconfig.Operation{Op: "delete_provider", ProviderID: "desk"}
			slots := []string{"main", "subagent", "web"}
			if kind == "provider" {
				configAction(t, m, "removeProvider")
				slots = slices.Insert(slots, 1, "image")
			} else {
				connectFocus(t, m, "model")
				done = runConnectCmd(t, tuiPress(m, tea.KeyF2))
				v.Model = &providerconfig.Model{}
				detail := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
				finishConnectCmd(t, w, done)
				if detail.Params != (localipc.ConfigGetParams{ProviderID: "desk", ModelKey: "desk/chat"}) {
					t.Fatal("model editor targeted the alias")
				}
				configAction(t, m, "removeModel")
				remove.Op, remove.ModelKey = "delete_model", "desk/chat"
			}
			if !slices.Equal(p.remove.slots, slots) {
				t.Fatalf("affected bindings %v, want %v", p.remove.slots, slots)
			}
			for _, bad := range []string{"", "desk/chat", "desk/desk/chat", "disabled/chat"} {
				if p.canReplace("main", bad) {
					t.Fatalf("invalid replacement accepted: %q", bad)
				}
			}
			connectEnter(t, m, "replacement", "other/keep")
			configAction(t, m, "delete")
			if p.page != "remove" || p.note == "" || m.connect.pending != nil {
				t.Fatal("partial reassignment advanced to deletion")
			}
			var ops []providerconfig.Operation
			connectFocus(t, m, "replacement")
			for _, slot := range slots {
				ref := ""
				if slot == "main" {
					ref = "other/keep"
				} else {
					tuiPress(m, tea.KeyDown)
					tuiPress(m, tea.KeyRight) // Explicitly clear the optional binding.
				}
				ops = append(ops, providerconfig.Operation{Op: "set_binding", Slot: slot, Ref: new(ref)})
			}
			configAction(t, m, "delete")
			configApply(t, w, v.SavedRevision, append(ops, remove)...)
		})
	}
}

func TestWorkbenchConfigSavedTargetDropsCredentials(t *testing.T) {
	w := configWire(t)
	m, v := w.coreModel, configHTTP()
	v.Provider.Options.APIKey = providerconfig.CredentialView{Source: "env", Key: "PREVIOUS_KEY"}
	v.Provider.Options.Headers = map[string]providerconfig.CredentialView{
		"X-First": {Source: "literal"}, "X-Second": {Source: "env", Key: "PREVIOUS_HEADER"}}
	p := configForm(t, w, v)
	connectEnter(t, m, "newRef", "X-Draft=DRAFT_HEADER")
	connectFocus(t, m, "auth")
	tuiPress(m, tea.KeyRight)
	connectEnter(t, m, "password", connectFixtureKey)
	connectEnter(t, m, "path", "/new")
	configAction(t, m, "saveOnly")
	if p.page != "form" || p.note == "" || p.password.text != "" || p.form.env != "" || p.form.auth != "choose" {
		t.Fatal("changing the request path kept earlier authorization")
	}
	configAction(t, m, "credential")
	if p.page != "form" || p.note == "" {
		t.Fatal("changed recipient could edit the former local credential")
	}
	connectFocus(t, m, "auth")
	tuiPress(m, tea.KeyLeft)
	connectEnter(t, m, "newRef", "X-New=NEW_HEADER")
	configAction(t, m, "saveOnly")
	configApply(t, w, v.SavedRevision, providerconfig.Operation{Op: "put_provider", ProviderID: "desk", Fields: providerconfig.Fields{
		"options": providerconfig.Fields{"completionPath": "/new", "apiKey": "", "headers": providerconfig.Fields{"X-First": "", "X-Second": "", "X-New": "{env:NEW_HEADER}"}}}})
}

func TestWorkbenchConfigHeaderCredential(t *testing.T) {
	for _, action := range []string{"setKey", "deleteKey"} {
		t.Run(action, func(t *testing.T) {
			w := configWire(t)
			m, v := w.coreModel, configHTTP()
			v.Provider.Options.Headers = map[string]providerconfig.CredentialView{"X-Local": {Source: "env", Key: "LOCAL_HEADER", LocalSet: true}}
			p := configForm(t, w, v)
			configAction(t, m, "credential")
			target := providerconfig.CredentialTarget{ProviderID: "desk", Field: "headers", Header: "X-Local"}
			method := localipc.CredentialDelete
			var want any = localipc.CredentialDeleteParams{ExpectedRevision: v.SavedRevision, Target: target, Key: "LOCAL_HEADER"}
			if action == "setKey" {
				connectEnter(t, m, "password", connectFixtureKey)
				method = localipc.CredentialSet
				want = localipc.CredentialSetParams{ExpectedRevision: v.SavedRevision, Target: target, Key: "LOCAL_HEADER", Value: connectFixtureKey}
			}
			configAction(t, m, action)
			if p.page != "review" || !strings.Contains(m.connectText(), "X-Local") || strings.Contains(m.View().Content, connectFixtureKey) {
				t.Fatal("missing target or exposed value on credential review")
			}
			done := runConnectCmd(t, workbenchConfirm(t, m))
			req := connectReply(t, w, method, connectReceipt(strings.Repeat("b", 64)))
			if req.Params != want || p.password.text != "" {
				t.Fatal("wrong credential target or retained plaintext")
			}
			finishConnectCmd(t, w, done)
			if m.connect.pending != nil || p.page != "stop" {
				t.Fatal("credential write not settled")
			}
		})
	}
}

func TestWorkbenchConfigHTTPAdvanced(t *testing.T) {
	for _, tc := range []struct {
		lang                  promptlang.Language
		temperature, protocol string
	}{
		{promptlang.ZH, "温度", "协议"},
		{promptlang.EN, "Temperature", "protocol"},
	} {
		t.Run(string(tc.lang), func(t *testing.T) {
			w := configWire(t)
			m, v := w.coreModel, configHTTP()
			m.preferences.UI = tc.lang
			p := configForm(t, w, v)
			done := runConnectCmd(t, configAction(t, m, "advanced"))
			v.Model = &providerconfig.Model{}
			connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
			finishConnectCmd(t, w, done)
			connectEnter(t, m, "temperature", "NaN")
			if p.edit != "temperature" || !strings.Contains(p.note, tc.temperature) || !strings.Contains(m.connectText(), p.note) || len(p.model.patch) != 0 {
				t.Fatal("invalid temperature changed the model or showed the wrong language", p.note)
			}
			tuiPress(m, tea.KeyEscape)
			configEdit(t, m, "temperature", "0")
			configEdit(t, m, "wireID", "vendor/new")
			configEdit(t, m, "name", "Review")
			configEdit(t, m, "contextWindow", "32768")
			configEdit(t, m, "maxTokens", "2048")
			configEdit(t, m, "reasoningEffort", "high")
			configAction(t, m, "imageOutput")
			configAction(t, m, "videoInput")
			configAction(t, m, "saveModel")
			if p.page != "advanced" || !strings.Contains(p.note, tc.protocol) || !strings.Contains(m.connectText(), p.note) {
				t.Fatal("unsupported Responses video input was accepted", p.note)
			}
			configAction(t, m, "videoInput")
			configAction(t, m, "saveModel")
			configApply(t, w, v.SavedRevision, providerconfig.Operation{Op: "put_model", ProviderID: "desk", ModelKey: "chat", Fields: providerconfig.Fields{
				"temperature": 0, "id": "vendor/new", "name": "Review", "contextWindow": 32768, "maxTokens": 2048, "reasoningEffort": "high", "imageOutput": true, "videoInput": false}})
		})
	}
}

func TestWorkbenchConfigRegisterRole(t *testing.T) {
	w := configWire(t)
	m, v := w.coreModel, configHTTP()
	p := configManage(t, w, v, configModel(v.Main))
	m.saveSelection("", coreTurnSelection{role: new("general")})
	done := runConnectCmd(t, configAction(t, m, "roles"))
	v.Provider, v.Roles = nil, []string{"reviewer"}
	req := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
	finishConnectCmd(t, w, done)
	if req.Params != (localipc.ConfigGetParams{Roles: true}) {
		t.Fatal("role list was not requested separately")
	}
	for _, role := range []string{"general", "explore", "web", "reviewer"} {
		configEdit(t, m, "role", role)
		configAction(t, m, "addRole")
		if p.page != "roles" || p.note == "" {
			t.Fatal("reserved or duplicate role reached review", role)
		}
	}
	configEdit(t, m, "role", "代码审阅")
	configAction(t, m, "addRole")
	configApply(t, w, v.SavedRevision, providerconfig.Operation{Op: "add_role", Role: "代码审阅"})
}

func TestWorkbenchConfigGenericACPTrust(t *testing.T) {
	w := openConnectWire(t, "acp")
	m, p := w.coreModel, w.connect.panel
	program := filepath.Join(t.TempDir(), "adapter.exe")
	connectEnter(t, m, "program", program)
	configAction(t, m, "trust")
	configEdit(t, m, "args", "[\"--adapter\",\"room one\"]")
	configAction(t, m, "review")
	if p.page != "form" || p.form.trusted || !strings.Contains(p.note, "信任") {
		t.Fatal("trust survived an argument change")
	}
	configAction(t, m, "trust")
	done := confirmConnect(t, m)
	req := tuiRequest(t, w.peer, localipc.ConfigInit)
	init := req.Params.(localipc.ConfigInitParams)
	f := init.Provider.Fields
	if init.Main != "acp/@default" || f["driver"] != "acp" || f["acp_profile"] != "local-command" || f["executable"] != program || f["auth_mode"] != "local" ||
		!reflect.DeepEqual(f["acp_args"], []any{"--adapter", "room one"}) {
		t.Fatal("wrong ACP program, profile, argument order or default model")
	}
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeConfigConflict})
	finishConnectCmd(t, w, done)
}
