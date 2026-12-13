//go:build darwin || linux

package templatestore

import (
	"errors"
	"os"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"golang.org/x/sys/unix"
)

func redirected(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func openChecked(path string, lock bool) (*os.File, error) {
	flags := unix.O_NOFOLLOW | unix.O_NONBLOCK
	if lock {
		flags |= os.O_RDWR | os.O_CREATE
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if unix.Fstat(int(file.Fd()), &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Nlink != 1 || !exactName(file) {
		file.Close()
		return nil, ErrUnsafe
	}
	return file, nil
}

func tryLock(file *os.File) error {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return driver.ProfileConflict
	}
	if err != nil {
		return ErrStorage
	}
	return nil
}

func unlock(file *os.File) { _ = unix.Flock(int(file.Fd()), unix.LOCK_UN) }
