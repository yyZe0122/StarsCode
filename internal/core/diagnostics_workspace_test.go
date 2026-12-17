package core

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func requireWorkspaceDiagnostics(t *testing.T, c *Core, wantLoads, wantOpens []diagnostics.Result) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	logs := os.DirFS(c.configDir)
	files, err := fs.Glob(logs, "platform/v2/logs/diag-*.jsonl")
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one diagnostic segment, got %v, %v", files, err)
	}
	data, err := fs.ReadFile(logs, files[0])
	if err != nil {
		t.Fatal(err)
	}
	var loads, opens []diagnostics.Result
	for line := range bytes.Lines(data) {
		e, err := diagnostics.DecodeLine(line)
		if err != nil {
			t.Fatal(err)
		}
		switch e.Operation {
		case diagnostics.SnapshotLoad:
			loads = append(loads, e.Result)
		case diagnostics.WorkspaceOpen:
			opens = append(opens, e.Result)
		default:
			continue
		}
		live, err := c.LogsLive(e.Seq)
		if err != nil || !reflect.DeepEqual(live.Entry, e) || e.Component != "core" || e.Fields != (diagnostics.Fields{InstanceID: c.InstanceID(), Failure: e.Failure}) || (e.Failure != nil) != (e.Operation == diagnostics.SnapshotLoad && e.Result == diagnostics.Failed) ||
			bytes.Contains(line, []byte("SENSITIVE")) {
			t.Fatalf("unexpected or unredacted %s entry at %d", e.Operation, e.Seq)
		}
	}
	if !slices.Equal(loads, wantLoads) || !slices.Equal(opens, wantOpens) {
		t.Fatalf("snapshot loads = %v, want %v, workspace opens = %v, want %v", loads, wantLoads, opens, wantOpens)
	}
}

func TestWorkspaceDiagnosticsRetryAndReuse(t *testing.T) {
	config := configHome(t)
	dir := filepath.Join(t.TempDir(), "SENSITIVE-workspace")
	local := filepath.Join(config, providerconfig.LocalFilename)
	for _, path := range []string{dir, local} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeSelectionConfig(t, config, `{"model":"SENSITIVE-provider/SENSITIVE-model","provider":{"SENSITIVE-provider":{
		"protocol":"openai-chat","options":{"baseURL":"https://SENSITIVE-host.invalid","apiKey":"{file:SENSITIVE-key}"},
		"models":{"SENSITIVE-model":{}}}}}`)
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		release := make(chan struct{})
		factoryErr := errors.New("SENSITIVE-factory-error")
		c := startTestCore(t, config, newTestListener(), session.NewMemoryTreeLog(), func(ctx context.Context, config, dir string, opts agent.OpenOptions) (workspaceEngine, error) {
			if calls.Add(1) == 1 {
				<-release
				return nil, factoryErr
			}
			return memoryFactory(ctx, config, dir, opts)
		})
		p := localipc.StartTurnParams{Workspace: dir, Input: "SENSITIVE-input"}
		_, err := c.StartTurn(p)
		requireCode(t, err, "config_error")
		if err := os.Remove(local); err != nil {
			t.Fatal(err)
		}
		_, err = c.StartTurn(p)
		requireCode(t, err, "config_error")
		if c.snapshot != nil || c.runtimeRevision != "" || calls.Load() != 0 {
			t.Fatal("failed configuration pinned a snapshot or opened an engine")
		}
		if err := os.WriteFile(filepath.Join(config, "SENSITIVE-key"), []byte("SENSITIVE-secret"), 0600); err != nil {
			t.Fatal(err)
		}

		// Two callers share the first failed assembly. Only its owner records it.
		results := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := c.StartTurn(p)
				results <- err
			}()
		}
		synctest.Wait()
		close(release)
		for range 2 {
			err := <-results
			requireCode(t, err, "engine_error")
			if !errors.Is(err, factoryErr) {
				t.Fatal("lost the original factory error")
			}
		}
		for _, path := range []string{dir, dir, t.TempDir()} {
			p.Workspace = path
			if _, err := c.StartTurn(p); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		if calls.Load() != 3 {
			t.Fatalf("factory calls = %d, want 3", calls.Load())
		}
		requireWorkspaceDiagnostics(t, c,
			[]diagnostics.Result{diagnostics.Failed, diagnostics.Failed, diagnostics.OK},
			[]diagnostics.Result{diagnostics.Failed, diagnostics.OK, diagnostics.OK})
	})
}

func TestWorkspaceDiagnosticsDiscardedEngine(t *testing.T) {
	for _, tc := range []struct {
		code   localipc.CommandError
		result diagnostics.Result
	}{
		{errInvalidWorkspace, diagnostics.Failed},
		{errClosing, diagnostics.Cancelled},
	} {
		t.Run(string(tc.code), func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeCoreConfig(t, config, "https://example.invalid")
			var c *Core
			c = startTestCore(t, config, newTestListener(), session.NewMemoryTreeLog(), func(ctx context.Context, config, path string, opts agent.OpenOptions) (workspaceEngine, error) {
				if tc.code == errClosing {
					go c.Close()
					<-ctx.Done()
				} else if err := os.Rename(path, path+"-moved"); err != nil {
					t.Fatal(err)
				}
				return memoryFactory(ctx, config, path, opts)
			})
			_, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "open"})
			requireCode(t, err, tc.code)
			requireWorkspaceDiagnostics(t, c, []diagnostics.Result{diagnostics.OK}, []diagnostics.Result{tc.result})
		})
	}
}
