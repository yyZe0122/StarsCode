package session

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const mediaStagingDir = "media-staging"

// Upload IDs and claims live for one Core generation. Only remove direct
// children of the verified spool. Remove fails on a nonempty directory.
func (s *MediaStore) clearStaging() error {
	dir := s.configDir
	for _, part := range []string{"", "platform", "v2", mediaStagingDir} {
		dir = filepath.Join(dir, part)
		err := checkTreeInputDir(dir, part == mediaStagingDir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return ErrMediaStorage
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ErrMediaStorage
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			if checkTreeInputDir(path, false) != nil {
				return ErrMediaStorage
			}
		} else if regular, err := isSingleLinkRegularFile(path); err != nil || !regular {
			return ErrMediaStorage
		}
		if os.Remove(path) != nil {
			return ErrMediaStorage
		}
	}
	return nil
}

// Below platform/v2 both the spool and the bound tree layout are private.
func (s *MediaStore) mediaDir(create bool, parts ...string) (string, error) {
	dir := s.configDir
	if checkTreeInputDir(dir, false) != nil {
		return "", ErrMediaStorage
	}
	for i, name := range append([]string{"platform", "v2"}, parts...) {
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
	return dir, nil
}

func (s *MediaStore) createUpload(item *mediaItem, id string) error {
	dir, err := s.mediaDir(true, mediaStagingDir)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, id)
	file, err := openTreeInputFile(path, true)
	if err != nil {
		return ErrMediaStorage
	}
	item.path, item.writer = path, file
	return nil
}

// All callers validate the bound reference before deriving the path.
func (s *MediaStore) mediaPath(ref providerapi.MediaRef, create bool) (string, error) {
	dir, err := s.mediaDir(create, "media", ref.WorkspaceKey, ref.TreeID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, ref.MediaID), nil
}

// The spool file was synced and closed at upload commit. Move it without
// replacement, retaining ownership of exactly the names created by this
// admission until the journal decides their fate.
func (c *MediaClaim) publishMedia(ref providerapi.MediaRef, item *mediaItem, syncDirs bool) error {
	path, err := c.store.mediaPath(ref, true)
	if err != nil {
		return err
	}
	if item.path != "" {
		if _, err := c.store.mediaDir(false, mediaStagingDir); err != nil {
			return err
		}
		err = renameDirExclusive(item.path, path)
	} else {
		err = publishSnapshot(path, item.data)
	}
	if err == nil {
		c.created = path
	} else if !errors.Is(err, os.ErrExist) || item.path != "" {
		if item.path != "" && errors.Is(err, os.ErrNotExist) {
			c.store.dropLocked(ref.MediaID, item)
		}
		return ErrMediaStorage
	}
	// Only an identical, secure copy may win an inline retry. A preexisting
	// winner is never removed by rollback.
	if _, err := readMediaFile(path, ref, 0, 0); err != nil {
		if item.path != "" {
			// The moved file failed integrity checks. It must not become a
			// retryable staged ID when the rest of the batch rolls back.
			_ = os.Remove(c.created)
			item.path = ""
			c.store.dropLocked(ref.MediaID, item)
		}
		return err
	}
	if !syncDirs {
		return nil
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

// Read and hash the exact same byte stream. Verification-only and IPC range
// reads never allocate a full image. A driver gets exactly one result buffer.
func readMediaFile(path string, ref providerapi.MediaRef, offset, length int) ([]byte, error) {
	file, err := openTreeInputFile(path, false)
	if err != nil {
		return nil, ErrMediaStorage
	}
	data := make([]byte, length)
	err = scanMediaFile(file, ref, offset, data)
	if closeErr := file.Close(); err != nil || closeErr != nil {
		return nil, ErrMediaStorage
	}
	return data, nil
}

func scanMediaFile(file *os.File, ref providerapi.MediaRef, offset int, data []byte) error {
	buf := data
	if len(data) != ref.Bytes {
		buf = make([]byte, min(64<<10, ref.Bytes))
	}
	digest := sha256.New()
	for pos := 0; pos < ref.Bytes; {
		end := min(pos+len(buf), ref.Bytes)
		block := buf[:end-pos]
		if _, err := io.ReadFull(file, block); err != nil || pos == 0 && !mediaHeaderMatches(ref.MIME, block) {
			return ErrMediaStorage
		}
		digest.Write(block)
		if start := max(offset, pos); start < end && start < offset+len(data) && len(data) != ref.Bytes {
			copy(data[start-offset:], block[start-pos:])
		}
		pos = end
	}
	var tail [1]byte
	if n, err := file.Read(tail[:]); n != 0 || err != io.EOF || hex.EncodeToString(digest.Sum(nil)) != ref.SHA256 {
		return ErrMediaStorage
	}
	return nil
}
