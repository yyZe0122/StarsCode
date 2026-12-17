package agentenv

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Windows agy can use the system keychain without loading desktop
// customizations. Only model and quota queries get this fresh profile.
func (l localLogin) keychainOnly() bool {
	return l.discovery && l.product == providerconfig.AntigravityDriver && runtime.GOOS == "windows"
}

// PrepareDiscovery rechecks a selected native installation for a model-list
// query. A query has no project, session, tool permissions or user prompt.
// The caller must stop the managed process before invoking cleanup.
func PrepareDiscovery(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (Launch, func(), error) {
	if !filepath.IsAbs(instance.Executable()) {
		return Launch{}, nil, providerconfig.ConfigError
	}
	return prepareLocalQuery(ctx, instance, configDir, workspaces)
}

// PrepareRoute keeps the selected login and executable. The real project
// remains an exclusion during preparation, never the process directory.
func PrepareRoute(ctx context.Context, instance providerconfig.OfficialInstance, configDir, workspace string, workspaces []string) (_ Launch, _ func(), err error) {
	if instance.Driver() != providerconfig.CodexDriver && instance.Driver() != providerconfig.ClaudeDriver {
		return Launch{}, nil, providerconfig.ConfigError
	}
	if instance.AuthMode() == "local" {
		return prepareLocalQuery(ctx, instance, configDir, append(workspaces, workspace))
	}
	launch, err := PrepareContext(ctx, instance, configDir, workspace, false)
	if err != nil {
		return Launch{}, nil, err
	}
	defer launch.Use.ReleaseOnError(&err)
	policy, err := currentUserDirectories()
	if err != nil {
		return Launch{}, nil, err
	}
	// Isolated logins can have their own user config, including MCP servers.
	// Apply the same integration exclusions without changing the auth scope.
	login := localLogin{product: instance.Driver(), root: launch.AuthDir, discovery: true}
	if err := waitCodexPolicy(ctx, func() error { return policy.checkLocalPolicy(&login) }); err != nil {
		return Launch{}, nil, err
	}
	if login.product == providerconfig.CodexDriver {
		if login.codexStore != launch.CodexAuthStore {
			return Launch{}, nil, providerconfig.ConfigError
		}
		launch.CodexProvider = login.codexProvider
		launch.ArgsPrefix = append(launch.ArgsPrefix, login.codexDiscoveryArgs...)
	}
	dirs, err := inspectionDirectories(ctx, configDir, append(workspaces, workspace))
	if err != nil {
		return Launch{}, nil, err
	}
	root, cleanup, err := policy.queryRoot(ctx, instance, dirs)
	if err != nil {
		return Launch{}, nil, err
	}
	launch.Dir = filepath.Join(root, "cwd")
	return launch, func() { launch.Use.Release(); cleanup() }, nil
}

func prepareLocalQuery(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (Launch, func(), error) {
	dirs, login, err := discoveryLocations(ctx, instance, configDir, workspaces)
	if err != nil {
		return Launch{}, nil, err
	}
	return prepareQuery(ctx, instance, dirs, login)
}

// PrepareAccount only uses existing logins. Never initialize a new profile
// or fall back from the selected isolated account to the local user.
func PrepareAccount(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (Launch, func(), error) {
	if instance.Driver() == providerconfig.AntigravityDriver {
		return prepareLocalQuery(ctx, instance, configDir, workspaces)
	}
	if instance.Driver() != providerconfig.CodexDriver && instance.Driver() != providerconfig.ClaudeDriver {
		return Launch{}, nil, providerconfig.ConfigError
	}
	if instance.AuthMode() == "local" {
		return prepareLocalQuery(ctx, instance, configDir, workspaces)
	}
	dirs, err := inspectionDirectories(ctx, configDir, workspaces)
	if err != nil {
		return Launch{}, nil, providerconfig.ConfigError
	}
	root := filepath.Join(dirs.config, "platform", "v2", "auth", instance.Driver(), instance.ID())
	return prepareQuery(ctx, instance, dirs, localLogin{root: root, product: instance.Driver()})
}

func prepareQuery(ctx context.Context, instance providerconfig.OfficialInstance, dirs inspectionDirs, login localLogin) (_ Launch, _ func(), err error) {
	local := instance.AuthMode() == "local"
	search, program, err := locateExecutable(ctx, instance, append(dirs.blocked(), login.root), nil)
	if ctx.Err() != nil {
		return Launch{}, nil, ctx.Err()
	}
	if err != nil {
		return Launch{}, nil, launchError(instance, "executable", err)
	}
	// A concurrent update must not replace the image between digest and launch.
	var use InstallationUse
	if err := use.acquire(program); err != nil {
		return Launch{}, nil, err
	}
	defer use.ReleaseOnError(&err)
	release, err := nativeVersion(ctx, login.product, program)
	if ctx.Err() != nil {
		return Launch{}, nil, ctx.Err()
	}
	if err != nil {
		return Launch{}, nil, launchError(instance, "executable", err)
	}
	policy, err := currentUserDirectories()
	if err != nil {
		return Launch{}, nil, launchError(instance, "directory permissions", err)
	}
	if !local && login.product == providerconfig.CodexDriver && release != CodexVersion {
		return Launch{}, nil, providerapi.WithFailure(providerconfig.ConfigError, providerapi.OfficialFailure("agentenv", "version_mismatch"))
	}
	login.discovery = true
	err = waitCodexPolicy(ctx, func() error {
		if !local {
			root, err := login.canonicalRoot()
			if err != nil {
				return err
			}
			if insideAny(dirs.system, root) || insideAny(dirs.workspaces, root) || pathsecurity.CheckOutsideGit(root) != nil {
				return providerconfig.ConfigError
			}
			for _, dir := range []string{root, filepath.Dir(root), filepath.Dir(filepath.Dir(root))} {
				if err := policy.checkDirectory(dir, true); err != nil {
					return err
				}
			}
			if err := policy.checkLocalPolicy(&login); err != nil {
				return err
			}
			if login.product == providerconfig.CodexDriver && login.codexStore != "file" {
				return providerconfig.ConfigError
			}
			return nil
		}
		return policy.checkLocalLogin(&login, dirs.config, dirs.workspaces, dirs.system)
	})
	if ctx.Err() != nil {
		return Launch{}, nil, ctx.Err()
	}
	if err != nil {
		return Launch{}, nil, launchError(instance, "local authentication", err)
	}
	var credentials []string
	switch login.product {
	case providerconfig.CodexDriver:
		credentials = []string{"auth.json", ".credentials.json"}
	case providerconfig.ClaudeDriver:
		credentials = []string{".credentials.json", ".claude.json"}
	}
	for _, name := range credentials {
		if err := policy.checkAuthFile(filepath.Join(login.root, name), local); err != nil && !errors.Is(err, os.ErrNotExist) {
			return Launch{}, nil, launchError(instance, "authentication entry", err)
		}
	}
	env, err := login.environment()
	if err != nil {
		return Launch{}, nil, launchError(instance, "local authentication", err)
	}
	env, err = appendSystemEnv(env)
	if err != nil {
		return Launch{}, nil, launchError(instance, "system environment", err)
	}
	for _, key := range []string{"LANG", "LC_ALL"} {
		value, ok := instance.Locale(key)
		if !ok {
			continue
		}
		if value == "{env:"+key+"}" {
			value, ok = startupLocale[key]
			if !ok {
				return Launch{}, nil, providerconfig.ConfigError
			}
		}
		env = append(env, key+"="+value)
	}

	root, cleanup, err := policy.queryRoot(ctx, instance, dirs)
	if err != nil {
		return Launch{}, nil, err
	}
	home := login.home
	if login.keychainOnly() {
		home = filepath.Join(root, "home")
	} else if home == "" {
		home = filepath.Join(root, "home")
		if login.product == providerconfig.CodexDriver {
			env = append(env, "CODEX_HOME="+login.root)
		} else {
			env = append(env, "CLAUDE_CONFIG_DIR="+login.root)
		}
	}
	tmp := filepath.Join(root, "tmp")
	env = append(env, "PATH="+search, "HOME="+home, "USERPROFILE="+home,
		"TEMP="+tmp, "TMP="+tmp, "TMPDIR="+tmp,
		"XDG_CONFIG_HOME="+filepath.Join(root, "config"), "XDG_DATA_HOME="+filepath.Join(root, "data"),
		"XDG_CACHE_HOME="+filepath.Join(root, "cache"), "XDG_STATE_HOME="+filepath.Join(root, "state"),
		"XDG_RUNTIME_DIR="+filepath.Join(root, "runtime"), "APPDATA="+filepath.Join(root, "appdata"),
		"LOCALAPPDATA="+filepath.Join(root, "localappdata"))
	launch := Launch{
		Path: program, Dir: filepath.Join(root, "cwd"), Env: env, LocalAuth: local,
		AuthDir: login.root, OfficialScope: login.scope(release),
	}
	if login.product == providerconfig.CodexDriver {
		launch.CodexVersion = release
		launch.CodexAuthStore = login.codexStore
		launch.CodexProvider = login.codexProvider
		launch.ArgsPrefix = login.codexDiscoveryArgs
		if !local {
			launch.ArgsPrefix = append(launch.ArgsPrefix, "-c", `cli_auth_credentials_store="file"`)
		}
	} else if login.product == providerconfig.AntigravityDriver {
		launch.AntigravityVersion = release
		launch.antigravityQueryPath = program
	}
	return launch, func() { use.Release(); cleanup() }, nil
}

// VerifiedAntigravityQuery excludes project launches and queries prepared for
// another product. The caller holds the installation lock through cleanup.
func (l Launch) VerifiedAntigravityQuery() bool {
	login := localLogin{product: providerconfig.AntigravityDriver, root: l.AuthDir}
	if !l.LocalAuth || l.antigravityQueryPath == "" || l.antigravityQueryPath != l.Path ||
		l.OfficialScope != login.scope(l.AntigravityVersion) {
		return false
	}
	disabled := false
	for _, entry := range l.Env {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "AGY_CLI_DISABLE_AUTO_UPDATE") {
			if entry != antigravityNoUpdate {
				return false
			}
			disabled = true
		}
	}
	return disabled
}

// Keep the empty working directory separate from all writable state.
func (policy directoryPolicy) queryRoot(ctx context.Context, instance providerconfig.OfficialInstance, dirs inspectionDirs) (string, func(), error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if insideAny(dirs.workspaces, dirs.config) || insideAny(dirs.system, dirs.config) || pathsecurity.CheckOutsideGit(dirs.config) != nil {
		return "", nil, providerconfig.ConfigError
	}
	root := filepath.Join(dirs.config, ".official-models-"+rand.Text())
	if err := policy.createPrivateDirectory(root); err != nil {
		return "", nil, launchError(instance, "query directory", err)
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	if err := policy.checkDirectory(root, true); err != nil {
		cleanup()
		return "", nil, launchError(instance, "query directory", err)
	}
	for _, name := range []string{"cwd", "home", "tmp", "config", "cache", "data", "runtime", "state", "appdata", "localappdata"} {
		if err := policy.ensureDirectory(launchDirectory{filepath.Join(root, name), true}); err != nil {
			cleanup()
			return "", nil, launchError(instance, "query directory", err)
		}
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return "", nil, err
	}
	return root, cleanup, nil
}
