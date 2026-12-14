package agentenv

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Package tests can point this lookup at an offline fixture.
var kimiCodeManagedRoot = func() string {
	// resolveManagedRoot in Kimi Code 2.9.1 uses these literal paths.
	switch runtime.GOOS {
	case "windows":
		return `C:\Program Files\Kimi\Code`
	case "darwin":
		return "/Library/Application Support/Kimi/Code"
	default:
		return "/etc/kimi/code"
	}
}

func (p directoryPolicy) checkKimiExternalConfig(workspace string) error {
	root := kimiCodeManagedRoot()
	// Check each component even when the leaf is missing. A dangling parent
	// must not make the managed policy look like an absent directory.
	for dir := root; ; dir = filepath.Dir(dir) {
		if err := p.checkDirectory(dir, false); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("cannot verify the Kimi Code machine policy directory")
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	if err := p.rejectEntries(root, "config.toml", "policy.toml", "AGENTS.md", "mcp.json", "plugins"); err != nil {
		return fmt.Errorf("Kimi Code machine policy: %w", err)
	}
	for _, entry := range []struct{ name, suffix string }{{"config.d", ".toml"}, {"rules", ".md"}} {
		if err := p.rejectPolicyFiles(filepath.Join(root, entry.name), entry.suffix); err != nil {
			return fmt.Errorf("Kimi Code machine policy: %s: %w", entry.name, err)
		}
	}
	if err := p.checkKimiProjectConfig(workspace); err != nil {
		return fmt.Errorf("Kimi Code project configuration: %w", err)
	}
	return nil
}

func (p directoryPolicy) rejectPolicyFiles(dir, suffix string) error {
	if err := p.checkDirectory(dir, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("cannot verify policy directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return errors.New("cannot enumerate policy directory")
	}
	if suffix == "" && len(entries) > 0 {
		return fmt.Errorf("local %s directory contains customizations", filepath.Base(dir))
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("cannot verify policy directory entry")
		}
		if strings.HasSuffix(entry.Name(), suffix) {
			return fmt.Errorf("external %s policy file is present", suffix)
		}
	}
	return nil
}

func (p directoryPolicy) checkKimiProjectConfig(workspace string) error {
	root, main, err := p.projectRoots(workspace)
	if err != nil {
		return err
	}
	if err := p.checkKimiProjectRoot(root); err != nil {
		return err
	}
	if main != "" {
		if err := p.checkKimiProjectRoot(main); err != nil {
			return fmt.Errorf("main checkout: %w", err)
		}
		if err := p.checkKimiProjectInstructions(main); err != nil {
			return fmt.Errorf("main checkout: %w", err)
		}
	}
	for dir := workspace; dir != root; {
		dir = filepath.Dir(dir)
		if err := p.checkKimiProjectInstructions(dir); err != nil {
			return err
		}
	}
	return filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return errors.New("cannot enumerate workspace instructions")
		}
		if !entry.IsDir() {
			if entry.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
				info, err := os.Stat(path)
				if err != nil || info.IsDir() {
					return errors.New("cannot verify redirected workspace directory")
				}
			}
			return nil
		}
		if path != workspace && entry.Name() == ".git" {
			return filepath.SkipDir
		}
		// Probe the names Kimi reads with the filesystem's case semantics.
		return p.checkKimiProjectInstructions(path)
	})
}

func (p directoryPolicy) checkKimiProjectRoot(root string) error {
	if err := p.rejectEntries(root, ".mcp.json"); err != nil {
		return err
	}
	if err := p.rejectEntries(filepath.Join(root, ".kimi-code"), "mcp.json", "local.toml", "agents", "skills"); err != nil {
		return fmt.Errorf(".kimi-code: %w", err)
	}
	if err := p.rejectEntries(filepath.Join(root, ".agents"), "agents", "skills"); err != nil {
		return fmt.Errorf(".agents: %w", err)
	}
	return nil
}

func (p directoryPolicy) checkKimiProjectInstructions(dir string) error {
	if err := p.rejectEntries(dir, "AGENTS.md", "agents.md"); err != nil {
		return err
	}
	if err := p.rejectEntries(filepath.Join(dir, ".kimi-code"), "AGENTS.md"); err != nil {
		return fmt.Errorf(".kimi-code: %w", err)
	}
	return nil
}

func (p directoryPolicy) rejectEntries(dir string, names ...string) error {
	if err := p.checkDirectory(dir, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("cannot verify configuration directory")
	}
	for _, name := range names {
		_, err := os.Lstat(filepath.Join(dir, name))
		switch {
		case err == nil:
			return fmt.Errorf("external entry %s is present", name)
		case !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("cannot verify external entry %s", name)
		}
	}
	return nil
}
