package agentenv

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const (
	localCommandVersion = "1" // Host contract, independent of the program's reported version.
	kimiCodeVersion     = "2.9.1"
	// The guide is for running the verified program as `acp --login` from a
	// neutral directory with the same isolated instance environment.
	kimiCodeLoginGuide = "kimi-code-acp-login"
)

type ACPCapabilityLimits struct {
	NativeResume        bool
	StrictPlan          bool
	NeedsApprovalBridge bool
	TextContext         bool
	DeliveryReceipt     bool
	SupportsHandoff     bool
	HostTasks           bool
	SystemPromptAppend  bool
}

type ACPProfile struct {
	Name         string
	Version      string
	Capabilities ACPCapabilityLimits
	LoginGuide   string
}

// DescribeACPProfile returns the host's static limits. Runtime support is
// negotiated with the selected program when opening the session.
func DescribeACPProfile(name string) (ACPProfile, bool) {
	limits := ACPCapabilityLimits{NativeResume: true, NeedsApprovalBridge: true, TextContext: true, DeliveryReceipt: true, SupportsHandoff: true}
	switch name {
	case providerconfig.KimiCodeACPProfile:
		return ACPProfile{Name: name, Version: kimiCodeVersion, LoginGuide: kimiCodeLoginGuide, Capabilities: limits}, true
	case providerconfig.LocalCommandACPProfile:
		limits.HostTasks = true
		return ACPProfile{Name: name, Version: localCommandVersion, Capabilities: limits}, true
	default:
		return ACPProfile{}, false
	}
}

type ACPAuthDiagnostic struct {
	Code       string `json:"code"`
	InstanceID string `json:"instance_id"`
	Profile    string `json:"acp_profile"`
	Version    string `json:"version"`
	Guide      string `json:"guide"`
}

func (d ACPAuthDiagnostic) Error() string {
	return fmt.Sprintf("ACP instance %q (%s %s), login guide %s", d.InstanceID, d.Profile, d.Version, d.Guide)
}

// ACPLoginDiagnostic uses only the validated declaration and static guide.
func ACPLoginDiagnostic(instance providerconfig.OfficialInstance) (ACPAuthDiagnostic, bool) {
	profile, ok := DescribeACPProfile(instance.ACPProfile())
	if !ok || profile.LoginGuide == "" {
		return ACPAuthDiagnostic{}, false
	}
	return ACPAuthDiagnostic{
		Code: "auth_required", InstanceID: instance.ID(), Profile: profile.Name,
		Version: profile.Version, Guide: profile.LoginGuide,
	}, true
}

// The user selects a local program and its literal argv. Resolve the same
// file and home for binding and launch, without reading product credentials.
func localCommand(ctx context.Context, instance providerconfig.OfficialInstance, blocked []string) (Launch, error) {
	if !filepath.IsAbs(instance.Executable()) {
		return Launch{}, launchError(instance, "executable", errors.New("local-command requires an absolute path"))
	}
	path, program, err := locateExecutable(ctx, instance, blocked, nil)
	if ctx.Err() != nil {
		return Launch{}, ctx.Err()
	}
	if err != nil {
		return Launch{}, launchError(instance, "executable", err)
	}
	home, err := os.UserHomeDir()
	if err == nil {
		home, err = realDirectory(home)
	}
	if err != nil || insideAny(blocked, home) {
		return Launch{}, launchError(instance, "local authentication", errors.New("cannot use the current user's home directory"))
	}
	data, err := localCommandDataEnv()
	if err != nil {
		return Launch{}, launchError(instance, "local authentication", err)
	}
	args := instance.ACPArgs()
	// Paths and arguments cannot contain NUL. Preserve even empty arguments
	// and keep aliases of the same command in one session namespace.
	parts := []string{instance.ACPProfile(), localCommandVersion, instance.AuthMode(), home, program}
	parts = append(parts, data...)
	scope := sha256.Sum256([]byte(strings.Join(append(parts, args...), "\x00")))
	return Launch{
		Path: program, ArgsPrefix: args, AuthDir: home, LocalAuth: true, OfficialScope: fmt.Sprintf("%x", scope),
		Env: append([]string{"HOME=" + home, "USERPROFILE=" + home, "PATH=" + path}, data...),
	}, nil
}

// Package tests can supply the digest of an offline native fixture.
var expectedKimiCodeSHA256 = officialKimiCodeSHA256

// Raw executable checksums from platforms[target].checksum in the official
// https://github.com/MoonshotAI/kimi-code/releases/download/%40moonshot-ai%2Fkimi-code%402.9.1/manifest.json
func officialKimiCodeSHA256(goos, goarch string) string {
	switch goos + "/" + goarch {
	case "windows/amd64": // win32-x64
		return "fb104191ede939588b1e8de65dadeed5afe483f05d0fc51a3806a01d441abbce"
	case "windows/arm64":
		return "a4f5107d48464dd80e5e2189750d002ed8fc99fc3eefb036742e56009d18f92e"
	case "linux/amd64": // linux-x64
		return "238682d3febac908feba6777c2fc393fdbba7d7df173c532d2acc8e4d6d87aee"
	case "linux/arm64":
		return "844819ccea479e5dfa4e96be4cba77c958fc94b109fa6bd40cd8838376567236"
	case "darwin/amd64": // darwin-x64
		return "c932374cb6ad4efeff5126806d13826e3fd6beaf96c8a7f74aa493306a369948"
	case "darwin/arm64":
		return "697a310dc8780212a58dc11450ae9668f2b914767c1480d6473bad114671780c"
	default:
		return ""
	}
}

func checkKimiCodeDigest(ctx context.Context, path string) error {
	_, err := nativeVersion(ctx, providerconfig.KimiCodeACPProfile, path)
	return err
}
