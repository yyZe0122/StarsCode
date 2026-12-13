package templatestore

import (
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// On case-insensitive volumes a direct read must agree with directory listing.
func exactName(file *os.File) bool {
	var path [unix.PathMax]byte
	var pin runtime.Pinner
	pin.Pin(&path)
	defer pin.Unpin()
	_, err := unix.FcntlInt(file.Fd(), unix.F_GETPATH, int(uintptr(unsafe.Pointer(&path[0]))))
	return err == nil && filepath.Base(unix.ByteSliceToString(path[:])) == filepath.Base(file.Name())
}

func renameExclusive(src, dst string) error {
	return unix.RenamexNp(src, dst, unix.RENAME_EXCL)
}
