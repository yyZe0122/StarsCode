package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestNativeReclaimDiagnostics(t *testing.T) {
	exit, timeout := "printf SENSITIVE-output; exit 7", "printf SENSITIVE-command; sleep 10"
	if runtime.GOOS == "windows" {
		exit, timeout = "[Console]::Write('SENSITIVE-output'); exit 7", "[Console]::Write('SENSITIVE-command'); Start-Sleep -Seconds 10"
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req selectionWireRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) < 3 {
			t.Errorf("invalid Native request: %v", err)
			return
		}
		last, prev := req.Messages[len(req.Messages)-1], req.Messages[len(req.Messages)-2]
		switch {
		case last.Content == "SENSITIVE-shell":
			writeSelectionReply(w, "",
				providerapi.ToolCall{ID: "exit", Name: "shell", Arguments: fmt.Sprintf(`{"command":%q}`, exit)},
				providerapi.ToolCall{ID: "timeout", Name: "shell", Arguments: fmt.Sprintf(`{"command":%q,"timeout_seconds":1}`, timeout)})
			return
		case last.Content == "SENSITIVE-stdio":
			writeSelectionReply(w, "",
				providerapi.ToolCall{ID: "fail", Name: "mcp_fixture", Arguments: `{"tool":"SENSITIVE-fail"}`},
				providerapi.ToolCall{ID: "echo", Name: "mcp_fixture", Arguments: `{"tool":"SENSITIVE-echo","arguments":{"text":"SENSITIVE-argument"}}`})
			return
		case last.ToolCallID == "timeout":
			if !strings.Contains(prev.Content, `"exit_code":7`) || !strings.Contains(prev.Content, "SENSITIVE-output") ||
				!strings.Contains(last.Content, `"status":"tool_timeout"`) || !strings.Contains(last.Content, `"cleanup_scope":"tree"`) {
				t.Error("expected a nonzero exit followed by a tool-local timeout with tree cleanup")
			}
		case last.ToolCallID == "echo":
			if prev.Content != `{"error":"tool_failed"}` || !strings.Contains(last.Content, "SENSITIVE-argument") {
				t.Error("expected an RPC error followed by a successful echo on a fresh connection")
			}
		default:
			t.Error("unexpected Native request")
		}
		writeSelectionReply(w, "SENSITIVE-answer")
	}))
	t.Cleanup(provider.Close)

	for _, mode := range []string{"persistent", "ephemeral"} {
		t.Run(mode, func(t *testing.T) {
			dir, work := configHome(t), t.TempDir()
			writeSelectionConfig(t, dir, fmt.Sprintf(`{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
				"options":{"baseURL":%q,"apiKey":"SENSITIVE-key"}}},"chat":{"web":{"enabled":false},"compaction":{"enabled":false}},
				"permissions":{"allow":["shell","mcp(fixture)"]},"mcp":{"servers":{"fixture":{"command":%q,"args":["-test.run=^TestNativeReclaimMCPHelper$","--","SENSITIVE-stdio-arg"]}}}}`, provider.URL, os.Args[0]))
			c, main, dial := openDiagnosticsClient(t, dir, mode == "ephemeral")
			c.factory = openNative
			var wire bytes.Buffer
			logs, _ := subscribeClientLogs(t, main, func(ctx context.Context) (net.Conn, error) {
				conn, err := dial(ctx)
				if err != nil {
					return nil, err
				}
				return rulesRecordingConn{Conn: conn, reader: io.TeeReader(conn, &wire)}, nil
			}, localipc.LogsFilter{}, coreclient.LogCursor{Ephemeral: c.ephemeral})
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var pushed []diagnostics.Entry
			for i, tool := range []string{"shell", "stdio"} {
				run, _, err := main.StartTurn(ctx, localipc.StartTurnParams{Workspace: work, Input: "SENSITIVE-" + tool})
				if err != nil {
					t.Fatal(err)
				}
				for {
					item, err := logs.Next(ctx)
					if err != nil || item.Gap != nil {
						t.Fatalf("incomplete diagnostic stream: %v", err)
					}
					if item.Entry.Operation == diagnostics.TurnFinish {
						break
					}
					if item.Entry.Operation == diagnostics.Reclaim {
						pushed = append(pushed, item.Entry)
					}
				}
				requireStatus(t, c, localipc.RunParams(run), completed)
				if len(pushed) != i+1 {
					t.Fatalf("expected exactly one reclaim during the %s turn, got %d", tool, len(pushed)-i)
				}
			}
			page, err := logs.Query(ctx, localipc.LogsQueryParams{LogsFilter: localipc.LogsFilter{Component: "proctree"}})
			if err != nil || !slices.Equal(page.Entries, pushed) {
				t.Fatalf("reclaim history differs from stream: %v", err)
			}
			checkRedaction := func(data []byte) {
				t.Helper()
				for _, marker := range []string{"SENSITIVE", "shell tool timeout", "TestNativeReclaimMCPHelper"} {
					if bytes.Contains(data, []byte(marker)) {
						t.Fatal("unredacted Native diagnostics")
					}
				}
			}
			checkRedaction(wire.Bytes())

			// Only the healthy replacement MCP connection remains for Engine shutdown.
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			view, err := c.LogsLive(0)
			if err != nil || view.IngressDropped != 0 || view.Floor != 0 {
				t.Fatalf("incomplete diagnostic history: %v", err)
			}
			fields := diagnostics.Fields{InstanceID: c.InstanceID(), Attrs: diagnostics.Attrs{Driver: driver.NativeID, ReclaimScope: proctree.Tree}}
			var got []diagnostics.Entry
			for seq := diagnostics.Sequence(1); seq <= view.Head; seq++ {
				live, err := c.LogsLive(seq)
				if err != nil {
					t.Fatal(err)
				}
				e := live.Entry
				line, err := e.Line()
				if err != nil {
					t.Fatal(err)
				}
				checkRedaction(line)
				if e.Operation == diagnostics.Reclaim {
					if e.Component != "proctree" || e.Result != diagnostics.OK || e.Level != diagnostics.Info || e.Fields != fields {
						t.Fatalf("unexpected Native reclaim at %d", seq)
					}
					got = append(got, e)
				}
			}
			if len(got) != 3 || !slices.Equal(got[:2], pushed) {
				t.Fatalf("expected two live reclaims and one at shutdown, got %d", len(got))
			}
			if !c.ephemeral {
				want := processDiagnostic{diagnostics.Reclaim, diagnostics.OK, proctree.Tree, driver.NativeID}
				requireProcessDiagnostics(t, c, want, want, want)
			}
		})
	}
}

func TestNativeReclaimObserverScope(t *testing.T) {
	path, info, id, err := resolveWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	open := func() (*Core, func(string, bool)) {
		t.Helper()
		dir := configHome(t)
		writeCoreConfig(t, dir, "http://127.0.0.1")
		var report func(string, bool)
		c := startTestCore(t, dir, newTestListener(), nil, func(ctx context.Context, config, work string, opts agent.OpenOptions) (workspaceEngine, error) {
			report = opts.ObserveReclaim
			return memoryFactory(ctx, config, work, opts)
		})
		if _, err := c.workspace(path, info, id); err != nil || report == nil {
			t.Fatalf("failed to bind workspace observer: %v", err)
		}
		return c, report
	}
	a, first := open()
	b, second := open()
	first(proctree.Tree, true)
	second(proctree.Unconfirmed, true)
	first(proctree.RootOnly, false)
	requireProcessDiagnostics(t, a,
		processDiagnostic{diagnostics.Reclaim, diagnostics.ReclaimIncomplete, proctree.Tree, driver.NativeID},
		processDiagnostic{diagnostics.Reclaim, diagnostics.ReclaimIncomplete, proctree.RootOnly, driver.NativeID})
	requireProcessDiagnostics(t, b, processDiagnostic{diagnostics.Reclaim, diagnostics.ReclaimIncomplete, proctree.Unconfirmed, driver.NativeID})
}

func TestNativeReclaimMCPHelper(t *testing.T) {
	if os.Args[len(os.Args)-1] != "SENSITIVE-stdio-arg" {
		return
	}
	input, output := bufio.NewScanner(os.Stdin), json.NewEncoder(os.Stdout)
	for input.Scan() {
		var req struct {
			ID     int
			Method string
			Params struct {
				Name      string
				Arguments json.RawMessage
			}
		}
		if err := json.Unmarshal(input.Bytes(), &req); err != nil {
			t.Fatal(err)
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			reply["result"] = map[string]string{"protocolVersion": "2024-11-05"}
		case "tools/call":
			if req.Params.Name == "SENSITIVE-fail" {
				reply["error"] = map[string]any{"code": -32603, "message": "SENSITIVE-raw-error reclaim fake (root_only)"}
			} else {
				reply["result"] = req.Params.Arguments
			}
		default:
			continue
		}
		if err := output.Encode(reply); err != nil {
			t.Fatal(err)
		}
	}
}
