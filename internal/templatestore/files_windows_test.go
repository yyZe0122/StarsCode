package templatestore

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"golang.org/x/sys/windows"
)

func linkDir(t *testing.T, target, path string) {
	t.Helper()
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(system, "cmd.exe"), "/d", "/c", "mklink", "/j", path, target)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create junction: %v %s", err, output)
	}
}

func linkFile(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skip("file symlinks require Developer Mode or symbolic link privilege")
		}
		t.Fatal(err)
	}
}

func TestProjectOverlapsVolumeGUIDConfig(t *testing.T) {
	workspace := t.TempDir()
	config := filepath.Join(workspace, ".starscode")
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(config)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	var buf [1024]uint16
	const volumeNameGUID = 1
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(dir.Fd()), &buf[0], uint32(len(buf)), volumeNameGUID)
	if err != nil || n >= uint32(len(buf)) {
		t.Fatalf("volume GUID path: %v", err)
	}
	s := testStore(t, windows.UTF16ToString(buf[:n]), workspace, testKey, true)
	rejectTarget(t, s, driver.ProjectScope)
	expectEmpty(t, config)
	if err := s.Mutate(driver.GlobalScope, "a", create("private")); err != nil {
		t.Fatal(err)
	}
	rejectTarget(t, s, driver.ProjectScope)
	expectFile(t, filepath.Join(config, "profiles", "profile-a.json"), []byte("private"))

	separate := testStore(t, s.config, t.TempDir(), testKey, true)
	if err := separate.Mutate(driver.ProjectScope, "a", create("public")); err != nil {
		t.Fatal(err)
	}
	expectFile(t, filepath.Join(separate.workspace, ".starscode", "profiles", "profile-a.json"), []byte("public"))
}
