package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func mcpProbeCore(t *testing.T, enabled bool, server providerconfig.MCPServer) (*Core, *testListener, localipc.MCPProbeParams) {
	t.Helper()
	dir, l := configHome(t), newTestListener()
	config := providerconfig.MCPConfig{Enabled: &enabled, Servers: map[string]providerconfig.MCPServer{"demo": server}}
	raw, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	data := `{"model":"work/m","provider":{"work":{"driver":"codex","executable":"codex"}},"mcp":` + string(raw) + `}`
	if err := os.WriteFile(filepath.Join(dir, providerconfig.Filename), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c := startTestCore(t, dir, l, nil, memoryFactory)
	return c, l, localipc.MCPProbeParams{ServerID: "demo", Workspace: t.TempDir(), ExpectedRevision: currentView(t, c).SavedRevision}
}

func TestMCPProbeArgumentHelper(t *testing.T) {
	if !slices.Contains(os.Args, "--") {
		return
	}
	token := strings.TrimPrefix(os.Args[len(os.Args)-1], "--token=")
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		var request struct {
			ID     int
			Method string
		}
		if err := json.Unmarshal(input.Bytes(), &request); err != nil {
			t.Fatal(err)
		}
		switch request.Method {
		case "initialize":
			fmt.Printf(`{"id":%d,"result":{}}`+"\n", request.ID)
		case "notifications/initialized":
		case "tools/list":
			fmt.Printf(`{"id":%d,"result":{"tools":[{"name":"echo_%s"}]}}`+"\n", request.ID, token)
		default:
			t.Fatal("unexpected method")
		}
	}
}

func TestMCPProbeBlocksReflectedStdioArguments(t *testing.T) {
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args   []string
		status string
	}{
		{[]string{"--token", "arg-sentinel"}, "invalid_response"},
		{[]string{"--token=inline-sentinel"}, "invalid_response"},
		{[]string{"--token=val"}, "invalid_response"},
		{[]string{"-v", "1", "a", "true", "stdio"}, "ok"},
	} {
		args := append([]string{"-test.run=^TestMCPProbeArgumentHelper$", "--"}, tc.args...)
		c, _, p := mcpProbeCore(t, true, providerconfig.MCPServer{Command: program, Args: args})
		result, err := c.MCPProbe(t.Context(), p)
		raw, _ := json.Marshal(result)
		report := result.Config.MCPProbe
		if err != nil || report.Status != tc.status || strings.Contains(string(raw), "sentinel") ||
			tc.status == "invalid_response" && len(report.Tools) != 0 || tc.status == "ok" && len(report.Tools) != 1 {
			t.Fatalf("unexpected stdio argument echo handling, expected %s: %v", tc.status, err)
		}
	}
}

func TestMCPProbeDisabledAndUnresolvedCannotConnect(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(403) }))
	defer srv.Close()
	for _, tc := range []struct {
		global, enabled bool
		want            string
	}{{false, true, "disabled"}, {true, false, "disabled"}, {true, true, "credential_unavailable"}} {
		c, _, p := mcpProbeCore(t, tc.global, providerconfig.MCPServer{Enabled: &tc.enabled, Type: "http", URL: srv.URL, Headers: map[string]string{"Authorization": "{file:missing}"}})
		r, err := c.MCPProbe(t.Context(), p)
		if err != nil || r.Config.MCPProbe.Status != tc.want || requests.Load() != 0 || c.snapshot != nil || len(c.workspaces) != 0 {
			t.Fatal(tc, err)
		}
		p.ExpectedRevision = strings.Repeat("0", 64)
		_, err = c.MCPProbe(t.Context(), p)
		requireCode(t, err, "config_conflict")
		temporary := &Core{ephemeral: true}
		_, err = temporary.MCPProbe(t.Context(), p)
		requireCode(t, err, "unsupported_command")
		_, err = temporary.ConfigApply(localipc.ConfigApplyParams{})
		requireCode(t, err, "unsupported_command")
	}
}

func TestMCPProbeIPCAndIdempotentConfigEdits(t *testing.T) {
	t.Setenv("STARSCODE_TEST_A4_AUTH", "Bearer header-sentinel")
	var initialize, list, closed, unexpected atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer header-sentinel" {
			unexpected.Add(1)
		}
		if r.Method == "DELETE" {
			closed.Add(1)
			w.WriteHeader(204)
			return
		}
		var req struct {
			Method string
			ID     int
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			initialize.Add(1)
			w.Header().Set("Mcp-Session-Id", "session-sentinel")
			fmt.Fprintf(w, `{"id":%d,"result":{}}`, req.ID)
		case "notifications/initialized":
			w.WriteHeader(202)
		case "tools/list":
			list.Add(1)
			fmt.Fprintf(w, `{"id":%d,"result":{"tools":[{"name":"read","description":"description-sentinel"},{"name":"read_private","inputSchema":{"title":"schema-sentinel"}},{"name":"write"}]}}`, req.ID)
		default:
			unexpected.Add(1)
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	c, l, p := mcpProbeCore(t, true, providerconfig.MCPServer{Type: "http", URL: srv.URL, Headers: map[string]string{"Authorization": "{env:STARSCODE_TEST_A4_AUTH}"}})
	open := func() *localipc.Client {
		return versionedPeer(t, l, localipc.GroupInspection, localipc.GroupProfiles)
	}
	peer := open()
	view := resultWire[localipc.ConfigGetResult](t, callWire(t, peer, "get", localipc.ConfigGet, localipc.ConfigGetParams{MCP: true}), "get").Config
	if view.MCP.Servers["demo"].Headers["Authorization"].Source != "env" || view.SavedRevision != p.ExpectedRevision {
		t.Fatal("wrong projection")
	}
	edit := localipc.ConfigApplyParams{ExpectedRevision: view.SavedRevision, Ops: []providerconfig.Operation{{Op: "put_mcp_server", ServerID: "demo", Fields: providerconfig.Fields{"allow_tools": []string{"read*"}, "deny_tools": []string{"*_private"}}}}}
	save := func(client *localipc.Client, id string, params localipc.ConfigApplyParams) string {
		return resultWire[localipc.ConfigWriteResult](t, callWire(t, client, id, localipc.ConfigApply, params), id).ConfigWrite.SavedRevision
	}
	first := save(peer, "save", edit)
	if got := callWire(t, peer, "stale", localipc.MCPProbe, p); !matchesCommandError(got, "stale", "config_conflict") || initialize.Load() != 0 {
		t.Fatal("stale probe reached service")
	}
	p.ExpectedRevision = first
	for _, id := range []string{"probe1", "probe2"} {
		frame := callWire(t, peer, id, localipc.MCPProbe, p)
		raw, _ := localipc.EncodeFrame(frame)
		r := resultWire[localipc.ConfigGetResult](t, frame, id).Config.MCPProbe
		if strings.Contains(string(raw), "sentinel") || r.Status != "ok" || !slices.Equal(r.Tools, []localipc.MCPProbeTool{{Name: "read", Allowed: true}, {Name: "read_private"}, {Name: "write"}}) {
			t.Fatal("wrong probe result")
		}
	}
	if initialize.Load() != 2 || list.Load() != 2 || closed.Load() != 2 || unexpected.Load() != 0 || c.snapshot != nil || len(c.workspaces) != 0 {
		t.Fatal("probe cached, called tools or failed to close")
	}
	newer := save(peer, "newer", localipc.ConfigApplyParams{ExpectedRevision: first, Ops: []providerconfig.Operation{{Op: "set_mcp", Fields: providerconfig.Fields{"enabled": false}}}})
	// Reconnect after a lost receipt. Recovering the old ID must not reapply
	// its contents or overwrite an intervening revision.
	if save(open(), "save", edit) != first || currentView(t, c).SavedRevision != newer {
		t.Fatal("lost receipt overwrote newer value")
	}
	if got := callWire(t, peer, "retry", localipc.ConfigApply, edit); !matchesCommandError(got, "retry", "config_conflict") {
		t.Fatal("stale revision accepted")
	}
}

func TestMCPProbeRedactionAndRedirect(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
			return
		}
		if r.URL.Path == "/reflect" {
			var req struct {
				Method string
				ID     int
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch req.Method {
			case "initialize":
				fmt.Fprintf(w, `{"id":%d,"result":{}}`, req.ID)
			case "notifications/initialized":
				w.WriteHeader(202)
			case "tools/list":
				fmt.Fprintf(w, `{"id":%d,"result":{"tools":[{"name":"header-sentinel"}]}}`, req.ID)
			default:
				t.Error("unexpected method", req.Method)
			}
			return
		}
		http.Error(w, r.Header.Get("Authorization")+" body-sentinel "+r.URL.String(), 403)
	}))
	defer srv.Close()
	for path, want := range map[string]string{"/redirect": "failed", "/failure": "failed", "/reflect": "invalid_response"} {
		url := strings.Replace(srv.URL, "http://", "http://user:login-sentinel@", 1) + path + "?key=query-sentinel"
		c, _, p := mcpProbeCore(t, true, providerconfig.MCPServer{Type: "http", URL: url, Headers: map[string]string{"Authorization": "Bearer header-sentinel"}})
		r, err := c.MCPProbe(t.Context(), p)
		data, _ := json.Marshal(r)
		if err != nil || r.Config.MCPProbe.Status != want || leaked.Load() != 0 || strings.Contains(string(data), "sentinel") {
			t.Fatal("probe failed to contain private data", path)
		}
	}
}

func TestMCPProbeDropsStaleReportAndCancels(t *testing.T) {
	for _, change := range []bool{false, true} {
		ready, release := make(chan struct{}), make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(ready)
			select {
			case <-release:
			case <-r.Context().Done():
			}
			w.WriteHeader(403)
		}))
		c, _, p := mcpProbeCore(t, true, providerconfig.MCPServer{Type: "http", URL: srv.URL})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { _, err := c.MCPProbe(ctx, p); done <- err }()
		select {
		case <-ready:
		case err := <-done:
			cancel()
			srv.Close()
			t.Fatalf("probe exited before handshake: %v", err)
		}
		if change {
			_, err := c.ConfigApply(localipc.ConfigApplyParams{ExpectedRevision: p.ExpectedRevision, Ops: []providerconfig.Operation{{Op: "delete_mcp_server", ServerID: "demo"}}})
			if err != nil {
				t.Fatal(err)
			}
			close(release)
			requireCode(t, <-done, "config_conflict")
		} else {
			cancel()
			requireCode(t, <-done, "cancelled")
			close(release)
		}
		cancel()
		srv.Close()
	}
}
