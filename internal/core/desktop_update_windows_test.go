package core

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDesktopUpdateExitRequiresPairedInstallation(t *testing.T) {
	dir := t.TempDir()
	desktop, core := filepath.Join(dir, "starscode-desktop.exe"), filepath.Join(dir, "starscode.exe")
	values := map[string]string{"DisplayVersion": "2.3.0", "InstallLocation": dir}
	for path, name := range map[string]string{desktop: "UpdateDesktopSHA256", core: "UpdateCoreSHA256"} {
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		values[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
	}
	registered := func(name, want string) bool { return values[name] == want }
	check := func() bool { return pairedInstallation(dir, desktop, core, "2.3.0", registered) }
	if !check() {
		t.Fatal("intact pair rejected")
	}
	alias := filepath.Join(t.TempDir(), "installation")
	linkDirectory(t, dir, alias)
	values["InstallLocation"] = alias
	if pairedInstallation(alias, filepath.Join(alias, "starscode-desktop.exe"), filepath.Join(alias, "starscode.exe"), "2.3.0", registered) {
		t.Fatal("redirected installation accepted")
	}
	values["InstallLocation"] = dir
	if pairedInstallation(dir, core, core, "2.3.0", registered) ||
		pairedInstallation(dir, desktop, filepath.Join(dir, "copy.exe"), "2.3.0", registered) ||
		pairedInstallation(dir, processImage(windows.CurrentProcess()), core, "2.3.0", registered) {
		t.Fatal("unpaired executable accepted")
	}
	for name, value := range values {
		values[name] = "wrong"
		if check() {
			t.Fatalf("mismatched %s accepted", name)
		}
		values[name] = value
	}
	values["DisplayVersion"] = "2.3.0-candidate.g0123456789ab"
	if pairedInstallation(dir, desktop, core, values["DisplayVersion"], registered) {
		t.Fatal("candidate version accepted")
	}
	values["DisplayVersion"] = "2.3.0"
	if err := os.WriteFile(core, []byte("replaced"), 0600); err != nil || check() {
		t.Fatalf("changed Core accepted or test write failed: %v", err)
	}
	if err := os.Remove(core); err != nil || check() {
		t.Fatalf("missing Core accepted or test removal failed: %v", err)
	}
	// Even a target with the expected content is not the installed file.
	target := filepath.Join(dir, "real.exe")
	if err := os.WriteFile(target, []byte("UpdateCoreSHA256"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, core); err == nil {
		if check() {
			t.Fatal("reparse point accepted")
		}
	} else {
		t.Logf("symlink unavailable: %v", err)
	}
}
