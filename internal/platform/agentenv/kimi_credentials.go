package agentenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func (p directoryPolicy) checkKimiAuthEntries(root string, local bool) ([]launchDirectory, error) {
	if err := p.rejectEntries(root, "mcp.json"); err != nil {
		return nil, err
	}
	for _, name := range []string{"config.toml", "device_id", "AGENTS.md"} {
		if err := p.checkAuthFile(filepath.Join(root, name), local); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	var missing []launchDirectory
	for _, name := range []string{"credentials", "credentials/mcp", "oauth", "sessions"} {
		dir := filepath.Join(root, filepath.FromSlash(name))
		var err error
		if local {
			err = p.checkLocalEntry(dir, true)
		} else {
			err = p.checkProductDirectory(dir)
		}
		if errors.Is(err, os.ErrNotExist) {
			if !local {
				missing = append(missing, launchDirectory{dir, true})
			}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if name == "sessions" {
			continue
		}
		if err := p.checkKimiAuthFiles(dir, name, local); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return missing, nil
}

func (p directoryPolicy) checkKimiAuthFiles(dir, name string, local bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		switch {
		case name == "oauth" && local:
			err = p.checkLocalEntry(path, strings.HasSuffix(path, ".lock"))
		case name == "oauth":
			err = p.checkOAuthLock(path)
		case name == "credentials" && !strings.EqualFold(filepath.Ext(entry.Name()), ".json"):
			continue
		default:
			err = p.checkAuthFile(path, local)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
