package localipc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type mcpTestHost struct{ configTestHost }

func (h *mcpTestHost) MCPProbe(_ context.Context, p MCPProbeParams) (ConfigGetResult, error) {
	h.calls.Add(1)
	return ConfigGetResult{Config: ConfigView{Inspection: providerconfig.Inspection{State: "editable", Main: "work/m"},
		SavedRevision: p.ExpectedRevision, ActiveFile: new("agent.json"),
		MCPProbe: &MCPProbeReport{ServerID: p.ServerID, Workspace: p.Workspace, Status: "ok", Tools: []MCPProbeTool{}}}}, nil
}

func TestMCPConfigAndProbeRequireNegotiationAndMatchingReply(t *testing.T) {
	h := &mcpTestHost{}
	caps := []string{GroupInspection, GroupProfiles}
	s := testServer(t, h, caps...)
	p := MCPProbeParams{ServerID: "test", ExpectedRevision: strings.Repeat("c", 64), Workspace: t.TempDir()}
	for _, offer := range [][]string{nil, {GroupProfiles}, {GroupInspection}, caps} {
		peer, _ := startPeer(t, s, nil)
		client, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: offer})
		if err != nil {
			t.Fatal(err)
		}
		if len(offer) < len(caps) {
			for method, params := range map[string]any{ConfigGet: &ConfigGetParams{MCP: true}, ConfigApply: &ConfigApplyParams{ExpectedRevision: "rev", Ops: []providerconfig.Operation{{Op: "delete_mcp_server", ServerID: "test"}}}, MCPProbe: &p} {
				if client.Negotiated().Allows(method) {
					continue
				}
				if err := client.Send("a", method, params); err != (Error{RequestID: "a", Code: "unsupported_command"}) {
					t.Fatal(method, err)
				}
				writePeer(t, peer, mustEncode(t, Request{InstanceID: testInstance, RequestID: "a", Method: method, Params: params}))
				mustError(t, readPeer(t, peer), "a", "unsupported_command")
			}
			continue
		}
		sendClient(t, client, "probe", MCPProbe, &p)
		result := mustClientRead(t, client).(Result).Value.(ConfigGetResult)
		if !p.matches(result) || (configGetReply{mcp: true}).matches(result) || h.calls.Load() != 1 || len(s.writes) != 0 {
			t.Fatal("private probe was not isolated")
		}
		result.Config.MCPProbe.Workspace = t.TempDir()
		if p.matches(result) {
			t.Fatal("accepted wrong workspace")
		}
		result.Config.MCPProbe.Workspace = p.Workspace
		result.Config.MCPProbe.Status = "secret response body"
		if p.matches(result) {
			t.Fatal("unbounded error")
		}
	}
	for _, raw := range []string{`{"mcp":false}`, `{"mcp":true,"provider_id":"work"}`, `{"mcp":true,"roles":true}`} {
		if _, err := decodeConfigParams(ConfigGet, json.RawMessage(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	for _, field := range []string{"command", "url", "tool", "arguments", "headers", "env"} {
		data, _ := json.Marshal(map[string]string{"server_id": "test", "expected_revision": p.ExpectedRevision, "workspace": p.Workspace, field: "secret"})
		if _, err := decodeConfigParams(MCPProbe, data); err == nil {
			t.Fatal("accepted override", field)
		}
	}
}
