package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
)

// ExportMedia is for an explicit user save. Core supplies the verified real
// workspace and private config directory. Never create parents or replace a file.
func ExportMedia(ctx context.Context, workspace, config, name string, data []byte) error {
	if !safeWorktreeRelative(name) || strings.TrimSpace(name) == "" ||
		os.IsPathSeparator(name[len(name)-1]) || filepath.Base(name) == "." {
		return os.ErrInvalid
	}
	target := filepath.Join(workspace, name)
	parent := filepath.Dir(target)
	if pathsecurity.Contains(config, target) {
		return os.ErrInvalid
	}
	_, parts := filePathParts(target)
	for _, part := range parts {
		if strings.EqualFold(part, ".starscode") || worktreeGitEntry(part) {
			return os.ErrInvalid
		}
		// Windows may allow a device name with an extension, e.g. CON.webp.
		// Test the bare name too so the rule is independent of the OS version.
		base, _, _ := strings.Cut(part, ".")
		if base = strings.TrimRight(base, " "); base != "" && !filepath.IsLocal(base) {
			return os.ErrInvalid
		}
	}
	// Reject even redirects back inside the workspace. Walk from the root
	// so no earlier link can redirect a later directory lookup.
	private, err := os.Stat(config)
	if err != nil {
		return err
	}
	dir := workspace
	var info os.FileInfo
	for part := range strings.SplitSeq(filepath.Dir(name), string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		info, err = os.Lstat(dir)
		if err != nil {
			return err
		}
		if info.Mode().Type() != os.ModeDir || os.SameFile(info, private) {
			return os.ErrInvalid
		}
	}
	real, err := pathsecurity.RealPath(parent)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(parent, real); err != nil || rel != "." {
		return os.ErrInvalid
	}
	if err := pathsecurity.CheckOutsideGit(real); err != nil && !errors.Is(err, pathsecurity.ErrGitWorkingTree) {
		return os.ErrInvalid
	}
	if _, err := os.Lstat(target); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if info.Mode().Perm()&0222 == 0 {
		return os.ErrPermission
	}
	_, err = writeStagedFile(ctx, target, data, 0644, false)
	return err
}
