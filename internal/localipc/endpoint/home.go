package endpoint

import (
	"os"
	"path/filepath"
	"strings"
)

// TerminalHome selects the terminal's root without opening or creating it.
// Readers of existing terminal configuration use ResolveTerminalHome below.
func TerminalHome() (string, error) {
	return productHome("STARSCODE_HOME", ".starscode")
}

// ResolveTerminalHome returns the existing canonical root without creating
// directories, opening configuration files or contacting the terminal Core.
func ResolveTerminalHome() (string, error) {
	home, err := TerminalHome()
	if err != nil {
		return "", err
	}
	ep, err := Resolve(home)
	if err != nil {
		return "", err
	}
	return ep.ConfigDir(), nil
}

func productHome(variable, defaultName string) (string, error) {
	if dir := strings.TrimSpace(os.Getenv(variable)); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, defaultName), nil
}
