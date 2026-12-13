//go:build darwin || linux

package session

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

func mkdirTreeInputs(dir string) error {
	if runtime.GOOS == "darwin" && !privateTreeInputDirACL(filepath.Dir(dir), true) {
		return errTreeInputWrite
	}
	return os.Mkdir(dir, 0o700)
}

// Link installs the complete file exclusively. Drop the staging name before
// syncing the directory so the published file has just one link.
func publishTreeInput(tmp, path string) error {
	if err := os.Link(tmp, path); err != nil {
		return err
	}
	if err := os.Remove(tmp); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func checkTreeInputDir(path string, private bool) error {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return errTreeInputRead
	}
	if private && (stat.Mode&0o7777 != 0o700 || stat.Uid != uint32(os.Geteuid()) ||
		runtime.GOOS == "darwin" && !privateTreeInputDirACL(path, false)) {
		return errTreeInputRead
	}
	return nil
}

func isSingleLinkRegularFile(path string) (bool, error) {
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		return false, err
	}
	return stat.Mode&unix.S_IFMT == unix.S_IFREG && stat.Nlink == 1, nil
}

func openTreeInputFile(path string, create bool) (*os.File, error) {
	flags := unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	if create {
		flags |= os.O_CREATE | os.O_EXCL | os.O_WRONLY
	} else {
		// Reject devices and pipes before opening them.
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errTreeInputRead
		}
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if unix.Fstat(int(file.Fd()), &stat) != nil || stat.Mode != unix.S_IFREG|0o600 ||
		stat.Uid != uint32(os.Geteuid()) || stat.Nlink != 1 ||
		runtime.GOOS == "darwin" && !privateTreeInputACL(file.Fd(), false) {
		_ = file.Close()
		if create {
			_ = os.Remove(path)
		}
		return nil, errTreeInputRead
	}
	return file, nil
}

func privateTreeInputDirACL(path string, parent bool) bool {
	fd, err := unix.Open(path, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	return privateTreeInputACL(uintptr(fd), parent)
}

// Darwin ACL grants can bypass mode bits. On the tree itself only inherited
// grants can reach a newly created inputs directory or its files.
func privateTreeInputACL(fd uintptr, parent bool) bool {
	const (
		fgetattrlist     = 228
		extendedSecurity = 0x00400000
		returnedAttrs    = 0x80000000
		reportFullSize   = 4
		inheritable      = 1<<5 | 1<<6
	)
	attrs := [6]uint32{5, returnedAttrs | extendedSecurity}
	var data [4096]byte
	_, _, errno := unix.Syscall6(fgetattrlist, fd, uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&data)), uintptr(len(data)), reportFullSize, 0)
	const ref = 24 // byte count and attribute_set_t, then attrreference_t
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
	const header, entry = 44, 24 // kauth_filesec header and kauth_ace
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
