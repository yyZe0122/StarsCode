package session

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const treeInputShare = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func treeInputSecurity(flags string) (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;" + flags + ";FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd,
	}, nil
}

func mkdirTreeInputs(dir string) error {
	staged := filepath.Join(filepath.Dir(dir), ".inputs-"+rand.Text())
	name, err := windowsPath(staged)
	if err != nil {
		return err
	}
	sa, err := treeInputSecurity("OICI")
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(name, sa); err != nil {
		return err
	}
	if err := publishDir(staged, dir); err != nil {
		_ = os.Remove(staged)
		return err
	}
	return nil
}

// The existing same-volume move uses WRITE_THROUGH without REPLACE_EXISTING.
func publishTreeInput(tmp, path string) error { return publishDir(tmp, path) }

func checkTreeInputDir(path string, private bool) error {
	name, err := windowsPath(path)
	if err != nil {
		return err
	}
	access := uint32(windows.FILE_READ_ATTRIBUTES)
	if private {
		access |= windows.READ_CONTROL
	}
	h, err := windows.CreateFile(name, access, treeInputShare, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY ||
		private && !privateTreeInputDACL(h, true) {
		return errTreeInputRead
	}
	return nil
}

func isSingleLinkRegularFile(path string) (bool, error) {
	name, err := windowsPath(path)
	if err != nil {
		return false, err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, treeInputShare, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_DISK {
		return false, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return false, err
	}
	return info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) == 0 &&
		info.NumberOfLinks == 1, nil
}

func openTreeInputFile(path string, create bool) (*os.File, error) {
	name, err := windowsPath(path)
	if err != nil {
		return nil, err
	}
	var sa *windows.SecurityAttributes
	access, disposition := uint32(windows.GENERIC_READ), uint32(windows.OPEN_EXISTING)
	if create {
		sa, err = treeInputSecurity("")
		if err != nil {
			return nil, err
		}
		access |= windows.GENERIC_WRITE
		disposition = windows.CREATE_NEW
	}
	h, err := windows.CreateFile(name, access, treeInputShare, sa, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_DISK || windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		info.NumberOfLinks != 1 || !privateTreeInputDACL(h, false) {
		_ = windows.CloseHandle(h)
		if create {
			_ = os.Remove(path)
		}
		return nil, errTreeInputRead
	}
	return os.NewFile(uintptr(h), path), nil
}

func privateTreeInputDACL(h windows.Handle, dir bool) bool {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !user.User.Sid.Equals(owner) {
		return false
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 1 {
		return false
	}
	const fullAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
	var flags uint8
	if dir {
		flags = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	return windows.GetAce(dacl, 0, &ace) == nil && ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE &&
		ace.Header.AceFlags == flags && ace.Mask == fullAccess &&
		user.User.Sid.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart)))
}
