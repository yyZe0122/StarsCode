//go:build !windows

package providerconfig

import (
	"os"
	"syscall"
)

func checkRuleFile(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return ErrUnsafe
	}
	return nil
}
