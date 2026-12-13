package agentenv

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// ExecutableProbe reports only location evidence. It does not authorize launch.
type ExecutableProbe struct {
	State  string
	Reason string
}

// LocalCLI contains only public product identifiers, version evidence and
// fixed codes. SHA256 is a comparison status, never the file digest.
type LocalCLI struct {
	Product string
	State   string
	Version string
	SHA256  string
	Reason  string
}

// VerifiedVersion uses the host's Claude driver pin to avoid a driver import.
func (c LocalCLI) VerifiedVersion(claudeVersion string) string {
	switch c.Product {
	case providerconfig.CodexDriver:
		return CodexVersion
	case providerconfig.ClaudeDriver:
		return claudeVersion
	case providerconfig.KimiCodeACPProfile:
		return kimiCodeVersion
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

func inspectLocation(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (string, ExecutableProbe) {
	var native func(string) error
	switch instance.Driver() {
	case providerconfig.CodexDriver, providerconfig.ClaudeDriver:
	case providerconfig.ACPDriver:
		if instance.ACPProfile() != providerconfig.KimiCodeACPProfile {
			return "", ExecutableProbe{"unsupported", "unsupported_profile"}
		}
		// Require a native image at lookup, leaving digest verification separate.
		native = func(string) error { return nil }
	default:
		return "", ExecutableProbe{"unsupported", "unsupported_driver"}
	}
	unknown := ExecutableProbe{"unknown", "executable_unknown"}
	if ctx.Err() != nil {
		return "", unknown
	}
	config, err := realDirectory(configDir)
	if err != nil {
		return "", unknown
	}
	blocked, err := resolvedSystemDirectories()
	if err != nil {
		return "", unknown
	}
	blocked = append(blocked, filepath.Join(config, "platform", "v2", "auth"))
	for _, workspace := range workspaces {
		dir, err := realDirectory(workspace)
		if err != nil || ctx.Err() != nil {
			return "", unknown
		}
		blocked = append(blocked, dir)
	}
	_, program, err := locateExecutableContext(ctx, instance.Executable(), blocked, native)
	if err == nil {
		return program, ExecutableProbe{State: "ok"}
	}
	if missingExecutable(err) {
		return "", ExecutableProbe{"failed", "executable_missing"}
	}
	return "", ExecutableProbe{"failed", "executable_unsafe"}
}

// CheckLocalCLI uses the same exclusions as ProbeExecutable. It never executes
// the selected program or prepares an authentication or home directory. Only
// context cancellation and deadline expiry are returned as operation errors.
func CheckLocalCLI(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (LocalCLI, error) {
	program, probe := inspectLocation(ctx, instance, configDir, workspaces)
	if err := ctx.Err(); err != nil {
		return LocalCLI{}, err
	}
	local := LocalCLI{Product: instance.Driver(), State: probe.State, SHA256: "not_applicable", Reason: probe.Reason}
	if local.Product == providerconfig.ACPDriver {
		local.Product = instance.ACPProfile()
		if local.Product == providerconfig.KimiCodeACPProfile {
			local.SHA256 = "unknown"
		}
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
	if local.Product == providerconfig.KimiCodeACPProfile {
		switch checkKimiCodeDigest(ctx, program) {
		case nil:
			local.State, local.Version, local.SHA256 = "detected", kimiCodeVersion, "match"
		case errKimiMismatch:
			local.State, local.SHA256, local.Reason = "unknown", "mismatch", "sha256_mismatch"
		case errKimiPlatform:
			local.State, local.SHA256, local.Reason = "unsupported", "unsupported_platform", "unsupported_platform"
		default:
			local.State, local.Reason = "unknown", "sha256_unknown"
		}
	} else {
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
