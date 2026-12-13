package session

import (
	"bytes"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	mediaTTL      = 10 * time.Minute
	mediaMaxBytes = 16 << 20
	mediaMaxItems = 64
)

var (
	ErrInvalidMedia  = errors.New("invalid media upload")
	ErrMediaNotFound = errors.New("media not found")
	ErrMediaQuota    = errors.New("media quota exceeded")
	ErrMediaStorage  = errors.New("missing, unsafe or damaged media storage")
)

// MediaStore belongs to one Core generation. Core supplies the key of the
// verified workspace and checks tree ownership before using a tree ID.
type MediaStore struct {
	configDir string
	mu        sync.Mutex
	items     map[string]*mediaItem
}

type mediaItem struct {
	ref     providerapi.MediaRef // MediaID is empty while keyed by an upload ID.
	data    []byte
	expires time.Time // zero once a private memory copy is ready
	claim   *MediaClaim
}

// Waiting for Open does not extend the TTL. Once published, the candidate
// must stay pinned until Core knows whether it can release the reservation.
func (item *mediaItem) expired(now time.Time) bool {
	return !item.expires.IsZero() && !now.Before(item.expires) &&
		(item.claim == nil || item.claim.published == "")
}

// OpenMediaStore takes the canonical config root. Only Publish creates files.
func OpenMediaStore(configDir string) (*MediaStore, error) {
	if !filepath.IsAbs(configDir) || filepath.Clean(configDir) != configDir {
		return nil, ErrMediaStorage
	}
	s := NewMemoryMediaStore()
	s.configDir = configDir
	return s, nil
}

func NewMemoryMediaStore() *MediaStore {
	return &MediaStore{items: make(map[string]*mediaItem)}
}

// Reserve the declared size before accepting bytes. An incomplete slot has
// no readable data. Filling it or transferring it to a tree costs no new slot.
func (s *MediaStore) reserveSlotLocked(size int) (*mediaItem, error) {
	now := time.Now()
	used := 0
	for id, item := range s.items {
		if item.expired(now) {
			delete(s.items, id)
			continue
		}
		used += item.ref.Bytes
	}
	if size <= 0 || size > mediaMaxBytes-used || len(s.items) >= mediaMaxItems {
		return nil, ErrMediaQuota
	}
	item := &mediaItem{
		ref:     providerapi.MediaRef{MediaID: NewID(), Bytes: size},
		expires: now.Add(mediaTTL),
	}
	s.items[item.ref.MediaID] = item
	return item, nil
}

// StageImage returns metadata only. TreeID is the optional upload restriction
// until Publish binds the reference to the actual tree.
func (s *MediaStore) StageImage(workspaceKey, treeID, mime string, data []byte) (providerapi.MediaRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.reserveImageLocked(workspaceKey, treeID, mime, data)
	if err != nil {
		return providerapi.MediaRef{}, err
	}
	return item.ref, nil
}

// ReserveGeneratedImage creates a private claim in one critical section.
// Its ID can never be looked up or claimed as a user upload.
func (s *MediaStore) ReserveGeneratedImage(workspaceKey, treeID string, data []byte) (*MediaClaim, error) {
	if treeID == "" {
		return nil, ErrInvalidMedia
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.reserveImageLocked(workspaceKey, treeID, "image/webp", data)
	if err != nil {
		return nil, err
	}
	item.claim = &MediaClaim{store: s, ref: item.ref, generated: true}
	return item.claim, nil
}

func (s *MediaStore) reserveImageLocked(workspaceKey, treeID, mime string, data []byte) (*mediaItem, error) {
	if !treeInputSHA256.MatchString(workspaceKey) || treeID != "" && !treeIDPattern.MatchString(treeID) ||
		providerapi.ValidateImage(mime, data) != nil {
		return nil, ErrInvalidMedia
	}
	item, err := s.reserveSlotLocked(len(data))
	if err != nil {
		return nil, err
	}
	item.data = bytes.Clone(data)
	item.ref.WorkspaceKey, item.ref.TreeID = workspaceKey, treeID
	item.ref.MIME, item.ref.SHA256 = mime, treeInputDigest(item.data)
	return item, nil
}

func (s *MediaStore) stagedLocked(workspaceKey, treeID, mediaID string) *mediaItem {
	item := s.items[mediaID]
	if item == nil || item.ref.MediaID != mediaID || item.data == nil || item.claim != nil || !time.Now().Before(item.expires) ||
		item.ref.WorkspaceKey != workspaceKey || item.ref.TreeID != "" && item.ref.TreeID != treeID ||
		treeID != "" && !treeIDPattern.MatchString(treeID) {
		return nil
	}
	return item
}

// Staged never discovers a bound reference. Core looks those up in committed
// tree records, even when the corresponding copy is missing.
func (s *MediaStore) Staged(workspaceKey, treeID, mediaID string) (providerapi.MediaRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.stagedLocked(workspaceKey, treeID, mediaID)
	if item == nil {
		return providerapi.MediaRef{}, ErrMediaNotFound
	}
	return item.ref, nil
}

// MediaClaim reserves one upload or generation. The claim itself is the owner
// token, so a late Release cannot dislodge a subsequent reservation.
type MediaClaim struct {
	store     *MediaStore
	ref       providerapi.MediaRef
	published string
	generated bool
}

// Reserve accepts an empty tree ID only for a new root with an unscoped upload.
func (s *MediaStore) Reserve(workspaceKey, treeID, mediaID string) (*MediaClaim, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.stagedLocked(workspaceKey, treeID, mediaID)
	if item == nil {
		return nil, ErrMediaNotFound
	}
	claim := &MediaClaim{store: s, ref: item.ref}
	claim.ref.TreeID = treeID
	item.claim = claim
	return claim, nil
}

// Ref is for preflight. Use the result of Publish in the admission record.
func (c *MediaClaim) Ref() providerapi.MediaRef { return c.ref }

// Publish installs an immutable copy before the caller attempts the commit.
func (c *MediaClaim) Publish(treeID string) (providerapi.MediaRef, error) {
	s := c.store
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.items[c.ref.MediaID]
	if item == nil || item.claim != c || c.published != "" || item.expired(time.Now()) ||
		c.ref.TreeID != "" && c.ref.TreeID != treeID || !treeIDPattern.MatchString(treeID) {
		return providerapi.MediaRef{}, ErrMediaNotFound
	}
	ref := c.ref
	ref.TreeID = treeID
	if ref.Validate() != nil || !mediaMatches(ref, item.data) {
		return providerapi.MediaRef{}, ErrMediaStorage
	}
	if s.configDir != "" {
		if err := s.publishMedia(ref, item.data); err != nil {
			return providerapi.MediaRef{}, err
		}
	} else if c.generated {
		// Make the private copy ready before the terminal append. The
		// claim stays exclusive and Release can still discard it.
		item.expires = time.Time{}
	}
	c.published = treeID
	return ref, nil
}

// Seal consumes the ID on success OR an indeterminate commit. Only the
// original, confirmed admission can subsequently authorize use of the copy.
func (c *MediaClaim) Seal() {
	s := c.store
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.items[c.ref.MediaID]
	if item == nil || item.claim != c || c.published == "" {
		return
	}
	if s.configDir != "" {
		delete(s.items, c.ref.MediaID)
		return
	}
	item.ref.TreeID, item.expires, item.claim = c.published, time.Time{}, nil
}

// Release rolls back a definite failure without extending the upload's TTL.
// It may be deferred after Reserve, provided Seal precedes it on uncertainty.
func (c *MediaClaim) Release() {
	s := c.store
	s.mu.Lock()
	defer s.mu.Unlock()
	if item := s.items[c.ref.MediaID]; item != nil && item.claim == c {
		if c.generated {
			delete(s.items, c.ref.MediaID)
			return
		}
		item.claim = nil
	}
}

// ForgetTree runs under Core's tree lock once deletion makes the tree
// invisible. Persistent copies belong to the verified tree deletion manifest.
func (s *MediaStore) ForgetTree(workspaceKey, treeID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, item := range s.items {
		if treeID != "" && item.ref.WorkspaceKey == workspaceKey && item.ref.TreeID == treeID {
			delete(s.items, id)
		}
	}
}

func mediaMatches(ref providerapi.MediaRef, data []byte) bool {
	return len(data) == ref.Bytes && treeInputDigest(data) == ref.SHA256 &&
		(ref.IsVideo() || providerapi.ValidateImage(ref.MIME, data) == nil)
}

// Read requires a reference authorized by Core from a committed record.
// Never use a caller-supplied reference or infer authorization from a file.
func (s *MediaStore) Read(workspaceKey, treeID string, ref providerapi.MediaRef) ([]byte, error) {
	if ref.WorkspaceKey != workspaceKey || ref.TreeID != treeID {
		return nil, ErrMediaNotFound
	}
	if ref.Validate() != nil {
		return nil, ErrMediaStorage
	}
	if s.configDir != "" {
		path, err := s.mediaPath(ref, false)
		if err != nil {
			return nil, err
		}
		return readMediaFile(path, ref)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.items[ref.MediaID]
	if item == nil || !item.expires.IsZero() || item.ref != ref || !mediaMatches(ref, item.data) {
		return nil, ErrMediaStorage
	}
	return bytes.Clone(item.data), nil
}
