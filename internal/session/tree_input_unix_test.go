//go:build darwin || linux

package session

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func treeInputPermissions(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d:%s", info.Sys().(*syscall.Stat_t).Uid, info.Mode())
}

func checkPrivateTreeInput(t *testing.T, path string, directory bool) {
	t.Helper()
	want := os.FileMode(0o600)
	if directory {
		want = os.ModeDir | 0o700
	}
	if got := treeInputPermissions(t, path); got != fmt.Sprintf("%d:%s", os.Geteuid(), want) {
		t.Fatalf("unexpected input owner or mode: %s", got)
	}
}

func widenTreeInputAccess(t *testing.T, path string, directory bool) {
	t.Helper()
	mode := os.FileMode(0o644)
	if directory {
		mode = 0o755
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func linkTreeInputDir(t *testing.T, target, path string) { linkTreeInputFile(t, target, path) }

func linkTreeInputFile(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestTreeInputRejectFIFO(t *testing.T) {
	log, dir := testTreeInputDir(t)
	in := testTreeInput(t, "private")
	requireTreeInput(t, log, dir, in)
	path := filepath.Join(dir, "inputs", in.ref.fileName())
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	rejectTreeInput(t, log, dir, in)
}
