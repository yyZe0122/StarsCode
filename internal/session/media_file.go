package session

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Both callers validate ref before descending from the canonical config root.
// The media subtree uses the same private layout as inspectDeleteMedia.
func (s *MediaStore) mediaPath(ref providerapi.MediaRef, create bool) (string, error) {
	dir := s.configDir
	if checkTreeInputDir(dir, false) != nil {
		return "", ErrMediaStorage
	}
	for i, name := range []string{"platform", "v2", "media", ref.WorkspaceKey, ref.TreeID} {
		dir = filepath.Join(dir, name)
		private := i >= 2
		err := checkTreeInputDir(dir, private)
		if create && errors.Is(err, os.ErrNotExist) {
			if err := mkdirTreeInputs(dir); err != nil && !errors.Is(err, os.ErrExist) {
				return "", ErrMediaStorage
			}
			err = checkTreeInputDir(dir, private)
		}
		if err != nil {
			return "", ErrMediaStorage
		}
	}
	return filepath.Join(dir, ref.MediaID), nil
}

func (s *MediaStore) publishMedia(ref providerapi.MediaRef, data []byte) error {
	path, err := s.mediaPath(ref, true)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if err := publishSnapshot(path, data); err != nil && !errors.Is(err, os.ErrExist) {
			return ErrMediaStorage
		}
	}
	// A failed admission can leave a complete copy. Reuse only a verified
	// winner, never replace it, and confirm durability again on retry.
	if _, err := readMediaFile(path, ref); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	for range 6 { // tree, workspace, media, v2, platform, config
		if syncDir(dir) != nil {
			return ErrMediaStorage
		}
		dir = filepath.Dir(dir)
	}
	return nil
}

func readMediaFile(path string, ref providerapi.MediaRef) ([]byte, error) {
	file, err := openTreeInputFile(path, false)
	if err != nil {
		return nil, ErrMediaStorage
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(ref.Bytes)+1))
	if closeErr := file.Close(); err != nil || closeErr != nil || !mediaMatches(ref, data) {
		return nil, ErrMediaStorage
	}
	return data, nil
}
