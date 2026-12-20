// Package agentenv assembles a launch for one official Agent instance.
package agentenv

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type Launch struct {
	Use              InstallationUse
	Path             string
	ArgsPrefix       []string
	Dir              string
	Env              []string
	AuthDir          string
	LocalAuth        bool
	OfficialScope    string
	DiscoveryAccount *Account
	EffortPermit     *EffortPermit
	ClaudeVersion    string
	CodexVersion     string
	CodexAuthStore   string
	CodexProvider    CodexProvider
	CodexDiscovery   bool
	CodexRoute       bool
	// A child may narrow this launch without changing the instance.
	CodexFullAccess bool

	AntigravityVersion   string
	antigravityQueryPath string
}

// ErrRuntimeDirectory identifies a failure preparing a local Codex runtime
// directory on Windows without disclosing paths or account information.
var ErrRuntimeDirectory = providerapi.WithFailure(providerconfig.ConfigError, providerapi.NewFailure("runtime_directory_error"))

var startupPATH = os.Getenv("PATH")
var startupLocale = func() map[string]string {
	values := make(map[string]string, 2)
	for _, name := range []string{"LANG", "LC_ALL"} {
		if value, ok := os.LookupEnv(name); ok {
			values[name] = value
		}
	}
	return values
}()

// Prepare takes a host declaration and a verified workspace. It creates private
// directories only after the launch inputs and reusable entries pass checks.
func Prepare(instance providerconfig.OfficialInstance, configDir, workspace string, ephemeral bool) (Launch, error) {
	return PrepareContext(context.Background(), instance, configDir, workspace, ephemeral)
}

// PrepareContext includes local Codex policy discovery in the startup deadline.
// On success the caller releases launch.Use after the last subprocess stops.
func PrepareContext(ctx context.Context, instance providerconfig.OfficialInstance, configDir, workspace string, ephemeral bool) (_ Launch, err error) {
	var use InstallationUse
	defer use.ReleaseOnError(&err)
	if ephemeral {
		return Launch{}, launchError(instance, "ephemeral", errors.New("official instances require persistent authentication"))
	}
	var args, credentialFiles []string
	var authVariable string
	var codexStore string
	local := instance.AuthMode() == "local"
	kimiCode := instance.ACPProfile() == providerconfig.KimiCodeACPProfile
	command := instance.ACPProfile() == providerconfig.LocalCommandACPProfile
	switch instance.Driver() {
	case providerconfig.CodexDriver:
		authVariable = "CODEX_HOME"
		credentialFiles = []string{"auth.json", ".credentials.json", "config.toml", ".env"}
		if !local {
			codexStore = "file"
			args = []string{"-c", `cli_auth_credentials_store="file"`}
		}
	case providerconfig.ClaudeDriver:
		authVariable = "CLAUDE_CONFIG_DIR"
		credentialFiles = []string{".credentials.json", ".claude.json", "settings.json"}
	case providerconfig.ACPDriver:
		if kimiCode {
			authVariable = "KIMI_CODE_HOME"
			args = []string{"acp"}
		} else if !command {
			return Launch{}, launchError(instance, "acp_profile", errors.New("ACP has no verified authentication directory mapping"))
		}
	case providerconfig.AntigravityDriver:
		// Uses the OS keyring and the default Gemini profile.
		if !local {
			return Launch{}, providerconfig.ConfigError
		}
	default:
		return Launch{}, launchError(instance, "driver", errors.New("official instance declaration is required"))
	}

	config, err := realDirectory(configDir)
	if err != nil {
		return Launch{}, launchError(instance, "config directory", err)
	}
	dir, err := realDirectory(workspace)
	if err != nil {
		return Launch{}, launchError(instance, "workspace", err)
	}
	platform := filepath.Join(config, "platform")
	version := filepath.Join(platform, "v2")
	auth := filepath.Join(version, "auth")
	if contains(dir, auth) || contains(auth, dir) {
		return Launch{}, launchError(instance, "authentication directory", errors.New("overlaps the workspace"))
	}
	system, err := resolvedSystemDirectories()
	if err != nil {
		return Launch{}, launchError(instance, "system directories", err)
	}
	blocked := append(system, dir, auth)
	if command {
		launch, err := localCommand(ctx, instance, blocked)
		if err != nil {
			return Launch{}, err
		}
		if err := launch.Use.acquire(launch.Path); err != nil {
			return Launch{}, err
		}
		use = launch.Use
		launch.Dir = dir
		launch.Env, err = appendLaunchEnv(instance, launch.Env)
		if err != nil {
			return Launch{}, err
		}
		return launch, nil
	}
	var login localLogin
	if local {
		login, err = localProfile(instance)
		if err != nil {
			return Launch{}, launchError(instance, "local authentication", err)
		}
		blocked = append(blocked, login.root)
	}
	var path, executable, release string
	if kimiCode || local {
		if kimiCode {
			// The Kimi profile requires an absolute, digest-pinned native image.
			path, executable, err = locateExecutable(ctx, instance, blocked, func(ctx context.Context, path string) error {
				if err := use.acquire(path); err != nil {
					return err
				}
				return checkKimiCodeDigest(ctx, path)
			})
			release = kimiCodeVersion
		} else {
			path, executable, err = locateExecutable(ctx, instance, blocked, nil)
			if err == nil {
				err = use.acquire(executable)
			}
			if err == nil {
				release, err = nativeVersion(ctx, officialProduct(instance), executable)
			}
		}
		if ctx.Err() != nil {
			return Launch{}, ctx.Err()
		}
		if err != nil {
			return Launch{}, launchError(instance, "executable", err)
		}
	}
	dirs := []launchDirectory{{platform, false}, {version, false}, {auth, true}}
	parent := auth
	if local {
		// Never reuse a previously isolated login as a local process's HOME.
		parent = filepath.Join(auth, "local")
		dirs = append(dirs, launchDirectory{parent, true})
	}
	driverDir := filepath.Join(parent, instance.Driver())
	root := filepath.Join(driverDir, instance.ID())
	// The identity check can follow an existing root redirect. Verify the
	// pinned Kimi executable before inspecting that root.
	if insideAny(system, root) {
		return Launch{}, launchError(instance, "authentication directory", errors.New("inside a system desktop or temporary directory"))
	}
	policy, err := currentUserDirectories()
	if err != nil {
		return Launch{}, launchError(instance, "authentication directory permissions", err)
	}
	if kimiCode {
		if err := policy.checkKimiExternalConfig(dir); err != nil {
			return Launch{}, launchError(instance, "acp_profile", err)
		}
	} else {
		policy.warnProjectPolicy(dir, instance.Driver())
	}
	// The shared platform ancestors can predate official instances. The auth
	// subtree starts below them and is private from that component onward.
	dirs = append(dirs, launchDirectory{driverDir, true}, launchDirectory{root, true})
	home, authDir := root, root
	var env []string
	if local {
		check := func() error {
			return policy.checkLocalLogin(&login, config, []string{dir}, system)
		}
		if login.product == providerconfig.CodexDriver {
			err = waitCodexPolicy(ctx, check)
		} else {
			err = check()
		}
		if err != nil {
			if ctx.Err() != nil {
				return Launch{}, ctx.Err()
			}
			return Launch{}, launchError(instance, "local authentication", err)
		}
		authDir = login.root
		codexStore = login.codexStore
		if login.home != "" {
			home = login.home
			authVariable = ""
		}
		env, err = login.environment()
		if err != nil {
			return Launch{}, launchError(instance, "local authentication", err)
		}
	}
	env = append(env, "HOME="+home, "USERPROFILE="+home)
	if authVariable != "" {
		env = append(env, authVariable+"="+authDir)
	}
	if kimiCode {
		env = append(env, "KIMI_CODE_NO_AUTO_UPDATE=1")
	}
	runtimeStart := len(dirs)
	for _, location := range []struct{ key, name string }{
		{"XDG_CONFIG_HOME", "xdg-config"}, {"XDG_DATA_HOME", "xdg-data"}, {"XDG_CACHE_HOME", "xdg-cache"},
		{"XDG_STATE_HOME", "xdg-state"}, {"XDG_RUNTIME_DIR", "xdg-runtime"},
		{"APPDATA", "appdata"}, {"LOCALAPPDATA", "localappdata"}, {"TMPDIR", "tmp"},
	} {
		path := filepath.Join(root, location.name)
		dirs = append(dirs, launchDirectory{path, true})
		env = append(env, location.key+"="+path)
	}
	if local && instance.Driver() == providerconfig.CodexDriver {
		policy.allowCodexSandbox(dirs[runtimeStart:])
	}
	tmp := filepath.Join(root, "tmp")
	env = append(env, "TEMP="+tmp, "TMP="+tmp)
	env, err = appendLaunchEnv(instance, env)
	if err != nil {
		return Launch{}, err
	}
	var missing []launchDirectory
	for _, entry := range dirs {
		err := policy.checkDirectory(entry.path, entry.private)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, entry)
		} else if err != nil {
			return Launch{}, policy.directoryError(instance, entry, err)
		}
	}
	if err := pathsecurity.CheckOutsideGit(root); err != nil {
		return Launch{}, launchError(instance, "authentication directory", err)
	}
	for _, name := range credentialFiles {
		if err := policy.checkAuthFile(filepath.Join(authDir, name), local); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Launch{}, launchError(instance, "authentication entry "+name, err)
		}
	}
	if kimiCode {
		productDirs, err := policy.checkKimiAuthEntries(authDir, local)
		if err != nil {
			return Launch{}, launchError(instance, "authentication entry", err)
		}
		missing = append(missing, productDirs...)
	} else if !local {
		path, executable, err = locateExecutable(ctx, instance, blocked, nil)
		if err != nil {
			return Launch{}, launchError(instance, "executable", err)
		}
		if err := use.acquire(executable); err != nil {
			return Launch{}, err
		}
		// Isolated launches already allow a user-selected command at the
		// protocol baseline. Only a verified image can select a newer release.
		release = (LocalCLI{Product: instance.Driver()}).VerifiedVersion(ClaudeVersion)
		if runtime.GOOS == "windows" {
			verified, err := nativeVersion(ctx, instance.Driver(), executable)
			if ctx.Err() != nil {
				return Launch{}, ctx.Err()
			}
			if err == errNativeVersion {
				return Launch{}, launchError(instance, "executable", err)
			}
			if err == nil {
				release = verified
			}
		}
	}
	for _, entry := range missing {
		if err := policy.ensureDirectory(entry); err != nil {
			return Launch{}, policy.directoryError(instance, entry, err)
		}
	}
	launch := Launch{
		Use: use, Path: executable, ArgsPrefix: args, Dir: dir, Env: append(env, "PATH="+path),
		AuthDir: authDir, LocalAuth: local, CodexAuthStore: codexStore,
	}
	if instance.Driver() == providerconfig.CodexDriver {
		launch.CodexVersion = release
		launch.CodexProvider = login.codexProvider
		launch.CodexFullAccess = instance.PermissionMode() == "full"
	} else if instance.Driver() == providerconfig.ClaudeDriver {
		launch.ClaudeVersion = release
	} else if instance.Driver() == providerconfig.AntigravityDriver {
		launch.AntigravityVersion = release
	}
	if local {
		launch.OfficialScope = login.scope(release)
	}
	return launch, nil
}

func appendLaunchEnv(instance providerconfig.OfficialInstance, env []string) ([]string, error) {
	for _, name := range []string{"LANG", "LC_ALL"} {
		if value, ok := instance.Locale(name); ok {
			if value == "{env:"+name+"}" {
				value, ok = startupLocale[name]
				if !ok {
					return nil, launchError(instance, "env."+name, errors.New("startup environment variable is unavailable"))
				}
			}
			env = append(env, name+"="+value)
		}
	}
	env, err := appendSystemEnv(env)
	if err != nil {
		return nil, launchError(instance, "system environment", err)
	}
	return env, nil
}

func (p directoryPolicy) checkAuthFile(path string, local bool) error {
	if local {
		return p.checkLocalEntry(path, false)
	}
	return p.checkCredential(path)
}

type launchDirectory struct {
	path    string
	private bool
}

func (p directoryPolicy) directoryError(instance providerconfig.OfficialInstance, entry launchDirectory, err error) error {
	if p.isCodexRuntime(entry) {
		return ErrRuntimeDirectory
	}
	return launchError(instance, "authentication directory "+filepath.Base(entry.path), err)
}

func (p directoryPolicy) ensureDirectory(entry launchDirectory) error {
	var err error
	if entry.private {
		err = p.createPrivateDirectory(entry.path)
	} else {
		err = os.Mkdir(entry.path, 0o700)
	}
	if err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return p.checkDirectory(entry.path, entry.private)
}

func resolvedSystemDirectories() ([]string, error) {
	dirs, err := pathsecurity.SystemDirectories()
	if err != nil {
		return nil, err
	}
	for i, dir := range dirs {
		dirs[i], err = pathsecurity.ResolveExisting(dir)
		if err != nil {
			return nil, err
		}
	}
	return dirs, nil
}

func launchError(instance providerconfig.OfficialInstance, field string, err error) error {
	if errors.Is(err, driver.OfficialPermissionUnavailable) {
		return driver.OfficialPermissionUnavailable
	}
	if f := providerapi.FailureOf(err); f != nil {
		return providerapi.WithFailure(providerconfig.ConfigError, f)
	}
	code := "config_invalid"
	switch {
	case err == errNativeMismatch || err == errNativeVersion || err == errNativeUnknown || err == errNativePlatform:
		return providerapi.WithFailure(providerconfig.ConfigError, nativeFailure(err))
	case field == "executable":
		code = "executable_unsafe"
		if missingExecutable(err) {
			code = "executable_missing"
		}
	case strings.Contains(field, "directory") || field == "system directories" || field == "workspace" || strings.HasPrefix(field, "authentication entry") || errors.Is(err, os.ErrPermission) || errors.Is(err, ErrRuntimeDirectory):
		code = "runtime_directory_error"
	}
	return providerapi.WithFailure(providerconfig.ConfigError, providerapi.NewFailure(code))
}

func realDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("expected an absolute directory path")
	}
	real, err := pathsecurity.RealPath(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	original, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !os.SameFile(info, original) {
		return "", errors.New("directory identity does not match the resolved path")
	}
	return real, nil
}

func insideAny(roots []string, path string) bool {
	for _, root := range roots {
		if contains(root, path) {
			return true
		}
	}
	return false
}
