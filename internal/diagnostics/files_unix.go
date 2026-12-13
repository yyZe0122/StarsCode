//go:build darwin || linux

package diagnostics

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

func mkdirLogs(path string) error {
	// On Darwin the parent can grant inherited access independent of 0700.
	if runtime.GOOS == "darwin" && !privateDirACL(filepath.Dir(path), true) {
		return errLogFiles
	}
	return os.Mkdir(path, 0o700)
}

func checkLogDir(path string, private bool) error {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errLogFiles
	}
	if private && (stat.Uid != uint32(os.Geteuid()) || stat.Mode&0o7777 != 0o700 ||
		runtime.GOOS == "darwin" && !privateDirACL(path, false)) {
		return errLogFiles
	}
	return nil
}

func openLogFile(path string, flags int) (*os.File, error) {
	// Do not open a device or wait for a peer on a named pipe.
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errLogFiles
	}
	file, err := os.OpenFile(path, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if unix.Fstat(int(file.Fd()), &stat) != nil || stat.Mode != unix.S_IFREG|0o600 ||
		stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 ||
		runtime.GOOS == "darwin" && !privateDarwinACL(file.Fd(), false) {
		_ = file.Close()
		return nil, errLogFiles
	}
	return file, nil
}

func lockWriter(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func unlockWriter(f *os.File) error {
	return unix.Flock(int(f.Fd()), unix.LOCK_UN)
}

func privateDirACL(path string, parent bool) bool {
	fd, err := unix.Open(path, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	return privateDarwinACL(uintptr(fd), parent)
}

// Darwin's fgetattrlist returns a kauth_filesec with zero or more kauth_ace
// records. On the shared parent, reject grants inheritable by logs or its files.
func privateDarwinACL(fd uintptr, parent bool) bool {
	const (
		fgetattrlist     = 228
		extendedSecurity = 0x00400000
		returnedAttrs    = 0x80000000
		reportFullSize   = 4
		inheritable      = 1<<5 | 1<<6 // KAUTH_ACE_FILE_INHERIT | KAUTH_ACE_DIRECTORY_INHERIT
	)
	// struct attrlist: bitmap count, reserved, then five attribute groups.
	attrs := [6]uint32{5, returnedAttrs | extendedSecurity}
	var data [4096]byte
	_, _, errno := unix.Syscall6(fgetattrlist, fd, uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&data)), uintptr(len(data)), reportFullSize, 0)
	const ref = 24 // length and attribute_set_t, followed by attrreference_t
	u32 := binary.NativeEndian.Uint32
	size := int(u32(data[:4]))
	if errno != 0 || size < ref || size > len(data) {
		return false
	}
	if u32(data[4:8])&extendedSecurity == 0 {
		return true
	}
	start := ref + int(int32(u32(data[ref:])))
	length := int(u32(data[ref+4:]))
	const header, entry = 44, 24
	if start < ref+8 || length < header || start+length > size {
		return false
	}
	acl := data[start : start+length]
	count := u32(acl[36:40])
	if u32(acl[:4]) != 0x012cc16d || count != 0xffffffff && uint64(count)*entry != uint64(length-header) {
		return false
	}
	if count != 0xffffffff {
		for ace := acl[header:]; len(ace) != 0; ace = ace[entry:] {
			flags := u32(ace[16:20])
			if flags&0xf == 1 && (!parent || flags&inheritable != 0) {
				return false
			}
		}
	}
	return true
}
