package tui

import (
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func configMCP(t *testing.T, w *tuiSelectionWire, server providerconfig.MCPServerView) *connectPanel {
	t.Helper()
	m, v := w.coreModel, connectFixtureView("editable", "a")
	v.Main = "desk/chat"
	p := configManage(t, w, v, configModel(v.Main))
	done := runConnectCmd(t, configAction(t, m, "mcp"))
	v.MCP = &providerconfig.MCPView{Enabled: true, Servers: map[string]providerconfig.MCPServerView{"docs": server}}
	req := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: v})
	finishConnectCmd(t, w, done)
	if req.Params != (localipc.ConfigGetParams{MCP: true}) || p.page != "mcp" {
		t.Fatal("MCP view not requested separately", p.note)
	}
	tuiPress(m, tea.KeyEnd)
	tuiPress(m, tea.KeyEnter)
	if p.page != "server" || p.server.id != "docs" {
		t.Fatal("saved server not selected")
	}
	return p
}

func TestWorkbenchConfigMCPTargets(t *testing.T) {
	local := providerconfig.MCPServerView{Type: "stdio", Enabled: true, Command: "old-adapter", ArgsSet: true,
		Env: map[string]providerconfig.CredentialView{"TOOL_ENV": {Source: "env", Key: "OLD_NAME"}}}
	remote := providerconfig.MCPServerView{Type: "http", Enabled: true, URL: "https://old.example.invalid/mcp",
		Headers: map[string]providerconfig.CredentialView{"X-Local": {Source: "env", Key: "OLD_HEADER"}}}
	for _, tt := range []struct {
		field, value string
		server       providerconfig.MCPServerView
		want         providerconfig.Fields
	}{
		{"command", "new-adapter", local, providerconfig.Fields{"command": "new-adapter", "args": []string{}, "env": providerconfig.Fields{"TOOL_ENV": ""}}},
		{"serverArgs", "[\"--profile\",\"room one\"]", local, providerconfig.Fields{"args": []string{"--profile", "room one"}, "env": providerconfig.Fields{"TOOL_ENV": ""}}},
		{"serverURL", "https://new.example.invalid/mcp", remote, providerconfig.Fields{"url": "https://new.example.invalid/mcp", "headers": providerconfig.Fields{"X-Local": ""}}},
		{"allowTools", "[\"read_*\",\"list\"]", local, providerconfig.Fields{"allow_tools": []string{"read_*", "list"}}},
	} {
		t.Run(tt.field, func(t *testing.T) {
			w := configWire(t)
			p := configMCP(t, w, tt.server)
			configEdit(t, w.coreModel, tt.field, tt.value)
			configAction(t, w.coreModel, "saveServer")
			configApply(t, w, p.view.SavedRevision, providerconfig.Operation{Op: "put_mcp_server", ServerID: "docs", Fields: tt.want})
		})
	}
}

func configInspect(t *testing.T, w *tuiSelectionWire, peer net.Conn, action, method, target string, want, reply any) {
	t.Helper()
	m, p := w.coreModel, w.connect.panel
	if configAction(t, m, action) != nil || p.page != "query" || p.armed {
		t.Fatal("manual inspection skipped review", p.note)
	}
	review := strings.Join(p.confirmLines(1024, m.ui()), "\n")
	for _, part := range []string{target, m.cfg.Workspace, p.view.SavedRevision, "联网"} {
		if !strings.Contains(review, part) {
			t.Fatalf("review missing %q: %s", part, review)
		}
	}
	done := runConnectCmd(t, workbenchConfirm(t, m))
	mediaHello(t, peer, localipc.GroupCore, localipc.GroupProfiles, localipc.GroupInspection)
	req := tuiRequest(t, peer, method)
	if req.Params != want {
		t.Fatalf("unexpected %s parameters: %+v", method, req.Params)
	}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: reply})
	finishConnectCmd(t, w, done)
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF || p.page != "report" {
		t.Fatal("expected one inspection and a report", err, p.note)
	}
}

func TestWorkbenchConfigMCPProbe(t *testing.T) {
	w := toolsTerminal(t)
	m := w.coreModel
	peer := mediaPipe(t, m)
	server := providerconfig.MCPServerView{Type: "http", Enabled: true, URL: "https://docs.example.invalid/mcp",
		AllowTools: []string{"read_*"}, DenyTools: []string{"*_secret"}}
	p := configMCP(t, w, server)
	blocked := func() {
		t.Helper()
		if configAction(t, m, "probe") != nil || p.page != "server" || p.note == "" {
			t.Fatal("disabled or modified server reached probe confirmation")
		}
	}
	p.view.MCP.Enabled = false
	blocked()
	p.view.MCP.Enabled = true
	configAction(t, m, "serverEnabled")
	blocked()
	configAction(t, m, "serverEnabled")
	configEdit(t, m, "allowTools", "[\"*\"]")
	blocked()
	configEdit(t, m, "allowTools", "[\"read_*\"]")
	configAction(t, m, "probe")
	rev := p.view.SavedRevision
	p.view.SavedRevision = strings.Repeat("b", 64)
	if workbenchConfirm(t, m) != nil || p.page != "server" || p.note == "" {
		t.Fatal("probe used a stale confirmation")
	}
	p.view.SavedRevision = rev
	v := connectFixtureView("editable", "a")
	v.MCPProbe = &localipc.MCPProbeReport{ServerID: "docs", Workspace: m.cfg.Workspace, Status: "ok", Tools: []localipc.MCPProbeTool{
		{Name: "read_notes", Allowed: true}, {Name: "read_secret", Allowed: true}, {Name: "Read_notes", Allowed: true}, {Name: "read_locked", Allowed: false}}}
	configInspect(t, w, peer, "probe", localipc.MCPProbe, server.URL, localipc.MCPProbeParams{ServerID: "docs", ExpectedRevision: rev, Workspace: m.cfg.Workspace}, localipc.ConfigGetResult{Config: v})
	for _, line := range []string{"允许 · read_notes", "禁用 · read_secret", "禁用 · Read_notes", "禁用 · read_locked"} {
		if !slices.Contains(p.report, line) {
			t.Fatalf("expected %q in report %v", line, p.report)
		}
	}
	tuiPress(m, tea.KeyEscape)
	if p.page != "server" {
		t.Fatal("probe report did not return to the selected server")
	}
}

func TestWorkbenchConfigGenericACPInspection(t *testing.T) {
	w := toolsTerminal(t)
	m := w.coreModel
	peer := mediaPipe(t, m)
	v := connectFixtureView("editable", "a")
	v.Main = "bridge/chat"
	program := filepath.Join(t.TempDir(), "adapter.exe")
	v.Provider = &providerconfig.ProviderView{ID: "bridge", Driver: "acp", Enabled: true, AuthMode: "local", ACPProfile: "local-command", Executable: program,
		ACPArgs: []string{"--old"}, ACPMode: "current", ModelIDs: []string{"chat"}}
	p := configForm(t, w, v)
	option := func(id, value string) localipc.ACPSelectOption {
		return localipc.ACPSelectOption{Type: "select", ID: id, Name: id, Category: id, CurrentValue: value, Values: []localipc.ACPSelectValue{{Name: value, Value: value}}}
	}
	reply := localipc.ACPInspectResult{ACPInspect: localipc.ACPInspectReport{ProviderID: "bridge", ExpectedRevision: v.SavedRevision, State: "ok",
		ProtocolVersion: 1, Capabilities: &localipc.ACPCapabilities{Options: true}, Options: []localipc.ACPSelectOption{
			option("model", "chat"), option("mode", "alternate"), option("thought_level", "high")}}}
	want := localipc.ACPInspectParams{ProviderID: "bridge", ExpectedRevision: v.SavedRevision, Workspace: m.cfg.Workspace, TimeoutMS: localipc.DefaultInspectionTimeoutMS}
	configInspect(t, w, peer, "inspectACP", localipc.ACPInspect, "--old", want, reply)
	if !slices.Equal(p.form.modes, []string{"alternate"}) || p.form.mode != "current" || !slices.Equal(p.effortChoices("chat"), []string{"high"}) || len(p.effortChoices("other")) != 0 {
		t.Fatal("inspection applied a mode or offered effort on the wrong model")
	}
	tuiPress(m, tea.KeyEscape)
	configEdit(t, m, "args", "[\"--changed\"]")
	if slices.ContainsFunc(p.options(), func(row connectOption) bool { return row.action == "inspectACP" }) ||
		p.form.mode != "" || len(p.form.modes) != 0 || len(p.effortChoices("chat")) != 0 {
		t.Fatal("unsaved command offered inspection or retained the previous program's capabilities")
	}
	p.prepareQuery("inspectACP", "")
	if p.page != "form" || p.note == "" {
		t.Fatal("unsaved command reached inspection review")
	}
	configAction(t, m, "trust")
	configAction(t, m, "saveOnly")
	configApply(t, w, v.SavedRevision, providerconfig.Operation{Op: "put_provider", ProviderID: "bridge", Fields: providerconfig.Fields{
		"driver": "acp", "acp_profile": "local-command", "auth_mode": "local", "executable": program, "acp_args": []string{"--changed"}, "acp_mode": ""}})
}
