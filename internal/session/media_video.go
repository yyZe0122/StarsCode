package session

import (
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const videoChunkBytes = 256 << 10

// BeginVideo charges the whole upload before accepting the first chunk.
func (s *MediaStore) BeginVideo(workspaceKey, treeID, mime string, size int, sha256 string) (string, error) {
	ref := providerapi.MediaRef{WorkspaceKey: workspaceKey, TreeID: treeID, MIME: mime, Bytes: size, SHA256: sha256}
	if !treeInputSHA256.MatchString(workspaceKey) || treeID != "" && !treeIDPattern.MatchString(treeID) ||
		!ref.IsVideo() || size <= 0 || size > providerapi.MaxVideoBytes || !treeInputSHA256.MatchString(sha256) {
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
	item.data = make([]byte, 0, size)
	return uploadID, nil
}

// An omitted tree is part of the upload identity, never a wildcard.
func (s *MediaStore) videoUploadLocked(workspaceKey, treeID, uploadID string) *mediaItem {
	item := s.items[uploadID]
	if item == nil || item.ref.MediaID != "" || item.ref.WorkspaceKey != workspaceKey || item.ref.TreeID != treeID {
		return nil
	}
	if item.expired(time.Now()) {
		delete(s.items, uploadID)
		return nil
	}
	return item
}

// ChunkVideo accepts exactly the next full chunk or the remaining tail.
func (s *MediaStore) ChunkVideo(workspaceKey, treeID, uploadID string, offset int, data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.videoUploadLocked(workspaceKey, treeID, uploadID)
	if item == nil {
		return 0, ErrMediaNotFound
	}
	if offset != len(item.data) || len(data) == 0 || len(data) != min(videoChunkBytes, item.ref.Bytes-offset) {
		return 0, ErrInvalidMedia
	}
	item.data = append(item.data, data...)
	return len(item.data), nil
}

// CommitVideo consumes a complete upload even on validation failure. Success
// transfers the slot and its bytes to a new, claimable ID under the same lock.
func (s *MediaStore) CommitVideo(workspaceKey, treeID, uploadID string) (providerapi.MediaRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.videoUploadLocked(workspaceKey, treeID, uploadID)
	if item == nil {
		return providerapi.MediaRef{}, ErrMediaNotFound
	}
	if len(item.data) != item.ref.Bytes {
		return providerapi.MediaRef{}, ErrInvalidMedia
	}
	delete(s.items, uploadID)
	if treeInputDigest(item.data) != item.ref.SHA256 {
		return providerapi.MediaRef{}, ErrInvalidMedia
	}
	switch item.ref.MIME {
	case "video/mp4":
		item.ref.DurationMS = mp4DurationMS(item.data)
	case "video/webm":
		item.ref.DurationMS = webmDurationMS(item.data)
	}
	if item.ref.DurationMS <= 0 || item.ref.DurationMS > providerapi.MaxVideoDurationMS {
		return providerapi.MediaRef{}, ErrInvalidMedia
	}
	item.ref.MediaID = NewID()
	item.expires = time.Now().Add(mediaTTL)
	s.items[item.ref.MediaID] = item
	return item.ref, nil
}
