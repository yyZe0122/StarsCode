package templatestore

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
)

// directory walks from a trusted host root, checking each component before
// descending. A missing layer on a read is represented by an empty path.
func (s Store) directory(scope driver.Scope, create bool) (string, error) {
	if s.workspace == "" && scope != driver.GlobalScope {
		return "", driver.InvalidSelection
	}
	root := s.config
	var parts []string
	var private os.FileInfo
	switch scope {
	case driver.GlobalScope:
		parts = []string{s.kind + "s"}
	case driver.WorkspaceScope:
		parts = []string{"workspaces", s.key, s.kind + "s"}
	case driver.ProjectScope:
		root = s.workspace
		parts = []string{".starscode", s.kind + "s"}
		var err error
		private, err = s.checkProjectRoot(filepath.Join(root, parts[0], parts[1]))
		if err != nil {
			return "", err
		}
	default:
		return "", driver.InvalidSelection
	}
	dir := root
	for {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) && dir != root && create {
			if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				return "", ErrStorage
			}
			info, err = os.Lstat(dir)
		}
		if errors.Is(err, os.ErrNotExist) && !create {
			return "", nil
		}
		if err != nil {
			return "", ErrStorage
		}
		if !info.IsDir() || redirected(info) || private != nil && os.SameFile(private, info) {
			return "", ErrUnsafe
		}
		if len(parts) == 0 {
			if private != nil {
				if err := rejectAncestor(info, s.config); err != nil {
					return "", err
				}
			}
			return dir, nil
		}
		dir, parts = filepath.Join(dir, parts[0]), parts[1:]
	}
}

// The endpoint may use a volume GUID while the workspace uses a drive letter.
// Compare directory identities as well as paths, before creating descendants.
func (s Store) checkProjectRoot(project string) (os.FileInfo, error) {
	if pathsecurity.Contains(s.config, project) || pathsecurity.Contains(project, s.config) {
		return nil, ErrUnsafe
	}
	config, err := os.Lstat(s.config)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrStorage
	}
	if !config.IsDir() || redirected(config) {
		return nil, ErrUnsafe
	}
	return config, rejectAncestor(config, s.workspace)
}

func rejectAncestor(root os.FileInfo, path string) error {
	for parent := filepath.Dir(path); parent != path; path, parent = parent, filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err != nil {
			return ErrStorage
		}
		if os.SameFile(root, info) {
			return ErrUnsafe
		}
	}
	return nil
}

// Never open a device, FIFO or redirected entry, even for a lock. Recheck
// file type and link count on the actual handle before reading or locking.
func openRegular(path string, lock bool) (*os.File, error) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if !lock {
			return nil, nil
		}
	case err != nil:
		return nil, ErrStorage
	case !info.Mode().IsRegular() || redirected(info):
		return nil, ErrUnsafe
	}
	file, err := openChecked(path, lock)
	if !lock && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil && !errors.Is(err, ErrUnsafe) && !errors.Is(err, driver.ProfileConflict) {
		return nil, ErrStorage
	}
	return file, err
}

func (s Store) stage(dir string, data []byte) (string, error) {
	file, err := os.CreateTemp(dir, "."+s.kind+"-*.tmp")
	if err != nil {
		return "", ErrStorage
	}
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err != nil || closeErr != nil {
		os.Remove(file.Name())
		return "", ErrStorage
	}
	return file.Name(), nil
}
