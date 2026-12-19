package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestMCPInitializationTimeout(t *testing.T) {
	if got := MCPTimeout(providerconfig.MCPServer{}); got != 30*time.Second {
		t.Fatalf("default initialization timeout: %s", got)
	}
	if got := MCPTimeout(providerconfig.MCPServer{InitializationTimeoutMS: 1250}); got != 1250*time.Millisecond {
		t.Fatalf("per-service initialization timeout: %s", got)
	}
}

func TestMCPProbeStdioHelper(t *testing.T) {
	mode := os.Getenv("STARSCODE_PROBE_MODE")
	if mode == "" {
		return
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		var request struct {
			ID     int
			Method string
		}
		if err := json.Unmarshal(input.Bytes(), &request); err != nil {
			t.Fatal(err)
		}
		if request.Method == "notifications/initialized" {
			continue
		}
		if request.Method == "initialize" && mode != "cancel" {
			fmt.Printf(`{"id":%d,"result":{}}`+"\n", request.ID)
			continue
		}
		if err := os.WriteFile("ready", []byte(listener.Addr().String()), 0600); err != nil {
			t.Fatal(err)
		}
		if mode == "fail" {
			fmt.Printf(`{"id":%d,"error":{"message":"sentinel"}}`+"\n", request.ID)
		} else if mode == "ok" && request.Method == "tools/list" {
			fmt.Printf(`{"id":%d,"result":{"tools":[{"name":"read"}]}}`+"\n", request.ID)
		}
		time.Sleep(30 * time.Second)
	}
}

func TestMCPProbeStdioReapsBeforeReturning(t *testing.T) {
	for _, mode := range []string{"ok", "fail", "cancel", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			server := teardownMCPConfig("")
			server.Args = []string{"-test.run=^TestMCPProbeStdioHelper$"}
			server.Env = map[string]string{"STARSCODE_PROBE_MODE": mode}
			timeout := 8 * time.Second
			if mode == "timeout" {
				timeout = 2 * time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			var reclaimed atomic.Int32
			done := make(chan error, 1)
			go func() {
				tools, err := ProbeMCP(ctx, "demo", server, dir, func(scope string, failed bool) {
					if scope == proctree.Tree && !failed {
						reclaimed.Add(1)
					}
				})
				if mode == "ok" && (len(tools) != 1 || tools[0].Name != "read") {
					t.Error("missing tool")
				}
				done <- err
			}()
			path := filepath.Join(dir, "ready")
			waitForAgentHelperFile(t, path)
			if mode == "cancel" {
				cancel()
			}
			err := <-done
			if mode == "ok" && err != nil || mode == "fail" && err == nil || mode == "timeout" && !errors.Is(err, context.DeadlineExceeded) ||
				mode == "cancel" && !errors.Is(err, context.Canceled) || reclaimed.Load() != 1 {
				t.Fatalf("probe=%v reclaims=%d", err, reclaimed.Load())
			}
			address, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if conn, err := net.DialTimeout("tcp4", string(address), time.Second); err == nil {
				conn.Close()
				t.Fatal("probe process still listening")
			}
		})
	}
}
