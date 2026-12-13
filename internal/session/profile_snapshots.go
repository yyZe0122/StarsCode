package session

import (
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
)

var (
	errProfileSnapshotRead  = errors.New("cannot read private profile snapshot")
	errProfileSnapshotWrite = errors.New("cannot publish private profile snapshot")
	profileSnapshots        = snapshotFiles{"profile-snapshots", errProfileSnapshotRead, errProfileSnapshotWrite}
)

// WriteProfileSnapshot publishes the caller's canonical bytes under their
// digest. Existing files, including damaged ones, are never replaced.
func WriteProfileSnapshot(configDir string, data []byte) error {
	_, err := profileSnapshots.write(configDir, data)
	return err
}

// ReadProfileSnapshot opens only the requested revision, without creating
// directories, and verifies the bounded file before returning its bytes.
func ReadProfileSnapshot(configDir, revision string, limit int) ([]byte, error) {
	return profileSnapshots.read(configDir, revision, limit)
}

// Only the fixed snapshot stores in this package choose a directory name.
type snapshotFiles struct {
	dir               string
	readErr, writeErr error
}

func (s snapshotFiles) write(configDir string, data []byte) (string, error) {
	revision := treeInputDigest(data)
	path, err := s.path(configDir, revision, true)
	if err != nil {
		return "", s.writeErr
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if err := publishSnapshot(path, data); err != nil && !errors.Is(err, os.ErrExist) {
			return "", s.writeErr
		}
	}
	// Reopen the winner, including on concurrent publication and reuse.
	if _, err := s.readFile(path, revision, len(data)); err != nil {
		return "", err
	}
	// A concurrent creator may not have synced the directory chain yet.
	dir := filepath.Dir(path)
	for range 4 { // snapshot directory, v2, platform, config root
		if syncDir(dir) != nil {
			return "", s.writeErr
		}
		dir = filepath.Dir(dir)
	}
	return revision, nil
}

// Unlike tree inputs, snapshots have no enclosing tree lock. Use an exclusive
// rename so readers never see the two-link interval of a Unix link/unlink.
func publishSnapshot(path string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(path), ".snapshot-"+rand.Text())
	file, err := openTreeInputFile(tmp, true)
	if err != nil {
		return err
	}
	if err = writeTreeFile(file, data); err == nil {
		err = renameDirExclusive(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (s snapshotFiles) read(configDir, revision string, limit int) ([]byte, error) {
	path, err := s.path(configDir, revision, false)
	if err != nil {
		return nil, s.readErr
	}
	return s.readFile(path, revision, limit)
}

func (s snapshotFiles) readFile(path, revision string, limit int) ([]byte, error) {
	file, err := openTreeInputFile(path, false)
	if err != nil {
		return nil, s.readErr
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if closeErr := file.Close(); err != nil || closeErr != nil || len(data) > limit || treeInputDigest(data) != revision {
		return nil, s.readErr
	}
	return data, nil
}

func (s snapshotFiles) path(configDir, revision string, create bool) (string, error) {
	if !treeInputSHA256.MatchString(revision) || !filepath.IsAbs(configDir) || filepath.Clean(configDir) != configDir {
		return "", s.readErr
	}
	if err := checkTreeInputDir(configDir, false); err != nil {
		return "", err
	}
	dir := configDir
	for _, name := range []string{"platform", "v2", s.dir} {
		dir = filepath.Join(dir, name)
		private := name == s.dir
		err := checkTreeInputDir(dir, private)
		if create && errors.Is(err, os.ErrNotExist) {
			if err := mkdirTreeInputs(dir); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			err = checkTreeInputDir(dir, private)
		}
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, revision+".json"), nil
}
