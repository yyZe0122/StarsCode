//go:build !windows

package tools

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

func TestShellCancelsDescendantIgnoringSIGTERM(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := filepath.Join(t.TempDir(), "listener")
	result, body := invokeShell(t, ctx, shellHelperCommand("wait-with-child", ready), 5, func(string) { cancel() })
	addr := shellChildAddress(t, ready)
	if !result.Failed || body["status"] != "canceled" || body["output"] != "ready" {
		t.Fatalf("failed=%t, body=%+v", result.Failed, body)
	}
	switch body["cleanup_scope"] {
	case proctree.Tree:
		assertShellChildStopped(t, addr)
	case proctree.RootOnly:
		if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
			t.Fatalf("unexpected root-only cleanup: %v", body["cleanup_error"])
		}
	default:
		t.Fatalf("unexpected cleanup scope: %+v", body)
	}
}
