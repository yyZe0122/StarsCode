package templatestore

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"golang.org/x/sys/windows"
)

func redirected(info os.FileInfo) bool {
	return info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func openChecked(path string, lock bool) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(path))
	if err != nil {
		return nil, ErrStorage
	}
	access, disposition := uint32(windows.GENERIC_READ), uint32(windows.OPEN_EXISTING)
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE)
	if lock {
		access |= windows.GENERIC_WRITE
		disposition = windows.OPEN_ALWAYS
	} else {
		share |= windows.FILE_SHARE_DELETE
	}
	h, err := windows.CreateFile(name, access, share, nil, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, driver.ProfileConflict
	}
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_DISK || windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		info.NumberOfLinks != 1 || !exactName(name, filepath.Base(path)) {
		windows.CloseHandle(h)
		return nil, ErrUnsafe
	}
	return os.NewFile(uintptr(h), path), nil
}

func exactName(name *uint16, want string) bool {
	var entry windows.Win32finddata
	search, err := windows.FindFirstFile(name, &entry)
	if err != nil {
		return false
	}
	windows.FindClose(search)
	return windows.UTF16ToString(entry.FileName[:]) == want
}

func tryLock(file *os.File) error {
	err := windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return driver.ProfileConflict
	}
	if err != nil {
		return ErrStorage
	}
	return nil
}

func unlock(file *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{})
}

func renameExclusive(src, dst string) error {
	from, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(src))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(dst))
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}
