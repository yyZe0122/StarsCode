package providerconfig

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const mcpConfigBase = `{"model":"work/m","provider":{"work":{"driver":"codex","executable":"codex"}},"mcp":`

func TestMCPDisabledSkipsAllCredentialReadsAndRejectsBadRules(t *testing.T) {
	dir := managedHome(t)
	for _, config := range []string{
		`{"enabled":false,"servers":{"s":{"command":"missing","env":{"TOKEN":"{file:missing}"}}}}`,
		`{"servers":{"s":{"enabled":false,"url":"https://example.invalid","headers":{"Authorization":"{file:missing}"}}}}`,
	} {
		managedFile(t, dir, Filename, mcpConfigBase+config+"}")
		in := managedInputs(t, dir)
		s, err := in.Snapshot()
		if err != nil || len(s.references) != 0 || len(s.MCP.Servers) != 0 {
			t.Fatalf("disabled service resolved references: %v", err)
		}
		if _, _, err = in.MCPProbeTarget("s"); !errors.Is(err, ErrInstanceDisabled) {
			t.Fatalf("probe: %v", err)
		}
	}
	for _, rules := range []string{`"deny_tools":["read*["]`, `"allow_tools":[""]`, `"deny_tools":[null]`, `"allow_tools":null`, `"Enabled":true`, `"allow_tools":["x"],"Allow_tools":[]`} {
		managedFile(t, dir, Filename, mcpConfigBase+`{"enabled":false,"servers":{"s":{"command":"missing",`+rules+`}}}}`)
		if _, err := managedInputs(t, dir).Snapshot(); err == nil {
			t.Fatalf("accepted malformed rules %s", rules)
		}
	}
	managedFile(t, dir, Filename, mcpConfigBase+`{"servers":{"s":{"command":"missing","env":{"TOKEN":"{file:missing}"}}}}}`)
	in := managedInputs(t, dir)
	s, err := in.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	server := s.MCP.Servers["s"]
	if server.CredentialError == nil || server.Env != nil || server.Headers != nil {
		t.Fatal("unresolved transport was exposed or credential error lost")
	}
	if _, _, err := in.MCPProbeTarget("s"); !errors.Is(err, ErrCredential) {
		t.Fatalf("probe did not reject missing credentials: %v", err)
	}
}

func TestMCPProbeCredentialsInToolNames(t *testing.T) {
	s := MCPServer{Env: map[string]string{"CUSTOM": "env-sentinel", "DEBUG": "1"},
		Headers: map[string]string{"Authorization": "Bearer header-sentinel"},
		URL:     "https://user:password-sentinel@host.invalid/?token=query-sentinel"}
	for _, value := range []string{"env-sentinel", "header-sentinel", "password-sentinel", "query-sentinel"} {
		if !s.ContainsCredential("reflected_" + value) {
			t.Fatal("missed reflected credential")
		}
	}
	if s.ContainsCredential("read_v1") {
		t.Fatal("ordinary process setting blocked a tool name")
	}
}

func TestMCPAtomicEditsMaskAndRebind(t *testing.T) {
	dir := managedHome(t)
	managedFile(t, dir, Filename, mcpConfigBase+`{"servers":{
		"s":{"type":"sse","url":"https://user:sentinel@host.invalid/a?key=sentinel","headers":{"Authorization":"literal-sentinel","X-Key":"{file:path-sentinel}"}},
		"p":{"command":"stdio","args":["arg-sentinel"],"env":{"TOKEN":"{env:MCP_TEST_KEY}"}}}}}`)
	in := managedInputs(t, dir)
	if in.Inspect("", "").MCP != nil {
		t.Fatal("unrequested MCP fields")
	}
	v := in.InspectMCP()
	raw, _ := json.Marshal(v)
	if v.State != "editable" || !v.MCP.Enabled || !v.MCP.Servers["s"].Enabled || !v.MCP.Servers["s"].URLRedacted ||
		v.MCP.Servers["p"].Env["TOKEN"].Key != "MCP_TEST_KEY" || !v.MCP.Servers["p"].ArgsSet || strings.Contains(string(raw), "sentinel") {
		t.Fatal("unsafe or incomplete credential projection")
	}
	put := func(fields Fields) Operation { return Operation{Op: "put_mcp_server", ServerID: "s", Fields: fields} }
	disable := Operation{Op: "set_mcp", Fields: Fields{"enabled": false}}
	for _, fields := range []Fields{
		{"url": "https://host.invalid/b"}, {"url": "https://other.invalid/a"}, {"url": "https://other.invalid/?token=sentinel", "headers": Fields{}},
		{"URL": "https://other.invalid/a"}, {"headers": Fields{"Auth": "literal"}}, {"headers": Fields{"Auth": "{file:secret}"}},
		{"deny_tools": []string{"["}}, {"allow_tools": []any{nil}}, {"enabled": nil},
	} {
		if _, err := in.Apply([]Operation{disable, put(fields)}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unsafe edit: %v", err)
		}
		if !managedInputs(t, dir).InspectMCP().MCP.Enabled {
			t.Fatal("partial publication")
		}
	}
	in, err := in.Apply([]Operation{put(Fields{"allow_tools": []string{"read*"}, "deny_tools": []string{"*private"}, "enabled": false})})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"literal-sentinel", "arg-sentinel", "path-sentinel", "key=sentinel"} {
		if !strings.Contains(string(in.config), s) {
			t.Fatal("sparse edit overwrote secret")
		}
	}
	in, err = in.Apply([]Operation{put(Fields{"url": "https://other.invalid/a", "headers": Fields{"X-Token": "{env:MCP_TEST_KEY}"}}),
		{Op: "delete_mcp_server", ServerID: "p"}, {Op: "put_mcp_server", ServerID: "new", Fields: Fields{"type": "stdio", "command": "local", "env": Fields{"KEY": "{env:MCP_TEST_KEY}"}}}})
	if err != nil {
		t.Fatal(err)
	}
	v = in.InspectMCP()
	if len(v.MCP.Servers) != 2 || len(v.MCP.Servers["s"].Headers) != 1 || v.MCP.Servers["s"].Enabled || strings.Contains(string(in.config), "sentinel") {
		t.Fatal("changed recipient inherited old credentials")
	}
	in, err = in.Apply([]Operation{put(Fields{"url": "https://other.invalid/b", "headers": Fields{}}), disable})
	if err != nil || in.InspectMCP().MCP.Enabled || len(in.InspectMCP().MCP.Servers["s"].Headers) != 0 {
		t.Fatal("explicit clear", err)
	}
}

func TestMCPConfigValidate(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		server  MCPServer
		wantErr bool
	}{
		{name: "stdio ok", server: MCPServer{Command: "npx"}, wantErr: false},
		{name: "stdio missing command", server: MCPServer{Type: "stdio"}, wantErr: true},
		{name: "remote ok", server: MCPServer{Type: "remote", URL: "https://example.com/mcp"}, wantErr: false},
		{name: "http ok", server: MCPServer{Type: "http", URL: "http://127.0.0.1:8080/mcp"}, wantErr: false},
		{name: "sse ok", server: MCPServer{Type: "sse", URL: "https://example.com/sse"}, wantErr: false},
		{name: "url infer remote", server: MCPServer{URL: "https://example.com/mcp"}, wantErr: false},
		{name: "remote missing url", server: MCPServer{Type: "remote"}, wantErr: true},
		{name: "bad scheme", server: MCPServer{Type: "http", URL: "ftp://x"}, wantErr: true},
		{name: "relative url", server: MCPServer{Type: "http", URL: "/mcp"}, wantErr: true},
		{name: "unknown type", server: MCPServer{Type: "websocket", URL: "https://x"}, wantErr: true},
		{name: "local alias", server: MCPServer{Type: "local", Command: "uvx"}, wantErr: false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := MCPConfig{Servers: map[string]MCPServer{"s1": tc.server}}
			err := cfg.validate()
			if tc.wantErr && err == nil {
				t.Fatal("want error")
			}
			if !tc.wantErr && err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMCPResolvedType(t *testing.T) {
	t.Parallel()
	typ, err := (MCPServer{Command: "npx"}).ResolvedType()
	if err != nil || typ != MCPTypeStdio {
		t.Fatalf("got %q %v", typ, err)
	}
	typ, err = (MCPServer{URL: "https://x/mcp"}).ResolvedType()
	if err != nil || typ != MCPTypeRemote {
		t.Fatalf("got %q %v", typ, err)
	}
}
