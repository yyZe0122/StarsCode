package mcp

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

func TestStdioCloseTargetsServerBeforeEOF(t *testing.T) {
	for _, tc := range []struct {
		name, scope string
		exited      bool
	}{
		{"live", proctree.Tree, false},
		{"already-exited", proctree.RootOnly, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := stdioHelperConfig("stateful", "")
			config.Dir = t.TempDir()
			var calls atomic.Int32
			config.ObserveReclaim = func(scope string, failed bool) {
				calls.Add(1)
				if scope != tc.scope || failed != tc.exited {
					t.Errorf("reclaim = (%q, %t), want (%q, %t)", scope, failed, tc.scope, tc.exited)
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
			if tc.exited {
				// The same server exits cleanly on EOF. Once it has exited,
				// taskkill can no longer confirm tree cleanup.
				if err := client.stdin.Close(); err != nil {
					t.Fatal(err)
				}
				if _, err := client.process.WaitContext(ctx); err != nil {
					t.Fatal(err)
				}
			}
			err = client.Close()
			if tc.exited {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) {
					t.Fatalf("missing tree termination failure: %v", err)
				}
			} else if err != nil {
				t.Fatalf("closing a live server: %v", err)
			}
			if _, writeErr := client.stdin.Write([]byte("x")); !errors.Is(writeErr, os.ErrClosed) {
				t.Fatalf("stdin was not closed: %v", writeErr)
			}
			if again := client.Close(); again != err || calls.Load() != 1 {
				t.Fatalf("repeated close = %v, first = %v, reclaim calls = %d", again, err, calls.Load())
			}
		})
	}
}
