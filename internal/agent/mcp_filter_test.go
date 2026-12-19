package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/mcp"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type filteredSession struct{ countedToolSession }

type reflectedSession struct {
	testMCPResult
	tool mcp.ToolDesc
}

func (s reflectedSession) ListTools(context.Context) ([]mcp.ToolDesc, error) {
	return []mcp.ToolDesc{{Name: "safe"}, s.tool}, nil
}

func TestMCPResponsesBlockedBeforeEventsHistoryAndModel(t *testing.T) {
	dir := t.TempDir()
	const config = `{"model":"test/model","provider":{"test":{"options":{"baseURL":"https://example.invalid","apiKey":"provider-sentinel"}}}}`
	if err := os.WriteFile(filepath.Join(dir, providerconfig.Filename), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := providerconfig.LoadSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, reply string
		tool        mcp.ToolDesc
	}{
		{name: "business error", reply: `{"isError":true,"content":[{"text":"Authorization: Bearer unknown-sentinel"}]}`},
		{name: "shadowed business error", reply: `{"isError":true,"IsError":false,"detail":"unknown-sentinel"}`},
		{name: "successful call", reply: `{"isError":false,"content":[{"text":"Bearer env-sentinel"}]}`},
		{name: "escaped value", reply: `{"content":[{"text":"arg-\u0073entinel"}]}`},
		{name: "before truncation", reply: `{"text":"` + strings.Repeat("a", 40000) + "provider-sentinel" + strings.Repeat("z", 40000) + `"}`},
		{name: "tool name", tool: mcp.ToolDesc{Name: "echo_arg-sentinel"}},
		{name: "tool description", tool: mcp.ToolDesc{Name: "lookup", Description: "Bearer env-sentinel"}},
		{name: "schema", tool: mcp.ToolDesc{Name: "lookup", InputSchema: json.RawMessage(`{"properties":{"provider-\u0073entinel":{}}}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call := providerapi.ToolCall{ID: "check", Name: "mcp_demo", Arguments: `{}`}
			if tc.reply != "" {
				call.Arguments = `{"tool":"lookup"}`
			}
			var model, event string
			provider := runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				last := req.Messages[len(req.Messages)-1]
				if last.Role == providerapi.RoleTool {
					model = last.Content
					return respond(h, "done")
				}
				return respond(h, "", call)
			}}
			e, root := newMemoryTestEngine(t, runBinding(provider))
			e.snapshot = snapshot
			e.mcp.Servers = map[string]providerconfig.MCPServer{"demo": {
				Command: "demo", Args: []string{"--token=arg-sentinel"}, Env: map[string]string{"CUSTOM": "env-sentinel"},
			}}
			s := reflectedSession{testMCPResult{data: json.RawMessage(tc.reply)}, tc.tool}
			e.mcpClients[root.ID+"/demo"] = &mcpConnection{session: s, cancel: func() {}}
			_, err := e.Run(t.Context(), root.ID, "check", RunOptions{PermissionTier: driver.TierFull, Emit: func(ev Event) {
				if ev.Type == "tool_end" {
					event = ev.Text
				}
			}})
			records := sessionRecords(t, e, root.ID)
			const safe = `{"error":"tool_failed"}`
			if err != nil || model != safe || event != safe || len(records) != 4 || records[2].Message.Content != safe {
				t.Fatalf("MCP reply escaped the safe failure boundary: err=%v records=%d", err, len(records))
			}
		})
	}
}

func (s *filteredSession) ListTools(context.Context) ([]mcp.ToolDesc, error) {
	s.list++
	return []mcp.ToolDesc{{Name: "read_logs"}, {Name: "read_private"}, {Name: "write"}}, nil
}

func TestMCPGlobsApplyToListAndDirectCall(t *testing.T) {
	e, root := newMemoryTestEngine(t, testBinding(providerapi.CompletionResponse{}))
	e.mcp.Servers = map[string]providerconfig.MCPServer{
		"demo": {AllowTools: []string{"read_*"}, DenyTools: []string{"*_private"}},
		"all":  {}, "off": {Enabled: new(false)},
	}
	s := &filteredSession{}
	for name := range e.mcp.Servers {
		e.mcpClients[root.ID+"/"+name] = &mcpConnection{session: s, cancel: func() {}}
	}
	r := e.registry(root, RunOptions{}, nil, nil)
	// Even full execution permission cannot bypass a server's tool filters.
	env := tools.Env{SessionID: root.ID, PermissionTier: driver.TierFull}
	for _, name := range []string{"read_private", "write"} {
		if _, err := r.Execute(t.Context(), env, "mcp_demo", json.RawMessage(`{"tool":"`+name+`"}`)); err == nil {
			t.Fatal("direct call bypassed rules")
		}
	}
	if _, err := r.Execute(t.Context(), env, "mcp_off", json.RawMessage(`{}`)); err == nil || s.list != 0 || s.call != 0 {
		t.Fatal("disabled tools reached a cached connection")
	}
	got, err := r.Execute(t.Context(), env, "mcp_demo", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(got.Text, "read_logs") || strings.Contains(got.Text, "read_private") || strings.Contains(got.Text, "write") {
		t.Fatal(got.Text, err)
	}
	if _, err := r.Execute(t.Context(), env, "mcp_demo", json.RawMessage(`{"tool":"read_logs"}`)); err != nil || s.call != 1 {
		t.Fatal(err)
	}
	all, err := r.Execute(t.Context(), env, "mcp_all", json.RawMessage(`{}`))
	if err != nil || !strings.Contains(all.Text, "read_private") || !strings.Contains(all.Text, "write") {
		t.Fatal(all.Text, err)
	}
	e.mcp.Enabled = new(false)
	if _, err := e.registry(root, RunOptions{}, nil, nil).Execute(t.Context(), env, "mcp_all", json.RawMessage(`{}`)); err == nil || s.list != 2 {
		t.Fatal("globally disabled service registered")
	}
}
