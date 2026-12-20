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

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const maxInstallations = 32

var ErrInstallationLimit = errors.New("too many official programs")

// An empty state denotes a native candidate still awaiting verification.
// Keep paths private until that check succeeds.
type installation struct {
	path, source, state, appVersion string
}

func checkLocalImage(product string, file executableFile) error {
	if len(file.shebang) != 0 {
		return errors.New("requires a native executable image")
	}
	for _, gui := range desktopPaths(product) {
		if strings.EqualFold(gui, file.path) {
			return errors.New("desktop application is not a CLI")
		}
	}
	// The secondary archive name must never select the similarly named GUI.
	if runtime.GOOS == "windows" && product == providerconfig.AntigravityDriver &&
		strings.EqualFold(filepath.Base(file.path), "antigravity.exe") &&
		!strings.EqualFold(filepath.Dir(file.path), filepath.Join(os.Getenv("LOCALAPPDATA"), "agy", "bin")) {
		return errors.New("Antigravity package binary outside its official CLI directory")
	}
	return nil
}

// Discovery and bare-name launches use identical ordering. A native file with
// a failed verification stays first so it cannot silently select a different CLI.
func (s pathSearch) installations(ctx context.Context, instance providerconfig.OfficialInstance, blocked []string, all bool) []installation {
	var found []installation
	for _, candidate := range s.candidates {
		found = append(found, installation{path: candidate.file.path, source: "path"})
		if !all {
			return found
		}
	}
	if len(s.directories) != 0 {
		for _, item := range fixedInstallations(instance, s.directories, blocked, all) {
			if ctx.Err() != nil {
				return nil
			}
			if item.state == "gui_only" {
				found = append(found, item)
				continue
			}
			if _, err := os.Lstat(item.path); errors.Is(err, os.ErrNotExist) {
				continue
			}
			file, err := checkExecutable(item.path, blocked)
			if err != nil || checkLocalImage(instance.Driver(), file) != nil ||
				runtime.GOOS == "windows" && !strings.EqualFold(file.path, item.path) {
				item.state = "unsafe"
			} else {
				item.path = file.path
			}
			found = append(found, item)
			if !all {
				return found
			}
		}
	}
	for _, path := range s.rejected {
		found = append(found, installation{path: path, source: "path", state: "unsafe"})
	}
	return found
}

func discoveryLocations(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) (inspectionDirs, localLogin, error) {
	if err := ctx.Err(); err != nil {
		return inspectionDirs{}, localLogin{}, err
	}
	defaults, err := providerconfig.OfficialSetupInstance(instance.Driver())
	if err != nil || instance.AuthMode() != "local" || configDir == "" ||
		!filepath.IsAbs(instance.Executable()) && instance.Executable() != defaults.Executable() {
		return inspectionDirs{}, localLogin{}, providerconfig.ConfigError
	}
	dirs, err := inspectionDirectories(ctx, configDir, workspaces)
	if ctx.Err() != nil {
		return inspectionDirs{}, localLogin{}, ctx.Err()
	}
	if err != nil {
		return inspectionDirs{}, localLogin{}, providerconfig.ConfigError
	}
	login, err := localProfile(instance)
	return dirs, login, err
}

// InstalledPrograms verifies candidates in order. An explicit declaration is a pin,
// including when its target went missing or stopped passing verification.
func InstalledPrograms(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) ([]OfficialProgram, error) {
	dirs, login, err := discoveryLocations(ctx, instance, configDir, workspaces)
	if err != nil {
		return nil, err
	}
	blocked := append(dirs.blocked(), login.root)
	var candidates []installation
	if filepath.IsAbs(instance.Executable()) {
		_, path, err := locateExecutable(ctx, instance, blocked, nil)
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case err == nil:
			candidates = []installation{{path: path, source: "configured"}}
		case !missingExecutable(err):
			candidates = []installation{{path: instance.Executable(), source: "configured", state: "unsafe"}}
		}
	} else {
		search, err := searchPATH(ctx, instance, blocked)
		if err != nil {
			return nil, err
		}
		candidates = search.installations(ctx, instance, blocked, true)
	}
	return catalogPrograms(ctx, login.product, candidates, inspectNativeVersion)
}

func catalogPrograms(ctx context.Context, product string, candidates []installation,
	inspect func(context.Context, string, string) (string, error),
) ([]OfficialProgram, error) {
	result := make([]OfficialProgram, 0, min(len(candidates), maxInstallations))
	seen := make(map[string]bool)
	for _, item := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := installationPath(item.path)
		if seen[key] {
			continue
		}
		if len(result) == maxInstallations {
			return nil, ErrInstallationLimit
		}
		seen[key] = true
		p := OfficialProgram{Source: item.source, State: item.state, AppVersion: item.appVersion}
		switch p.State {
		case "unsafe":
			p.Failure = providerapi.NewFailure("executable_unsafe")
		case "":
			if release, err := inspect(ctx, product, item.path); err == nil {
				p.State, p.Version, p.Executable = "verified", release, item.path
			} else if err == ErrInstallationBusy || err == ErrRuntimeDirectory {
				return nil, err
			} else {
				p.State = "unverified"
				p.Failure = nativeFailure(err)
			}
		}
		// Bind selections to the actual release even for an in-place upgrade.
		p.ID = ProgramID(product, key, p.Version)
		result = append(result, p)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func installationPath(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}

// ProgramID uses the original release, before any display normalization.
func ProgramID(product, path, version string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(product+"\x00"+installationPath(path)+"\x00"+version)))
}
