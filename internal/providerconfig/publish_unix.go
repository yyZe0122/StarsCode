//go:build !windows

package providerconfig

import (
	"errors"
	"os"
	"syscall"
)

func redirected(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func checkTarget(path string, dir bool) error {
	info, err := os.Lstat(path)
	if !dir && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if int(stat.Uid) != os.Geteuid() || info.Mode().Perm()&0022 != 0 ||
		dir && !info.IsDir() || !dir && (!info.Mode().IsRegular() || stat.Nlink != 1 || info.Mode().Perm()&0200 == 0) {
		return ErrUnsafe
	}
	return nil
}

func privateTemp(dir string) (*os.File, error) {
	return os.CreateTemp(dir, ".config-*")
}

func CreateHome(dir string) error { return os.MkdirAll(dir, 0700) }
