//go:build darwin || linux

package diagnostics

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func logTestPermissions(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d:%s", info.Sys().(*syscall.Stat_t).Uid, info.Mode())
}

func checkPrivateLog(t *testing.T, path string, dir bool) {
	t.Helper()
	mode := os.FileMode(0o600)
	if dir {
		mode = os.ModeDir | 0o700
	}
	if got := logTestPermissions(t, path); got != fmt.Sprintf("%d:%s", os.Geteuid(), mode) {
		t.Fatalf("unexpected log owner or permissions: %s", got)
	}
}

func widenLogAccess(t *testing.T, path string, dir bool) {
	t.Helper()
	mode := os.FileMode(0o644)
	if dir {
		mode = 0o755
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func linkLogTestDir(t *testing.T, target, path string) { linkLogTestFile(t, target, path) }

func linkLogTestFile(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestLogFilesRejectFIFO(t *testing.T) {
	files := mustLogFiles(t, t.TempDir())
	if err := unix.Mkfifo(filepath.Join(files.dir, "diag-1.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	rejectSegment(t, files, 1, segmentRead, segmentAppend)
}

func TestLogFilesRejectForeignOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing the fixture owner requires root")
	}
	files := mustLogFiles(t, t.TempDir())
	file := mustSegment(t, files, 1, segmentCreate)
	if err := file.Chown(1, -1); err != nil {
		t.Fatal(err)
	}
	rejectSegment(t, files, 1, segmentRead, segmentAppend)
}
