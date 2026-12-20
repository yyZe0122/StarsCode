package agentenv

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// ExecutableProbe reports only location evidence. It does not authorize launch.
type ExecutableProbe struct {
	State  string
	Reason string
}

// LocalCLI contains only public product identifiers, version evidence and
// fixed codes. SHA256 carries the native verification status on the wire.
type LocalCLI struct {
	Product        string
	InstallationID string `json:"-"`
	State          string
	Version        string
	SHA256         string
	Verification   string
	Reason         string
}

// VerifiedVersion reports the verified image or the protocol baseline.
// Package metadata alone cannot raise the verified version.
func (c LocalCLI) VerifiedVersion(claudeVersion string) string {
	if c.SHA256 == "match" && c.Version != "" {
		return c.Version
	}
	switch c.Product {
	case providerconfig.CodexDriver:
		return CodexVersion
	case providerconfig.ClaudeDriver:
		return claudeVersion
	case providerconfig.KimiCodeACPProfile:
		return kimiCodeVersion
	case providerconfig.AntigravityDriver:
		return AntigravityVersion
	}
	return ""
}

// ProbeExecutable takes a saved declaration and host-owned workspace exclusions.
// It never starts the program, reads version metadata or computes a digest.
func ProbeExecutable(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (ExecutableProbe, error) {
	_, probe := inspectLocation(ctx, instance, configDir, workspaces)
	if err := ctx.Err(); err != nil {
		return ExecutableProbe{}, err
	}
	return probe, nil
}

type inspectionDirs struct {
	config             string
	system, workspaces []string
}

func inspectionDirectories(ctx context.Context, configDir string, workspaces []string) (inspectionDirs, error) {
	var dirs inspectionDirs
	var err error
	if configDir != "" {
		dirs.config, err = realDirectory(configDir)
		if err != nil {
			return dirs, err
		}
	}
	dirs.system, err = resolvedSystemDirectories()
	if err != nil {
		return dirs, err
	}
	for _, workspace := range workspaces {
		if err := ctx.Err(); err != nil {
			return dirs, err
		}
		dir, err := realDirectory(workspace)
		if err != nil {
			return dirs, err
		}
		dirs.workspaces = append(dirs.workspaces, dir)
	}
	return dirs, nil
}

func (dirs inspectionDirs) blocked() []string {
	blocked := append(dirs.system, dirs.workspaces...)
	if dirs.config != "" {
		blocked = append(blocked, filepath.Join(dirs.config, "platform", "v2", "auth"))
	}
	return blocked
}

func inspectLocation(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (string, ExecutableProbe) {
	switch instance.Driver() {
	case providerconfig.CodexDriver, providerconfig.ClaudeDriver, providerconfig.AntigravityDriver:
	case providerconfig.ACPDriver:
		if _, supported := DescribeACPProfile(instance.ACPProfile()); !supported {
			return "", ExecutableProbe{"unsupported", "unsupported_profile"}
		}
	default:
		return "", ExecutableProbe{"unsupported", "unsupported_driver"}
	}
	unknown := ExecutableProbe{"unknown", "executable_unknown"}
	if ctx.Err() != nil || configDir == "" {
		return "", unknown
	}
	dirs, err := inspectionDirectories(ctx, configDir, workspaces)
	if err != nil {
		return "", unknown
	}
	blocked := dirs.blocked()
	if instance.AuthMode() == "local" && instance.ACPProfile() != providerconfig.LocalCommandACPProfile {
		login, err := localProfile(instance)
		if err != nil {
			return "", unknown
		}
		blocked = append(blocked, login.root)
	}
	_, program, err := locateExecutable(ctx, instance, blocked, nil)
	if err == nil {
		return program, ExecutableProbe{State: "ok"}
	}
	if missingExecutable(err) {
		return "", ExecutableProbe{"failed", "executable_missing"}
	}
	return "", ExecutableProbe{"failed", "executable_unsafe"}
}

// CheckLocalCLI uses the same exclusions as ProbeExecutable. A signed Windows
// CLI may be asked for its version without access to the instance environment.
func CheckLocalCLI(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (LocalCLI, error) {
	if instance.ACPProfile() == providerconfig.LocalCommandACPProfile {
		// A host contract has no upstream release or pinned CLI version.
		if err := ctx.Err(); err != nil {
			return LocalCLI{}, err
		}
		return LocalCLI{State: "unsupported", SHA256: "not_applicable", Reason: "unsupported_profile"}, nil
	}
	program, probe := inspectLocation(ctx, instance, configDir, workspaces)
	if err := ctx.Err(); err != nil {
		return LocalCLI{}, err
	}
	local := LocalCLI{Product: officialProduct(instance), State: probe.State, SHA256: "not_applicable", Reason: probe.Reason}
	reportDigest := local.Product == providerconfig.KimiCodeACPProfile || instance.AuthMode() == "local" && local.Product != ""
	if reportDigest {
		local.SHA256 = "unknown"
	}
	if probe.State != "ok" {
		switch probe.Reason {
		case "executable_missing":
			local.State = "missing"
		case "executable_unsafe":
			local.State = "unsafe"
		}
		return local, nil
	}
	if reportDigest || runtime.GOOS == "windows" {
		check, err := inspectNativeImage(ctx, local.Product, program)
		local.Verification = check.verification
		switch err {
		case ErrInstallationBusy, ErrRuntimeDirectory:
			return LocalCLI{}, err
		case nil:
			local.State, local.Version, local.SHA256 = "detected", InspectionVersion(check.version), "match"
			if instance.AuthMode() == "local" && providerconfig.OfficialEffortDriver(local.Product) {
				local.InstallationID = ProgramID(local.Product, program, check.version)
			}
		case errNativeVersion:
			return LocalCLI{}, launchError(instance, "executable", err)
		case errNativeMismatch:
			if reportDigest {
				local.State, local.SHA256, local.Reason = "unknown", "mismatch", "sha256_mismatch"
			}
		case errNativePlatform:
			local.State, local.SHA256, local.Reason = "unsupported", "unsupported_platform", "unsupported_platform"
		default:
			local.State, local.SHA256, local.Reason = "unknown", "unknown", "sha256_unknown"
		}
	}
	if local.SHA256 == "not_applicable" {
		local.Version = installedPackageVersion(ctx, local.Product, program)
		if local.Version == "" {
			local.State, local.Reason = "unknown", "version_unknown"
		} else {
			local.State = "detected"
		}
	}
	if err := ctx.Err(); err != nil {
		return LocalCLI{}, err
	}
	return local, nil
}

type inspectionReader struct {
	ctx context.Context
	src io.Reader
}

func (r inspectionReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

var packageVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// An npm package must explicitly export this resolved file as the product's
// command. Compare the manifest entry as data, never follow a path from it.
func installedPackageVersion(ctx context.Context, product, program string) string {
	name := "@openai/codex"
	if product == providerconfig.ClaudeDriver {
		name = "@anthropic-ai/claude-code"
	}
	dir, entry := filepath.Dir(program), filepath.Base(program)
	manifest := filepath.Join(dir, "package.json")
	info, err := os.Lstat(manifest)
	if errors.Is(err, os.ErrNotExist) && filepath.Base(dir) == "bin" {
		entry = "bin/" + entry
		manifest = filepath.Join(filepath.Dir(dir), "package.json")
		info, err = os.Lstat(manifest)
	}
	const limit = 64 << 10
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return ""
	}
	file, err := os.Open(manifest)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(inspectionReader{ctx, file}, limit+1))
	// Use the strict object decoder to reject ambiguous duplicate fields.
	var fields providerconfig.Fields
	if err != nil || len(data) > limit || fields.UnmarshalJSON(data) != nil || fields["name"] != name {
		return ""
	}
	bin, _ := fields["bin"].(providerconfig.Fields)
	target, _ := bin[product].(string)
	version, _ := fields["version"].(string)
	if strings.TrimPrefix(target, "./") != entry || len(version) > 512 || !packageVersion.MatchString(version) {
		return ""
	}
	return version
}
