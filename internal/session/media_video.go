package session

import (
	sha256hash "crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const videoChunkBytes = 256 << 10

// BeginVideo charges the whole upload before accepting the first chunk.
func (s *MediaStore) BeginVideo(workspaceKey, treeID, mime string, size int, sha256 string) (string, error) {
	if !(providerapi.MediaRef{MIME: mime}).IsVideo() {
		return "", ErrInvalidMedia
	}
	return s.BeginUpload(workspaceKey, treeID, mime, size, sha256)
}

// BeginUpload charges the declared size before allocating any storage.
func (s *MediaStore) BeginUpload(workspaceKey, treeID, mime string, size int, sha256 string) (string, error) {
	ref := providerapi.MediaRef{WorkspaceKey: workspaceKey, TreeID: treeID, MIME: mime, Bytes: size, SHA256: sha256}
	if !treeInputSHA256.MatchString(workspaceKey) || treeID != "" && !treeIDPattern.MatchString(treeID) ||
		size <= 0 || !treeInputSHA256.MatchString(sha256) ||
		!(ref.IsVideo() && size <= providerapi.MaxVideoBytes ||
			providerapi.IsImageMIME(mime) && size <= providerapi.MaxInputImageBytes) {
		return "", ErrInvalidMedia
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.reserveSlotLocked(size)
	if err != nil {
		return "", err
	}
	uploadID := item.ref.MediaID
	item.ref = ref
	item.digest = sha256hash.New()
	if s.configDir == "" {
		item.data = make([]byte, 0, size)
	} else if err := s.createUpload(item, uploadID); err != nil {
		s.dropLocked(uploadID, item)
		return "", err
	}
	return uploadID, nil
}

// An omitted tree is part of the upload identity, never a wildcard.
func (s *MediaStore) uploadLocked(workspaceKey, treeID, uploadID, imageMIME string) *mediaItem {
	item := s.items[uploadID]
	if item == nil || item.ref.MediaID != "" || item.ref.WorkspaceKey != workspaceKey || item.ref.TreeID != treeID ||
		item.ref.IsVideo() != (imageMIME == "") || imageMIME != "" && item.ref.MIME != imageMIME {
		return nil
	}
	if item.expired(time.Now()) {
		s.dropLocked(uploadID, item)
		return nil
	}
	return item
}

// ChunkVideo accepts exactly the next full chunk or the remaining tail.
func (s *MediaStore) ChunkVideo(workspaceKey, treeID, uploadID string, offset int, data []byte) (int, error) {
	return s.ChunkUpload(workspaceKey, treeID, uploadID, "", offset, data)
}

func (s *MediaStore) ChunkUpload(workspaceKey, treeID, uploadID, imageMIME string, offset int, data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.uploadLocked(workspaceKey, treeID, uploadID, imageMIME)
	if item == nil {
		return 0, ErrMediaNotFound
	}
	limit := min(videoChunkBytes, item.ref.Bytes-item.written)
	if offset != item.written || len(data) == 0 || len(data) > limit || item.ref.IsVideo() && len(data) != limit {
		// A video client may correct a rejected chunk at the same offset.
		if !item.ref.IsVideo() {
			s.dropLocked(uploadID, item)
		}
		return 0, ErrInvalidMedia
	}
	if item.writer != nil {
		if n, err := item.writer.Write(data); err != nil || n != len(data) {
			s.dropLocked(uploadID, item)
			return 0, ErrMediaStorage
		}
	} else {
		item.data = append(item.data, data...)
	}
	if offset < len(item.header) {
		copy(item.header[offset:], data)
	}
	item.digest.Write(data)
	item.written += len(data)
	return item.written, nil
}

// CommitVideo consumes a complete upload even on validation failure. Success
// transfers the slot and its bytes to a new, claimable ID under the same lock.
func (s *MediaStore) CommitVideo(workspaceKey, treeID, uploadID string) (providerapi.MediaRef, error) {
	return s.CommitUpload(workspaceKey, treeID, uploadID, "")
}

func (s *MediaStore) CommitUpload(workspaceKey, treeID, uploadID, imageMIME string) (providerapi.MediaRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.uploadLocked(workspaceKey, treeID, uploadID, imageMIME)
	if item == nil {
		return providerapi.MediaRef{}, ErrMediaNotFound
	}
	if item.ref.IsVideo() && item.written != item.ref.Bytes {
		// Like a rejected video chunk, a premature commit is retryable.
		return providerapi.MediaRef{}, ErrInvalidMedia
	}
	if err := s.completeUpload(item); err != nil {
		s.dropLocked(uploadID, item)
		return providerapi.MediaRef{}, err
	}
	item.timer.Stop()
	delete(s.items, uploadID)
	item.ref.MediaID = NewID()
	item.digest = nil
	s.stageLocked(item.ref.MediaID, item)
	return item.ref, nil
}

func (s *MediaStore) completeUpload(item *mediaItem) error {
	ref := item.ref
	if item.written != ref.Bytes || hex.EncodeToString(item.digest.Sum(nil)) != ref.SHA256 ||
		!mediaHeaderMatches(ref.MIME, item.header[:min(ref.Bytes, len(item.header))]) {
		return ErrInvalidMedia
	}
	data := item.data
	if item.writer != nil {
		if _, err := s.mediaDir(false, mediaStagingDir); err != nil {
			return err
		}
		syncErr := item.writer.Sync()
		closeErr := item.writer.Close()
		item.writer = nil
		if syncErr != nil || closeErr != nil {
			return ErrMediaStorage
		}
		// Only the existing video container parsers require a contiguous
		// buffer. An image is verified in bounded blocks.
		length := 0
		if ref.IsVideo() {
			length = ref.Bytes
		}
		var err error
		data, err = readMediaFile(item.path, ref, 0, length)
		if err != nil {
			return err
		}
	}
	switch ref.MIME {
	case "video/mp4":
		item.ref.DurationMS = mp4DurationMS(data)
	case "video/webm":
		item.ref.DurationMS = webmDurationMS(data)
	default:
		return nil
	}
	if item.ref.DurationMS <= 0 || item.ref.DurationMS > providerapi.MaxVideoDurationMS {
		return ErrInvalidMedia
	}
	return nil
}
