package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
)

type chainDirectory struct {
	path, label, branch       string
	global, worktree, cleaned bool
	info                      os.FileInfo
}

func (d chainDirectory) check() error {
	if d.cleaned || !filepath.IsAbs(d.path) || starUnsafe(d.path, false) || starSensitive(d.path) {
		return os.ErrInvalid
	}
	info, err := os.Stat(d.path)
	if err != nil || !info.IsDir() || d.info != nil && !os.SameFile(d.info, info) {
		return os.ErrInvalid
	}
	if d.worktree {
		if _, err := os.Stat(filepath.Join(d.path, ".git")); err != nil {
			return os.ErrInvalid
		}
	}
	return nil
}

func (d chainDirectory) resolve() (chainDirectory, error) {
	if err := d.check(); err != nil {
		return d, err
	}
	path, err := pathsecurity.RealPath(d.path)
	if err != nil || !filepath.IsAbs(path) || starUnsafe(path, false) || starSensitive(path) {
		return d, os.ErrInvalid
	}
	d.path = filepath.Clean(path)
	d.info, err = os.Stat(d.path)
	return d, err
}

func chainLocalData() (string, error) {
	if runtime.GOOS == "windows" {
		return os.Getenv("LOCALAPPDATA"), nil
	}
	if runtime.GOOS == "darwin" {
		return os.UserConfigDir()
	}
	if data := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(data) {
		return data, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "share"), err
}

// Match desktop's per-endpoint key and protect both installation and
// configuration. Browsing never creates a directory. A confirmation is
// valid for the exact path that was shown, not a newly resolved target.
func chainGlobal(config string, confirm string) (chainDirectory, error) {
	data, err := chainLocalData()
	if err != nil {
		return chainDirectory{}, err
	}
	exe, err := os.Executable()
	if err != nil {
		return chainDirectory{}, err
	}
	return chainGlobalAt(config, data, filepath.Dir(exe), confirm)
}

func chainGlobalAt(config, data, install, confirm string) (chainDirectory, error) {
	d := chainDirectory{global: true, label: "全局工作目录"}
	ep, err := endpoint.Resolve(config)
	if err != nil || !filepath.IsAbs(data) || !filepath.IsAbs(install) {
		return d, os.ErrInvalid
	}
	app, err := endpoint.Resolve(install)
	if err != nil {
		return d, err
	}
	d.path = filepath.Join(data, "StarsCode", "Workspaces", ep.Key())
	if starUnsafe(d.path, false) || starSensitive(d.path) || confirm != "" && d.path != confirm {
		return d, os.ErrInvalid
	}
	// XDG_DATA_HOME or ~/.local/share can be absent on a new Unix account.
	parent := data
	parts := []string{"StarsCode", "Workspaces", ep.Key()}
	if runtime.GOOS != "windows" {
		for {
			if _, err := os.Stat(parent); !errors.Is(err, os.ErrNotExist) || filepath.Dir(parent) == parent {
				break
			}
			parts = append([]string{filepath.Base(parent)}, parts...)
			parent = filepath.Dir(parent)
		}
	}
	for i := 0; ; i++ {
		here, err := endpoint.Resolve(parent)
		if err != nil {
			return d, err
		}
		for _, protected := range []string{ep.ConfigDir(), app.ConfigDir()} {
			if pathsecurity.Contains(protected, here.ConfigDir()) || i == len(parts) && pathsecurity.Contains(here.ConfigDir(), protected) {
				return d, os.ErrPermission
			}
		}
		if i == len(parts) {
			return d.resolve()
		}
		parent = filepath.Join(parent, parts[i])
		info, err := os.Lstat(parent)
		if errors.Is(err, os.ErrNotExist) {
			if confirm == "" {
				return d, nil
			}
			if err = os.Mkdir(parent, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return d, err
			}
			info, err = os.Lstat(parent)
		}
		if err != nil || !info.IsDir() || chainRedirect(info) {
			return d, os.ErrInvalid
		}
	}
}

func chainDirectories(ctx context.Context, client *coreclient.Client, config, workspace string) ([]chainDirectory, string) {
	var dirs []chainDirectory
	var warnings []string
	if d, err := chainGlobal(config, ""); err == nil {
		dirs = append(dirs, d)
	} else {
		warnings = append(warnings, "全局目录不可用")
	}
	add := func(d chainDirectory) {
		if d.path == "" || starSensitive(d.path) || starUnsafe(d.path, false) {
			return
		}
		i := slices.IndexFunc(dirs, func(v chainDirectory) bool { return sameStarsPath(v.path, d.path) })
		if i < 0 {
			dirs = append(dirs, d)
		} else if !dirs[i].global && (d.worktree || d.branch != "") {
			dirs[i] = d
		}
	}
	add(chainDirectory{path: workspace, label: "当前项目"})
	if client.Negotiated().Allows(localipc.ListWorkspaces) {
		params := localipc.ListWorkspacesParams{Limit: localipc.WorkspaceIndexLimit}
		for {
			page, err := client.ListWorkspaces(ctx, params)
			if err != nil {
				warnings = append(warnings, "项目目录读取失败")
				break
			}
			if page.Partial && !slices.Contains(warnings, "项目目录不完整") {
				warnings = append(warnings, "项目目录不完整")
			}
			for _, r := range page.Workspaces {
				add(chainDirectory{path: r.ProjectRoot, label: "项目"})
				d := chainDirectory{path: r.Workspace, branch: r.Branch, label: "项目"}
				if r.WorktreeID != "" {
					d.label, d.worktree, d.cleaned = "工作树", true, r.WorktreeState == "cleaned"
				}
				add(d)
			}
			if !page.Truncated {
				break
			}
			params.AfterKey = page.NextAfterKey
		}
	}
	return dirs, strings.Join(warnings, " · ")
}
