package diagnostics

import (
	"os"
	"unsafe"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"golang.org/x/sys/windows"
)

const logShare = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func logSecurity(flags string) (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;" + flags + ";FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func mkdirLogs(path string) error {
	name, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(path))
	if err != nil {
		return err
	}
	sa, err := logSecurity("OICI")
	if err != nil {
		return err
	}
	return windows.CreateDirectory(name, sa)
}

func checkLogDir(path string, private bool) error {
	name, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(path))
	if err != nil {
		return err
	}
	access := uint32(windows.FILE_READ_ATTRIBUTES)
	if private {
		access |= windows.READ_CONTROL
	}
	h, err := windows.CreateFile(name, access, logShare, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY ||
		private && !privateLogDACL(h, true) {
		return errLogFiles
	}
	return nil
}

func openLogFile(path string, flags int) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(path))
	if err != nil {
		return nil, err
	}
	access, disposition := uint32(windows.GENERIC_READ), uint32(windows.OPEN_EXISTING)
	if flags&os.O_RDWR != 0 {
		access |= windows.GENERIC_WRITE
	}
	var sa *windows.SecurityAttributes
	if flags&os.O_CREATE != 0 {
		sa, err = logSecurity("")
		if err != nil {
			return nil, err
		}
		disposition = windows.OPEN_ALWAYS
		if flags&os.O_EXCL != 0 {
			disposition = windows.CREATE_NEW
		}
	}
	h, err := windows.CreateFile(name, access, logShare, sa, disposition, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_DISK || windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		!privateLogDACL(h, false) {
		_ = windows.CloseHandle(h)
		return nil, errLogFiles
	}
	return os.NewFile(uintptr(h), path), nil
}

func privateLogDACL(h windows.Handle, dir bool) bool {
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
	if err != nil || dir && control&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount != 1 {
		return false
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	return windows.GetAce(dacl, 0, &ace) == nil && ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE &&
		ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 && ace.Mask != 0 &&
		user.User.Sid.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart)))
}

func lockWriter(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}

func unlockWriter(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
}
