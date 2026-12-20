package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"

	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/version"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func verifyDesktopPeer(ep endpoint.Endpoint, conn net.Conn) bool {
	if runtime.GOARCH != "amd64" {
		return false
	}
	peer, ok := ep.OpenClientProcess(conn)
	if !ok {
		return false
	}
	defer windows.CloseHandle(peer)
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return false
	}
	dir := filepath.Join(local, "Programs", "StarsCode Desktop")
	const uninstall = `Software\Microsoft\Windows\CurrentVersion\Uninstall\StarsCodeDesktop`
	key, err := registry.OpenKey(registry.CURRENT_USER, uninstall, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer key.Close()
	registered := func(name, value string) bool {
		// Match the complete terminated REG_SZ, including its length.
		wide, err := windows.UTF16FromString(value)
		if err != nil {
			return false
		}
		want, err := binary.Append(nil, binary.LittleEndian, wide)
		if err != nil {
			return false
		}
		buf := make([]byte, len(want))
		n, typ, err := key.GetValue(name, buf)
		return err == nil && typ == registry.SZ && n == len(want) && bytes.Equal(buf, want)
	}
	if !pairedInstallation(dir, processImage(peer), processImage(windows.CurrentProcess()), version.Version, registered) {
		return false
	}
	state, err := windows.WaitForSingleObject(peer, 0)
	return err == nil && state == uint32(windows.WAIT_TIMEOUT)
}

func processImage(process windows.Handle) string {
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(process, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func pairedInstallation(dir, desktop, core, current string, registered func(string, string) bool) bool {
	if desktop != filepath.Join(dir, "starscode-desktop.exe") || core != filepath.Join(dir, "starscode.exe") {
		return false
	}
	stable, _ := regexp.MatchString(`^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}$`, current)
	if !stable || !registered("InstallLocation", dir) || !registered("DisplayVersion", current) {
		return false
	}
	attr, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(dir))
	if err != nil || attr&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return false
	}
	// Keep both files protected from writes and deletion while checking the pair.
	for _, file := range []struct{ path, key string }{{desktop, "UpdateDesktopSHA256"}, {core, "UpdateCoreSHA256"}} {
		h, err := windows.CreateFile(windows.StringToUTF16Ptr(file.path), windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if err != nil {
			return false
		}
		f := os.NewFile(uintptr(h), file.path)
		defer f.Close()
		var info windows.ByHandleFileInformation
		kind, err := windows.GetFileType(h)
		if err != nil || kind != windows.FILE_TYPE_DISK || windows.GetFileInformationByHandle(h, &info) != nil ||
			info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
			return false
		}
		hash := sha256.New()
		n, err := io.Copy(hash, f)
		if err != nil || n == 0 || !registered(file.key, hex.EncodeToString(hash.Sum(nil))) {
			return false
		}
	}
	return true
}
