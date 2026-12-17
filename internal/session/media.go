package session

import (
	"bytes"
	"context"
	"errors"
	"hash"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	PersistentMediaStageBytes = 1 << 30
	PersistentMediaStageItems = 128
	MediaStageTTL             = 10 * time.Minute
	memoryMediaMaxBytes       = 16 << 20
	memoryMediaMaxItems       = 64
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
	lifetime  sync.Once
	mu        sync.Mutex
	closed    bool
	items     map[string]*mediaItem
}

type mediaItem struct {
	ref     providerapi.MediaRef // MediaID is empty while keyed by an upload ID.
	data    []byte               // ephemeral uploads and bounded inline images
	path    string               // private, file-backed chunked upload
	retry   string               // same-tree inline copy awaiting a direct retry
	writer  *os.File
	digest  hash.Hash
	header  [12]byte
	written int
	timer   *time.Timer
	expires time.Time // zero once a private memory copy is ready
	claim   *MediaClaim
}

// Waiting for Open does not extend the TTL. Once published, the candidate
// must stay pinned until Core knows whether it can release the reservation.
func (item *mediaItem) expired(now time.Time) bool {
	return !item.expires.IsZero() && !now.Before(item.expires) &&
		(item.claim == nil || item.claim.published == "")
}

// The persistent Core already holds the exclusive endpoint for this root.
func OpenMediaStore(configDir string) (*MediaStore, error) {
	if !filepath.IsAbs(configDir) || filepath.Clean(configDir) != configDir {
		return nil, ErrMediaStorage
	}
	s := NewMemoryMediaStore()
	s.configDir = configDir
	if err := s.clearStaging(); err != nil {
		return nil, err
	}
	return s, nil
}

func NewMemoryMediaStore() *MediaStore {
	return &MediaStore{items: make(map[string]*mediaItem)}
}

// BindLifetime registers once under an active Core operation. Shutdown waits
// for cleanup, but an idle Core need not stay alive for an upload's TTL.
func (s *MediaStore) BindLifetime(ctx context.Context, workers *sync.WaitGroup) {
	s.lifetime.Do(func() {
		workers.Add(1)
		context.AfterFunc(ctx, func() {
			defer workers.Done()
			s.mu.Lock()
			defer s.mu.Unlock()
			s.closed = true
			for id, item := range s.items {
				// An in-flight append still owns its candidate until confirmation.
				if item.claim == nil || item.claim.published == "" {
					s.dropLocked(id, item)
				}
			}
		})
	})
}

func (s *MediaStore) stageLocked(id string, item *mediaItem) {
	s.items[id] = item
	item.expires = time.Now().Add(MediaStageTTL)
	item.timer = time.AfterFunc(MediaStageTTL, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.items[id] == item && item.expired(time.Now()) {
			s.dropLocked(id, item)
		}
	})
}

func (s *MediaStore) dropLocked(id string, item *mediaItem) {
	delete(s.items, id)
	item.timer.Stop()
	if item.writer != nil {
		_ = item.writer.Close()
	}
	if item.path != "" {
		if _, err := s.mediaDir(false, mediaStagingDir); err == nil {
			_ = os.Remove(item.path)
		}
	}
	if item.retry != "" {
		_ = os.Remove(item.retry)
	}
}

// Reserve the declared size before accepting bytes. An incomplete slot has
// no readable data. Filling it or transferring it to a tree costs no new slot.
func (s *MediaStore) reserveSlotLocked(size int) (*mediaItem, error) {
	if s.closed {
		return nil, ErrMediaStorage
	}
	maxBytes, maxItems := memoryMediaMaxBytes, memoryMediaMaxItems
	if s.configDir != "" {
		maxBytes, maxItems = PersistentMediaStageBytes, PersistentMediaStageItems
	}
	now := time.Now()
	used := 0
	for id, item := range s.items {
		if item.expired(now) {
			s.dropLocked(id, item)
			continue
		}
		used += item.ref.Bytes
	}
	if size <= 0 || size > maxBytes-used || len(s.items) >= maxItems {
		return nil, ErrMediaQuota
	}
	item := &mediaItem{ref: providerapi.MediaRef{MediaID: NewID(), Bytes: size}}
	s.stageLocked(item.ref.MediaID, item)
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
	if item != nil && item.expired(time.Now()) {
		s.dropLocked(mediaID, item)
		return nil
	}
	if item == nil || item.ref.MediaID != mediaID || item.claim != nil || item.expires.IsZero() ||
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
	created   string // exclusive publication owned by this claim, if any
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
	return c.publishLocked(treeID, true)
}

func (c *MediaClaim) publishLocked(treeID string, syncDirs bool) (providerapi.MediaRef, error) {
	s := c.store
	item := s.items[c.ref.MediaID]
	if item == nil || item.claim != c || c.published != "" || item.expired(time.Now()) ||
		c.ref.TreeID != "" && c.ref.TreeID != treeID || !treeIDPattern.MatchString(treeID) {
		return providerapi.MediaRef{}, ErrMediaNotFound
	}
	ref := c.ref
	ref.TreeID = treeID
	if ref.Validate() != nil || item.path == "" && !mediaMatches(ref, item.data) {
		return providerapi.MediaRef{}, ErrMediaStorage
	}
	if s.configDir != "" {
		if err := c.publishMedia(ref, item, syncDirs); err != nil {
			if c.created != "" {
				c.releaseLocked()
			}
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
	c.sealLocked()
}

func (c *MediaClaim) sealLocked() {
	s := c.store
	item := s.items[c.ref.MediaID]
	if item == nil || item.claim != c || c.published == "" {
		return
	}
	item.timer.Stop()
	if s.configDir != "" || s.closed {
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
	// A direct, tree-scoped inline retry can reuse the same snapshot until
	// expiry. Batch aborts and generated outputs release their own copies.
	if item := s.items[c.ref.MediaID]; item != nil && item.claim == c && !c.generated &&
		item.path == "" && c.created != "" && item.ref.TreeID == c.published {
		item.retry, c.created = c.created, ""
	}
	c.releaseLocked()
}

func (c *MediaClaim) releaseLocked() {
	s := c.store
	item := s.items[c.ref.MediaID]
	if item == nil || item.claim != c {
		return
	}
	item.claim = nil
	discard := c.generated || s.closed || item.expired(time.Now())
	if c.created != "" {
		// Return a valid upload to its original slot without extending its
		// deadline. Do not touch an existing winner or another claim's ID.
		if item.path != "" && !discard && renameDirExclusive(c.created, item.path) == nil {
			return
		}
		_ = os.Remove(c.created)
		if item.path != "" {
			// The old staging name is no longer ours.
			item.path, discard = "", true
		}
	}
	if discard {
		s.dropLocked(c.ref.MediaID, item)
	}
}

// ForgetTree runs under Core's tree lock once deletion makes the tree
// invisible. Persistent copies belong to the verified tree deletion manifest.
func (s *MediaStore) ForgetTree(workspaceKey, treeID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, item := range s.items {
		if treeID != "" && item.ref.WorkspaceKey == workspaceKey && item.ref.TreeID == treeID {
			s.dropLocked(id, item)
		}
	}
}

func mediaMatches(ref providerapi.MediaRef, data []byte) bool {
	return len(data) == ref.Bytes && treeInputDigest(data) == ref.SHA256 && mediaHeaderMatches(ref.MIME, data)
}

func mediaHeaderMatches(mime string, data []byte) bool {
	switch mime {
	case "video/mp4":
		return len(data) >= 8 && string(data[4:8]) == "ftyp"
	case "video/webm":
		return bytes.HasPrefix(data, []byte("\x1a\x45\xdf\xa3"))
	default:
		return providerapi.ValidateInputImage(mime, data) == nil
	}
}

// Read requires a reference authorized by Core from a committed record.
// Never use a caller-supplied reference or infer authorization from a file.
func (s *MediaStore) Read(workspaceKey, treeID string, ref providerapi.MediaRef) ([]byte, error) {
	return s.ReadRange(workspaceKey, treeID, ref, 0, ref.Bytes)
}

// ReadRange verifies the full object even for a zero-length preflight.
func (s *MediaStore) ReadRange(workspaceKey, treeID string, ref providerapi.MediaRef, offset, length int) ([]byte, error) {
	if ref.WorkspaceKey != workspaceKey || ref.TreeID != treeID {
		return nil, ErrMediaNotFound
	}
	if ref.Validate() != nil || offset < 0 || length < 0 || length > ref.Bytes-offset {
		return nil, ErrMediaStorage
	}
	if s.configDir != "" {
		path, err := s.mediaPath(ref, false)
		if err != nil {
			return nil, err
		}
		return readMediaFile(path, ref, offset, length)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.items[ref.MediaID]
	if item == nil || !item.expires.IsZero() || item.ref != ref || !mediaMatches(ref, item.data) {
		return nil, ErrMediaStorage
	}
	return bytes.Clone(item.data[offset : offset+length]), nil
}
