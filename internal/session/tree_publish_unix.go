//go:build darwin || linux

package session

import (
	"context"
	"os"
	"path/filepath"
)

func ensureTreeRoot(dir string, syncDirectory func(string) error) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Sync trees, v2, platform and the config root even if another creator
	// has already made the directory entries visible.
	for range 4 {
		if err := syncDirectory(dir); err != nil {
			return err
		}
		dir = filepath.Dir(dir)
	}
	return nil
}

func (l *TreeLog) withTreeCommitLock(_ context.Context, _ string, _ *os.File, use func() error) error {
	return use()
}

func replaceTreeCommit(from, to string) error { return replaceMeta(from, to) }
