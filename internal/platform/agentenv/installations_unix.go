//go:build !windows

package agentenv

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"golang.org/x/sys/unix"
)

func registeredCodexCLI(string) bool { return false }
func programInUse(string) bool       { return true }
func npmLocations() (string, string) { return "", "" }
func desktopPaths(string) []string   { return nil }

func installationCache() (string, error) { return os.UserCacheDir() }

func lockInstallation(file *os.File, exclusive bool) error {
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	err := unix.Flock(int(file.Fd()), mode|unix.LOCK_NB)
	if err == unix.EWOULDBLOCK {
		return ErrInstallationBusy
	}
	return err
}

func unlockInstallation(file *os.File) { _ = file.Close() }

func fixedInstallations(instance providerconfig.OfficialInstance, _ []string, _ []string, _ bool) []installation {
	var programs []installation
	add := func(path string) {
		programs = append(programs, installation{path: path, source: "standalone"})
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		add(filepath.Join(home, ".local", "bin", instance.Executable()))
		switch instance.Driver() {
		case providerconfig.ClaudeDriver:
			add(filepath.Join(home, ".local", "share", "claude", "versions", ClaudeVersion))
		case providerconfig.AntigravityDriver:
			add(filepath.Join(home, ".agy", "bin", "agy"))
		}
	}
	add(filepath.Join("/usr/local/bin", instance.Executable()))
	if runtime.GOOS == "darwin" {
		add(filepath.Join("/opt/homebrew/bin", instance.Executable()))
	}
	return programs
}
