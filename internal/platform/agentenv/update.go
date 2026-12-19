package agentenv

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const codexPackage = "@openai/codex"

// UpdateCandidate is private evidence, never a wire request. Only the fixed
// Windows x64 npm layout has a supported multi-version upgrade path.
type UpdateCandidate struct {
	Key, Product, Source, Version, SHA256, Target, Reason string
	path, prefix, node, npm                               string
}

// InstallationKey identifies the resolved installation, independent of its
// current image. Discovery IDs deliberately include a release and cannot be used.
func InstallationKey(path string) string {
	if runtime.GOOS == "windows" {
		path = strings.ToLower(filepath.Clean(path))
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
}

func InspectUpdate(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) UpdateCandidate {
	v := UpdateCandidate{Product: officialProduct(instance), Source: "unknown", SHA256: "unknown",
		Key: InstallationKey("unresolved:" + instance.ID())}
	if instance.Driver() == providerconfig.ACPDriver && instance.ACPProfile() != providerconfig.KimiCodeACPProfile {
		v.Product, v.Reason, v.SHA256 = "acp", "unsupported", "not_applicable"
		return v
	}
	path, probe := inspectLocation(ctx, instance, configDir, workspaces)
	if path == "" {
		v.Reason = "unverified"
		switch probe.Reason {
		case "executable_missing":
			v.Reason = "missing"
		case "executable_unsafe":
			v.Reason = "unsafe"
		}
		return v
	}
	v.path, v.Key, v.Source = path, InstallationKey(path), "path"
	if filepath.IsAbs(instance.Executable()) {
		v.Source = "configured"
	}
	if strings.EqualFold(filepath.Base(filepath.Dir(path)), "resources") {
		v.Source = "desktop"
	}
	version, err := nativeVersion(ctx, v.Product, path)
	if err != nil {
		switch err {
		case errNativePlatform:
			v.Reason, v.SHA256 = "unsupported", "unsupported_platform"
		case errNativeMismatch:
			v.Reason, v.SHA256 = "digest_mismatch", "mismatch"
		default:
			v.Reason = "unverified"
		}
		return v
	}
	v.Version, v.SHA256 = version, "match"
	switch {
	case v.Source == "desktop":
		v.Reason = "desktop_bundle"
	case v.Product != providerconfig.CodexDriver || runtime.GOOS != "windows" || runtime.GOARCH != "amd64":
		v.Reason = "fixed_version"
	default:
		v.inspectNPM(ctx, configDir, workspaces)
		if instance.AuthMode() != "local" {
			v.Reason, v.Target = "fixed_version", ""
		}
	}
	v.Version = InspectionVersion(version)
	return v
}

func directRegular(path string) bool {
	real, err := pathsecurity.RealPath(path)
	if err != nil || !strings.EqualFold(path, real) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func packageManifest(dir string) providerconfig.Fields {
	path := filepath.Join(dir, "package.json")
	if !directRegular(path) {
		return nil
	}
	data, err := readPolicyFile(policyFile{path: path, required: true})
	var fields providerconfig.Fields
	if err != nil || fields.UnmarshalJSON(data) != nil {
		return nil
	}
	return fields
}

// Verify both package manifests and their exact relationship to the native
// executable. A PATH shim, app bundle or a package under a project never qualifies.
func (v *UpdateCandidate) inspectNPM(ctx context.Context, configDir string, workspaces []string) {
	v.Reason = "unconfirmed_source"
	prefix, nodeDir := npmLocations()
	pkg := filepath.Join(prefix, "node_modules", "@openai", "codex")
	platform := filepath.Join(pkg, "node_modules", "@openai", "codex-win32-x64")
	program := filepath.Join(platform, "vendor", "x86_64-pc-windows-msvc", "bin", "codex.exe")
	if !filepath.IsAbs(prefix) || !strings.EqualFold(program, v.path) {
		return
	}
	root, native := packageManifest(pkg), packageManifest(platform)
	bin, _ := root["bin"].(providerconfig.Fields)
	optional, _ := root["optionalDependencies"].(providerconfig.Fields)
	if root["name"] != codexPackage || root["version"] != v.Version || bin["codex"] != "bin/codex.js" ||
		!directRegular(filepath.Join(pkg, "bin", "codex.js")) ||
		optional["@openai/codex-win32-x64"] != "npm:"+codexPackage+"@"+v.Version+"-win32-x64" ||
		native["name"] != codexPackage || native["version"] != v.Version+"-win32-x64" {
		return
	}
	v.Source = "npm"
	if v.Version == codexWindowsVersion {
		v.Reason, v.Target = "current", codexWindowsVersion
		return
	}
	// Only offer a replacement for approved source versions, never a downgrade.
	if v.Version != CodexVersion && v.Version != codex1771Version {
		v.Reason = "fixed_version"
		return
	}
	v.Reason, v.Target = "npm_unavailable", codexWindowsVersion
	dirs, err := inspectionDirectories(ctx, configDir, workspaces)
	if err != nil || forbiddenProgramPath(prefix, dirs.blocked()) != nil || contains(dirs.config, prefix) || contains(prefix, dirs.config) {
		return
	}
	for _, workspace := range workspaces {
		if contains(prefix, workspace) {
			return
		}
	}
	if !filepath.IsAbs(nodeDir) || contains(dirs.config, nodeDir) {
		return
	}
	node := filepath.Join(nodeDir, "node.exe")
	npmDir := filepath.Join(nodeDir, "node_modules", "npm")
	npm := filepath.Join(npmDir, "bin", "npm-cli.js")
	file, err := checkExecutable(node, dirs.blocked())
	if err != nil || !strings.EqualFold(file.path, node) || !directRegular(npm) || packageManifest(npmDir)["name"] != "npm" {
		return
	}
	v.node, v.npm, v.prefix, v.Reason = node, npm, prefix, "supported_target"
}

// Apply runs the verified npm entry point directly without a shell, user
// npmrc, inherited Node options, provider secrets or lifecycle scripts.
func (v UpdateCandidate) Apply(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (reason string, started bool) {
	if v.Reason != "supported_target" || v.Target != codexWindowsVersion || v.node == "" {
		return "unverified", false
	}
	dirs, err := inspectionDirectories(ctx, configDir, workspaces)
	if err != nil {
		return "unsafe", false
	}
	policy, err := currentUserDirectories()
	if err != nil {
		return "unsafe", false
	}
	root, cleanup, err := policy.queryRoot(ctx, instance, dirs)
	if err != nil {
		return "unsafe", false
	}
	defer cleanup()
	home, tmp := filepath.Join(root, "home"), filepath.Join(root, "tmp")
	env, err := appendSystemEnv([]string{"HOME=" + home, "USERPROFILE=" + home, "APPDATA=" + filepath.Join(root, "appdata"),
		"LOCALAPPDATA=" + filepath.Join(root, "localappdata"), "TEMP=" + tmp, "TMP=" + tmp, "PATH=" + filepath.Dir(v.node)})
	if err != nil {
		return "unsafe", false
	}
	cmd := exec.Command(v.node, v.npm, "install", "-g", codexPackage+"@"+codexWindowsVersion,
		"--prefix="+v.prefix, "--registry=https://registry.npmjs.org/", "--ignore-scripts", "--no-audit", "--no-fund",
		"--include=optional", "--fetch-retries=0", "--userconfig="+filepath.Join(home, "user.npmrc"),
		"--globalconfig="+filepath.Join(home, "global.npmrc"), "--cache="+filepath.Join(root, "cache"))
	cmd.Env, cmd.Dir = env, filepath.Join(root, "cwd")
	if ctx.Err() != nil {
		return "cancelled", false
	}
	if programInUse(v.path) {
		return "installation_busy", false
	}
	if ctx.Err() != nil {
		return "cancelled", false
	}
	p, err := proctree.StartTracked(cmd)
	if err != nil {
		return "process_start", false
	}
	_, waitErr := p.WaitContext(ctx)
	teardown, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
	defer stop()
	if result := p.TerminateContext(teardown); result.Err != nil {
		return "unverified", true
	}
	if waitErr != nil {
		return "process_exit", true
	}
	return "", true
}
