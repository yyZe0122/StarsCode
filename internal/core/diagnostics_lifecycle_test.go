package core

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
)

// Allow the diagnostic directory but no auth, trees or other runtime state.
func requireOnlyDiagnosticStorage(t *testing.T, dir string) {
	t.Helper()
	path := filepath.Join(dir, "platform")
	for _, name := range []string{"v2", "logs"} {
		entries, err := os.ReadDir(path)
		if name == "logs" {
			entries = slices.DeleteFunc(entries, func(e os.DirEntry) bool {
				return !e.IsDir() && (e.Name() == "core.db" || e.Name() == "core.db-wal" || e.Name() == "core.db-shm" || e.Name() == "core.db.lock")
			})
		}
		if err != nil || len(entries) != 1 || entries[0].Name() != name || !entries[0].IsDir() {
			t.Fatalf("expected only %s under %s, got %v, %v", name, path, entries, err)
		}
		path = filepath.Join(path, name)
	}
}

func requireCoreDiagnosticPair(t *testing.T, c *Core, first diagnostics.Sequence, stop diagnostics.Result) {
	t.Helper()
	if c.diag == nil {
		t.Fatal("missing diagnostic writer")
	}
	for i, want := range []struct {
		op     diagnostics.Operation
		result diagnostics.Result
	}{{diagnostics.CoreStart, diagnostics.OK}, {diagnostics.CoreStop, stop}} {
		seq := first + diagnostics.Sequence(i)
		v, err := c.diag.ReadLive(seq)
		if err != nil || v.Head != first+1 || v.Changed != nil || v.IngressDropped != 0 {
			t.Fatalf("diagnostics not drained at %d: %+v, %v", first+1, v, err)
		}
		e := v.Entry
		if e.Seq != seq || e.Component != "core" || e.Operation != want.op || e.Result != want.result ||
			e.Fields != (diagnostics.Fields{InstanceID: c.InstanceID()}) {
			t.Fatalf("unexpected lifecycle entry at %d: %+v", seq, e)
		}
	}
}

func TestCoreDiagnosticsRequiresEndpoint(t *testing.T) {
	dir := t.TempDir()
	c, err := start(t.Context(), dir, startOptions{listen: func(context.Context, endpoint.Endpoint) (net.Listener, error) {
		return nil, endpoint.ErrAlreadyRunning
	}})
	if c != nil || err != endpoint.ErrAlreadyRunning {
		t.Fatalf("endpoint rejection changed: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("losing startup touched storage: %v, %v", entries, err)
	}
}

func TestCoreDiagnosticsRestartAndStop(t *testing.T) {
	dir, alias := t.TempDir(), filepath.Join(t.TempDir(), "alias")
	linkDirectory(t, dir, alias)
	for i, tc := range []struct {
		cause  error
		result diagnostics.Result
	}{
		{nil, diagnostics.OK},
		{errors.New("SENTINEL-accept"), diagnostics.Failed},
		{context.Canceled, diagnostics.Cancelled},
		{context.DeadlineExceeded, diagnostics.DeadlineExceeded},
	} {
		l := newTestListener()
		if tc.cause != nil {
			l.accept = func() (net.Conn, error) { return nil, tc.cause }
		}
		c := startTestCore(t, alias, l, nil, memoryFactory)
		if tc.cause == nil {
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Wait(); !errors.Is(err, tc.cause) || c.Close() != err {
			t.Fatalf("shutdown result changed: %v", err)
		}
		requireCoreDiagnosticPair(t, c, diagnostics.Sequence(2*i+1), tc.result)
	}
	requireOnlyDiagnosticStorage(t, dir)
	data, err := os.ReadFile(filepath.Join(dir, "platform", "v2", "logs", "diag-1.jsonl"))
	if err != nil || bytes.Count(data, []byte("\n")) != 8 || bytes.Contains(data, []byte("SENTINEL")) {
		t.Fatalf("missing, repeated or unredacted lifecycle entries: %v", err)
	}
}

func TestCoreDiagnosticsEphemeral(t *testing.T) {
	dir := t.TempDir()
	run := func() {
		t.Helper()
		c, pipe, err := StartEphemeral(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		defer pipe.Close()
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		requireCoreDiagnosticPair(t, c, 1, diagnostics.OK)
	}
	run()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("ephemeral Core created files: %v, %v", entries, err)
	}

	disk := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	if err := disk.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "platform", "v2", "logs", "diag-1.jsonl")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Opening the persistent log even briefly would truncate this partial line.
	before = append(before, []byte(`{"seq":"3"`)...)
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	run()
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("ephemeral Core touched persistent diagnostics: %v", err)
	}
}
