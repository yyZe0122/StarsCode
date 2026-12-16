package session

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func ensureTreeRoot(dir string, _ func(string) error) error {
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return &os.PathError{Op: "mkdir", Path: dir, Err: windows.ERROR_DIRECTORY}
		}
		return nil
	}
	parent := filepath.Dir(dir)
	if !errors.Is(err, fs.ErrNotExist) || parent == dir {
		return err
	}
	if err := ensureTreeRoot(parent, nil); err != nil {
		return err
	}
	staged, err := os.MkdirTemp(parent, ".init-*")
	if err != nil {
		return err
	}
	if err := publishDir(staged, dir); err != nil {
		cleanupErr := os.Remove(staged)
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			return cleanupErr
		}
		return errors.Join(err, cleanupErr)
	}
	return nil
}

// Even a delete-sharing attribute handle can block MoveFileEx. Preflight
// readers release byte 1 before waiting on byte 0. Only the writer, already
// holding byte 0, takes byte 1 exclusively on the same handle.
func (l *TreeLog) withTreeCommitLock(ctx context.Context, dir string, writer *os.File, use func() error) error {
	lock := writer
	if writer == nil {
		var err error
		lock, err = openIOLock(filepath.Join(dir, ioLockName), false)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	wait, cancel := context.WithTimeout(ctx, l.lockTimeout)
	defer cancel()
	if err := waitFileLock(wait, func() error { return tryLockByte(lock, 1, writer != nil) }); err != nil {
		return err
	}
	defer unlockFileByte(lock, 1)
	if err := ioContextErr(wait); err != nil {
		return err
	}
	return use()
}

func replaceTreeCommit(from, to string) error {
	source, err := windowsPath(from)
	if err != nil {
		return err
	}
	target, err := windowsPath(to)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
