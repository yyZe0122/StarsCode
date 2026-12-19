package agentenv

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type localLogin struct {
	product            string
	root               string
	home               string // only when the product discovers its login through HOME
	kimiRegion         string
	codexStore         string
	codexProvider      CodexProvider
	codexDiscoveryArgs []string
	discovery          bool
	fullAccess         bool
}

// Resolve only the selected product's own location. A configured override
// must be usable as-is; never silently select the default account instead.
func localProfile(instance providerconfig.OfficialInstance) (localLogin, error) {
	login := localLogin{product: officialProduct(instance), fullAccess: instance.PermissionMode() == "full"}
	var variable, name string
	switch login.product {
	case providerconfig.CodexDriver:
		variable, name = "CODEX_HOME", ".codex"
	case providerconfig.ClaudeDriver:
		variable, name = "CLAUDE_CONFIG_DIR", ".claude"
	case providerconfig.KimiCodeACPProfile:
		variable, name = "KIMI_CODE_HOME", ".kimi-code"
	case providerconfig.AntigravityDriver:
		name = ".gemini"
	default:
		return login, errors.New("no verified local authentication mapping")
	}
	if variable != "" {
		if path, set := os.LookupEnv(variable); set {
			if !filepath.IsAbs(path) {
				return login, errors.New("official profile override must be an absolute path")
			}
			login.root = path
			return login, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return login, errors.New("cannot determine the user's home directory")
	}
	login.root = filepath.Join(home, name)
	// For Claude the default ~/.claude.json and Keychain identity differ
	// from an explicit CLAUDE_CONFIG_DIR, even for the same directory.
	if login.product == providerconfig.ClaudeDriver || login.product == providerconfig.AntigravityDriver {
		login.home = home
	}
	return login, nil
}

var errProfileMissing = errors.New("official profile directory unavailable; sign in with the official program first")

func (l localLogin) canonicalRoot() (string, error) {
	real, err := realDirectory(l.root)
	if errors.Is(err, os.ErrNotExist) {
		if _, entryErr := os.Lstat(l.root); errors.Is(entryErr, os.ErrNotExist) {
			return "", errProfileMissing
		}
	}
	if err != nil {
		return "", errors.New("cannot verify the official profile directory")
	}
	if rel, err := filepath.Rel(real, l.root); err != nil || rel != "." {
		return "", errors.New("official profile directory must not be redirected")
	}
	return real, nil
}

// OfficialScope identifies a persistent product namespace, never a user or
// token. Instance aliases sharing that namespace must yield the same digest.
func OfficialScope(instance providerconfig.OfficialInstance) (string, error) {
	return OfficialScopeContext(context.Background(), instance, "", nil)
}

// OfficialScopeContext applies host exclusions when checking the local
// login policy. Preparation repeats the check for the actual turn.
func OfficialScopeContext(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (string, error) {
	if instance.AuthMode() == "isolated" {
		return "", nil
	}
	if instance.ACPProfile() == providerconfig.LocalCommandACPProfile {
		dirs, err := inspectionDirectories(ctx, configDir, workspaces)
		if err != nil {
			return "", launchError(instance, "executable exclusions", err)
		}
		launch, err := localCommand(ctx, instance, dirs.blocked())
		return launch.OfficialScope, err
	}
	login, err := localProfile(instance)
	if err != nil {
		return "", launchError(instance, "local authentication", err)
	}
	login.root, err = login.canonicalRoot()
	if err != nil {
		return "", launchError(instance, "local authentication", err)
	}
	version := (LocalCLI{Product: login.product}).VerifiedVersion(ClaudeVersion)
	inspectRelease := login.product == providerconfig.AntigravityDriver ||
		runtime.GOOS == "windows" && (login.product == providerconfig.CodexDriver || login.product == providerconfig.ClaudeDriver)
	if inspectRelease || login.product == providerconfig.CodexDriver || login.product == providerconfig.KimiCodeACPProfile {
		dirs, err := inspectionDirectories(ctx, configDir, workspaces)
		if err != nil {
			return "", launchError(instance, "executable exclusions", err)
		}
		if inspectRelease {
			_, program, err := locateExecutable(ctx, instance, append(dirs.blocked(), login.root), nil)
			if err == nil {
				version, err = inspectNativeVersion(ctx, login.product, program)
			}
			if err != nil {
				return "", launchError(instance, "executable", err)
			}
		}
		if err := waitCodexPolicy(ctx, func() error {
			policy, err := currentUserDirectories()
			if err != nil {
				return err
			}
			return policy.checkLocalLogin(&login, dirs.config, dirs.workspaces, dirs.system)
		}); err != nil {
			return "", launchError(instance, "local authentication", err)
		}
	}
	return login.scope(version), nil
}

func (login localLogin) scope(version string) string {
	scope := strings.Join([]string{login.product, version, "local", login.root}, "\x00")
	if login.product == providerconfig.ClaudeDriver && login.home == "" {
		scope += "\x00CLAUDE_CONFIG_DIR"
	}
	if login.product == providerconfig.CodexDriver {
		scope += "\x00" + login.codexStore + "\x00" + login.codexProvider.ID + "\x00" + login.codexProvider.BaseURL
	}
	if login.product == providerconfig.KimiCodeACPProfile {
		scope += "\x00" + login.kimiRegion
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(scope)))
}

func (p directoryPolicy) checkLocalLogin(l *localLogin, config string, workspaces, system []string) error {
	root, err := l.canonicalRoot()
	if err != nil {
		return err
	}
	for _, workspace := range workspaces {
		if contains(workspace, root) || contains(root, workspace) {
			return errors.New("official profile overlaps the workspace")
		}
	}
	if contains(config, root) || contains(root, config) || insideAny(system, root) {
		return errors.New("official profile overlaps the workspace, host configuration or a system desktop or temporary directory")
	}
	if err := pathsecurity.CheckOutsideGit(root); err != nil {
		return err
	}
	if err := p.checkLocalEntry(root, true); err != nil {
		return err
	}
	if l.home != "" {
		if err := p.checkLocalHome(l.home); err != nil {
			return err
		}
	}
	l.root = root
	return p.checkLocalPolicy(l)
}

const antigravityNoUpdate = "AGY_CLI_DISABLE_AUTO_UPDATE=true"

func (l localLogin) environment() ([]string, error) {
	var env []string
	switch l.product {
	case providerconfig.CodexDriver:
		if l.codexStore == "file" {
			return nil, nil
		}
	case providerconfig.ClaudeDriver:
		return []string{"DISABLE_AUTOUPDATER=1"}, nil
	case providerconfig.KimiCodeACPProfile:
		return []string{"KIMI_CODE_WATCH=false"}, nil
	case providerconfig.AntigravityDriver:
		env = append(env, antigravityNoUpdate)
	}
	// Linux Secret Service uses the user's session bus. Do not forward an
	// arbitrary bus address, extra transports or an entire desktop session.
	if runtime.GOOS == "linux" {
		socket := fmt.Sprintf("/run/user/%d/bus", os.Geteuid())
		info, err := os.Lstat(socket)
		if err == nil && info.Mode()&os.ModeSocket != 0 {
			env = append(env, "DBUS_SESSION_BUS_ADDRESS=unix:path="+socket)
		} else {
			// An unavailable bus can make Codex auto select a different file login.
			return nil, errors.New("local keyring authentication requires a Secret Service session bus")
		}
	}
	return env, nil
}
