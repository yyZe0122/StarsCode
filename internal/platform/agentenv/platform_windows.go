package agentenv

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"golang.org/x/sys/windows"
)

const directoryAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff

type directoryPolicy struct {
	user         *windows.SID
	security     *windows.SECURITY_DESCRIPTOR
	codexRuntime []launchDirectory
}

func currentUserDirectories() (directoryPolicy, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return directoryPolicy{}, err
	}
	sid := user.User.Sid.String()
	security, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	return directoryPolicy{user: user.User.Sid, security: security}, err
}

func (p *directoryPolicy) allowCodexSandbox(dirs []launchDirectory) {
	p.codexRuntime = dirs
}

func (p directoryPolicy) isCodexRuntime(entry launchDirectory) bool {
	return slices.Contains(p.codexRuntime, entry)
}

func (p directoryPolicy) createPrivateDirectory(path string) error {
	name, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(path))
	if err != nil {
		return err
	}
	return windows.CreateDirectory(name, &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: p.security,
	})
}

func (p directoryPolicy) checkDirectory(path string, private bool) error {
	return p.checkDirectoryDACL(path, private, false)
}

func (p directoryPolicy) checkProductDirectory(path string) error {
	return p.checkDirectoryDACL(path, true, true)
}

func (p directoryPolicy) checkDirectoryDACL(path string, private, allowInherited bool) error {
	access := uint32(windows.FILE_READ_ATTRIBUTES)
	if private {
		access |= windows.READ_CONTROL
	}
	handle, info, err := openDirectEntry(path, access)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return errors.New("expected a directory")
	}
	if !private {
		return nil
	}
	sd, dacl, err := p.ownedDACL(handle, false)
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	withSandbox := !allowInherited && dacl.AceCount == 2 && p.isCodexRuntime(launchDirectory{path, private})
	if (dacl.AceCount != 1 && !withSandbox) || (!allowInherited && control&windows.SE_DACL_PROTECTED == 0) {
		return errors.New("directory requires a private DACL granting access only to the current user SID")
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		return err
	}
	if withSandbox {
		var sandbox *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, 1, &sandbox); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && ace.Mask != directoryAccess {
			ace, sandbox = sandbox, ace
		}
		if !codexSandboxACE(sandbox) {
			return ErrRuntimeDirectory
		}
	}
	flags := ace.Header.AceFlags
	if allowInherited {
		flags &^= windows.INHERITED_ACE
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || flags != windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE ||
		ace.Mask != directoryAccess || !p.user.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
		return errors.New("directory requires an inheritable full-access ACE for the current user SID")
	}
	return nil
}

func codexSandboxACE(ace *windows.ACCESS_ALLOWED_ACE) bool {
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
		ace.Header.AceFlags != windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE ||
		ace.Mask != windows.FILE_GENERIC_READ|windows.FILE_GENERIC_EXECUTE {
		return false
	}
	// Qualify the account on this machine so a domain group cannot substitute.
	machine, err := windows.ComputerName()
	if err != nil {
		return false
	}
	group, domain, kind, err := windows.LookupSID("", machine+`\CodexSandboxUsers`)
	return err == nil && kind == windows.SidTypeAlias && strings.EqualFold(domain, machine) &&
		group.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart)))
}

func (p directoryPolicy) checkOAuthLock(path string) error {
	if strings.HasSuffix(path, ".lock") {
		return p.checkProductDirectory(path)
	}
	return p.checkCredential(path)
}

func (p directoryPolicy) checkCredential(path string) error {
	handle, info, err := openDirectEntry(path, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 || info.NumberOfLinks != 1 {
		return errors.New("expected an unlinked regular authentication file")
	}
	_, dacl, err := p.ownedDACL(handle, false)
	if err != nil {
		return err
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 ||
			ace.Mask == 0 || !p.user.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
			return errors.New("authentication file DACL must grant access only to the current user SID")
		}
	}
	return nil
}

// Windows can create the user's profile directory as SYSTEM. Only that
// OS-identified parent may have this owner, never a product's login data.
func (p directoryPolicy) checkLocalHome(path string) error {
	profile, err := windows.KnownFolderPath(windows.FOLDERID_Profile, windows.KF_FLAG_DEFAULT)
	if err != nil || !strings.EqualFold(filepath.Clean(path), profile) {
		return errors.New("cannot verify the current Windows user profile")
	}
	return p.checkLocalAccess(path, true, true)
}

func (p directoryPolicy) checkLocalEntry(path string, dir bool) error {
	return p.checkLocalAccess(path, dir, false)
}

// A normal profile inherits access for SYSTEM and local administrators.
func (p directoryPolicy) checkLocalAccess(path string, dir, profileHome bool) error {
	handle, info, err := openDirectEntry(path, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || !dir && info.NumberOfLinks != 1 {
		return errors.New("unexpected local authentication entry type or link")
	}
	_, acl, err := p.ownedDACL(handle, profileHome)
	if err != nil {
		return err
	}
	const deleteChild = 0x0040
	const writes = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES |
		deleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return errors.New("unsupported local authentication access rule")
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Mask&writes != 0 && !p.user.Equals(sid) && !sid.IsWellKnown(windows.WinLocalSystemSid) && !sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
			return errors.New("untrusted write access to local authentication entry")
		}
	}
	return nil
}

func (p directoryPolicy) ownedDACL(handle windows.Handle, profileHome bool) (*windows.SECURITY_DESCRIPTOR, *windows.ACL, error) {
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, nil, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, nil, err
	}
	if owner == nil || !p.user.Equals(owner) && !(profileHome && owner.IsWellKnown(windows.WinLocalSystemSid)) {
		return nil, nil, errors.New("owner does not match the current user SID")
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, nil, err
	}
	if dacl == nil || dacl.AceCount == 0 {
		return nil, nil, errors.New("entry requires a nonempty DACL")
	}
	return sd, dacl, nil
}

func openDirectEntry(path string, access uint32) (windows.Handle, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	name, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(path))
	if err != nil {
		return windows.InvalidHandle, info, err
	}
	handle, err := windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return windows.InvalidHandle, info, err
	}
	err = windows.GetFileInformationByHandle(handle, &info)
	if err == nil && info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		err = errors.New("links and redirected entries are not allowed")
	}
	if err != nil {
		_ = windows.CloseHandle(handle)
		return windows.InvalidHandle, info, err
	}
	return handle, info, nil
}

// Windows CLIs often find their sign-in state through UserConfigDir or
// UserCacheDir. Use the OS folders, independent of inherited overrides.
func localCommandDataEnv() ([]string, error) {
	roaming, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return nil, err
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return nil, err
	}
	return []string{"APPDATA=" + roaming, "LOCALAPPDATA=" + local}, nil
}

func appendSystemEnv(env []string) ([]string, error) {
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return nil, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	return append(env, "SystemRoot="+root, "ComSpec="+filepath.Join(system, "cmd.exe"), "PATHEXT=.EXE"), nil
}

var getBinaryType = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetBinaryTypeW")

func checkProgramFile(path, real string, _ os.FileInfo) ([]string, error) {
	if !strings.EqualFold(filepath.Ext(path), ".exe") || !strings.EqualFold(filepath.Ext(real), ".exe") {
		return nil, errors.New("requires a directly executable Windows .exe file")
	}
	name, err := windows.UTF16PtrFromString(pathsecurity.Win32Path(real))
	if err != nil {
		return nil, err
	}
	const (
		windows32Bit = 0 // SCS_32BIT_BINARY
		windows64Bit = 6 // SCS_64BIT_BINARY
	)
	var binaryType uint32
	ok, _, _ := getBinaryType.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&binaryType)))
	if ok == 0 || (binaryType != windows32Bit && binaryType != windows64Bit) {
		return nil, errors.New("file is not a Windows executable image")
	}
	return nil, nil
}
