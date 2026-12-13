package templatestore

import (
	"os"

	"golang.org/x/sys/unix"
)

func exactName(*os.File) bool { return true }

func renameExclusive(src, dst string) error {
	return unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE)
}
