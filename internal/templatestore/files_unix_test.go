//go:build darwin || linux

package templatestore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"golang.org/x/sys/unix"
)

func linkDir(t *testing.T, target, path string) { linkFile(t, target, path) }

func linkFile(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestRejectFIFO(t *testing.T) {
	s := testStore(t, t.TempDir(), t.TempDir(), testKey, true)
	dir := filepath.Join(s.config, "profiles")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "profile-a.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rejectTarget(t, s, driver.GlobalScope)
}
