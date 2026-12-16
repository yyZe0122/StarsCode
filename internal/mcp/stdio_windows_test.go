package mcp

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

func TestStdioJobSharesEngineDeadline(t *testing.T) {
	var state closeState
	until := time.Now().Add(3 * time.Second)
	started := make(chan context.Context, 1)
	done := make(chan error, 1)
	cleanup := func(ctx context.Context) error {
		job := state.processContext(ctx)
		started <- job
		<-job.Done()
		return context.Cause(job)
	}
	go func() {
		done <- state.run(proctree.WithTeardownDeadline(t.Context(), until), "job", cleanup)
	}()
	job := <-started
	if got, ok := job.Deadline(); !ok || !got.Equal(until) {
		t.Fatalf("initial Job deadline = %v, %t, want %v", got, ok, until)
	}
	earlier := time.Now().Add(-time.Millisecond)
	err := state.run(proctree.WithTeardownDeadline(t.Context(), earlier), "job", cleanup)
	if first := <-done; !errors.Is(err, context.DeadlineExceeded) || !errors.Is(first, context.DeadlineExceeded) {
		t.Fatalf("tightened cleanup results = %v, %v", first, err)
	}
	if got, ok := job.Deadline(); !ok || !got.Equal(earlier) {
		t.Fatalf("tightened Job deadline = %v, %t, want %v", got, ok, earlier)
	}
}

func TestStdioCloseTargetsServerBeforeEOF(t *testing.T) {
	for _, mode := range []string{"live", "already-exited", "with-child"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			ready := filepath.Join(dir, "listener")
			config := stdioHelperConfig(mode, ready)
			config.Dir = dir
			var calls atomic.Int32
			config.ObserveReclaim = func(scope string, failed bool) {
				calls.Add(1)
				if scope != proctree.Tree || failed {
					t.Errorf("reclaim = (%q, %t), want (tree, false)", scope, failed)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			client, err := Start(ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = client.Close() })
			callStdioState(t, ctx, client, "count")
			var addr string
			if mode == "with-child" {
				addr = awaitStdioChild(t, ready)
				conn, err := net.DialTimeout("tcp4", addr, time.Second)
				if err != nil {
					t.Fatalf("descendant not listening before EOF: %v", err)
				}
				_ = conn.Close()
			}
			if mode != "live" {
				if err := client.stdin.Close(); err != nil {
					t.Fatal(err)
				}
				if _, err := client.process.WaitContext(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "with-child" {
				// Root exit alone must reclaim the child holding stdout, before Close.
				assertStdioChildStopped(t, addr)
			}
			first := client.Close()
			if first != nil {
				t.Fatalf("close: %v", first)
			}
			if _, writeErr := client.stdin.Write([]byte("x")); !errors.Is(writeErr, os.ErrClosed) {
				t.Fatalf("stdin was not closed: %v", writeErr)
			}
			if _, readErr := client.output.Read(make([]byte, 1)); !errors.Is(readErr, os.ErrClosed) {
				t.Fatalf("stdout was not closed: %v", readErr)
			}
			if again := client.Close(); again != first || calls.Load() != 1 {
				t.Fatalf("repeated close = %v, first = %v, reclaim calls = %d", again, first, calls.Load())
			}
		})
	}
}
