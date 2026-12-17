package agentenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"golang.org/x/sys/windows"
)

// Only fixed native layouts are eligible. Never evaluate a shim or consult
// package scripts, npm configuration or an arbitrary install prefix.
func fixedInstallations(instance providerconfig.OfficialInstance, directories, blocked []string, all bool) []installation {
	product := instance.Driver()
	var programs, desktops []installation
	add := func(source, path string) {
		if filepath.IsAbs(path) {
			programs = append(programs, installation{path: path, source: source})
		}
	}
	local := os.Getenv("LOCALAPPDATA")
	switch product {
	case providerconfig.CodexDriver, providerconfig.ClaudeDriver:
		arch, target := "x64", "x86_64-pc-windows-msvc"
		if runtime.GOARCH == "arm64" {
			arch, target = "arm64", "aarch64-pc-windows-msvc"
		}
		prefixes := directories
		if roaming := os.Getenv("APPDATA"); filepath.IsAbs(roaming) {
			prefixes = append(prefixes, filepath.Join(roaming, "npm"))
		}
		for _, prefix := range prefixes {
			scope := filepath.Join(prefix, "node_modules", "@openai")
			name, bin := "codex", filepath.Join("codex-win32-"+arch, "vendor", target, "bin", "codex.exe")
			if product == providerconfig.ClaudeDriver {
				scope = filepath.Join(prefix, "node_modules", "@anthropic-ai")
				name, bin = "claude-code", filepath.Join("claude-code-win32-"+arch, "claude.exe")
				add("npm", filepath.Join(scope, name, "bin", "claude.exe"))
			}
			add("npm", filepath.Join(scope, name, "node_modules", filepath.Base(scope), bin))
			add("npm", filepath.Join(scope, bin))
		}
		if product == providerconfig.CodexDriver {
			add("standalone", filepath.Join(local, "OpenAI", "Codex", "bin", "codex.exe"))
		} else if home, err := os.UserHomeDir(); err == nil {
			add("standalone", filepath.Join(home, ".local", "bin", "claude.exe"))
			add("standalone", filepath.Join(home, ".local", "share", "claude", "versions", ClaudeVersion+".exe"))
		}
	case providerconfig.AntigravityDriver:
		add("standalone", filepath.Join(local, "agy", "bin", "agy.exe"))
		add("standalone", filepath.Join(local, "agy", "bin", "antigravity.exe"))
	}

	// A registered package is sufficient evidence of a GUI installation.
	// Only a separate, digest-pinned CLI can become an executable candidate.
	desktop := func(gui, version string) {
		cli := filepath.Join(filepath.Dir(gui), "resources", instance.Executable()+".exe")
		if _, err := os.Lstat(cli); !errors.Is(err, os.ErrNotExist) {
			programs = append(programs, installation{path: cli, source: "desktop", appVersion: version})
		} else if all {
			desktops = append(desktops, installation{path: gui, source: "desktop", state: "gui_only", appVersion: version})
		}
	}
	for _, pkg := range registeredPackages(product) {
		desktop(filepath.Join(pkg.root, "app", product+".exe"), pkg.version)
	}
	for _, gui := range desktopPaths(product) {
		if _, err := os.Lstat(gui); err != nil {
			continue
		}
		file, err := checkExecutable(gui, blocked)
		if err != nil || !strings.EqualFold(gui, file.path) {
			continue
		}
		var version string
		if all {
			version = desktopVersion(file.path)
		}
		desktop(file.path, version)
	}
	return append(programs, desktops...)
}

func desktopPaths(product string) []string {
	local := os.Getenv("LOCALAPPDATA")
	var paths []string
	if filepath.IsAbs(local) {
		switch product {
		case providerconfig.CodexDriver:
			paths = append(paths, filepath.Join(local, "OpenAI", "Codex", "Codex.exe"))
		case providerconfig.ClaudeDriver:
			paths = append(paths, filepath.Join(local, "AnthropicClaude", "Claude.exe"))
		}
	}
	for _, base := range []string{filepath.Join(local, "Programs"), os.Getenv("ProgramFiles")} {
		if !filepath.IsAbs(base) {
			continue
		}
		paths = append(paths, filepath.Join(base, product, product+".exe"))
		if product == providerconfig.AntigravityDriver {
			paths = append(paths, filepath.Join(base, "Antigravity IDE", "Antigravity IDE.exe"),
				filepath.Join(base, "Antigravity IDE", "Antigravity.exe"))
		}
	}
	return paths
}

type desktopPackage struct {
	root, version string
}

var (
	packageKernel       = windows.NewLazySystemDLL("kernel32.dll")
	getPackagesByFamily = packageKernel.NewProc("GetPackagesByPackageFamily")
	getPackagePath      = packageKernel.NewProc("GetPackagePathByFullName")
)

// Limit package discovery to the current user's registrations for a fixed
// family. WindowsApps is protected and is never enumerated.
func registeredPackages(product string) []desktopPackage {
	var family string
	switch product {
	case providerconfig.CodexDriver:
		family = "OpenAI.Codex_2p2nqsd0c76g0"
	case providerconfig.ClaudeDriver:
		family = "Claude_pzs8sxrjxfjjc"
	default:
		return nil
	}
	if getPackagesByFamily.Find() != nil || getPackagePath.Find() != nil {
		return nil
	}
	name, _ := windows.UTF16PtrFromString(family)
	var names [maxInstallations]*uint16
	var buffer [maxInstallations * 128]uint16
	count, size := uint32(len(names)), uint32(len(buffer))
	status, _, _ := getPackagesByFamily.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&names[0])), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&buffer[0])))
	if status != 0 {
		return nil
	}
	var result []desktopPackage
	for _, ptr := range names[:count] {
		fullName := windows.UTF16PtrToString(ptr)
		parts := strings.Split(fullName, "_")
		if len(parts) != 5 || parts[0]+"_"+parts[4] != family || parts[3] != "" {
			continue
		}
		var path [32768]uint16
		length := uint32(len(path))
		status, _, _ := getPackagePath.Call(uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&path[0])))
		root := windows.UTF16ToString(path[:])
		if status == 0 && filepath.IsAbs(root) && strings.EqualFold(filepath.Base(root), fullName) &&
			strings.EqualFold(filepath.Base(filepath.Dir(root)), "WindowsApps") {
			result = append(result, desktopPackage{root, parts[1]})
		}
	}
	return result
}

func registeredCodexCLI(path string) bool {
	for _, pkg := range registeredPackages(providerconfig.CodexDriver) {
		if pkg.version == "26.1209.2770.0" && strings.EqualFold(path, filepath.Join(pkg.root, "app", "resources", "codex.exe")) {
			return true
		}
	}
	return false
}

func installationCache() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
}

func lockInstallation(file *os.File, exclusive bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return ErrInstallationBusy
	}
	return err
}

func unlockInstallation(file *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &windows.Overlapped{})
	_ = file.Close()
}

func npmLocations() (prefix, nodeDir string) {
	roaming, err := windows.KnownFolderPath(windows.FOLDERID_RoamingAppData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", ""
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", ""
	}
	return filepath.Join(roaming, "npm"), filepath.Join(programs, "nodejs")
}

// Core leases cover pending launches. Check other running copies too, including
// a CLI launched by a terminal or another Core sharing the global npm prefix.
func programInUse(path string) bool {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return true
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(path)) {
			continue
		}
		h, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if openErr != nil {
			return true
		}
		var buf [32768]uint16
		n := uint32(len(buf))
		queryErr := windows.QueryFullProcessImageName(h, 0, &buf[0], &n)
		windows.CloseHandle(h)
		if queryErr != nil {
			return true
		}
		image, resolveErr := pathsecurity.RealPath(windows.UTF16ToString(buf[:n]))
		if resolveErr != nil || strings.EqualFold(image, path) {
			return true
		}
	}
	return !errors.Is(err, windows.ERROR_NO_MORE_FILES)
}

// Version resources are display metadata only. They never authorize a CLI.
func desktopVersion(path string) string {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 || size > 1<<20 {
		return ""
	}
	data := make([]byte, size)
	block := unsafe.Pointer(&data[0])
	if windows.GetFileVersionInfo(path, 0, size, block) != nil {
		return ""
	}
	var info *windows.VS_FIXEDFILEINFO
	var length uint32
	if windows.VerQueryValue(block, "\\", unsafe.Pointer(&info), &length) != nil ||
		uintptr(length) < unsafe.Sizeof(*info) || info == nil || info.Signature != 0xfeef04bd {
		return ""
	}
	major, minor := info.ProductVersionMS, info.ProductVersionLS
	if major == 0 && minor == 0 {
		major, minor = info.FileVersionMS, info.FileVersionLS
	}
	version := fmt.Sprintf("%d.%d.%d", major>>16, major&0xffff, minor>>16)
	if revision := minor & 0xffff; revision != 0 {
		version += fmt.Sprintf(".%d", revision)
	}
	return version
}
