package session

import "golang.org/x/sys/unix"

func renameDirExclusive(src, dst string) error {
	return unix.RenamexNp(src, dst, unix.RENAME_EXCL)
}
