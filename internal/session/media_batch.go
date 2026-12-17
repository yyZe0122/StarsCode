package session

import (
	"context"
	"slices"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type pendingImageKey struct{}

// A Native image turn has one leased writer. Its packing pass must see the
// new user message, but a rejected request must leave no durable replay.
type pendingImage struct {
	id, token string
	store     *Store
	record    Record
}

func pendingInput(ctx context.Context, id string) *pendingImage {
	p, _ := ctx.Value(pendingImageKey{}).(*pendingImage)
	if p != nil && p.id == id {
		return p
	}
	return nil
}

// WithPendingImage keeps the provisional tail local to this invocation.
// Commit once, under the same lease, when the encoder confirms this batch.
func WithPendingImage(ctx context.Context, id string) (context.Context, func(context.Context, []providerapi.MediaRef) error) {
	p := &pendingImage{id: id}
	return context.WithValue(ctx, pendingImageKey{}, p), func(ctx context.Context, refs []providerapi.MediaRef) error {
		if p.store == nil {
			return nil
		}
		current := p.record.Message.MediaRefs()
		if len(refs) < len(current) || !slices.Equal(refs[len(refs)-len(current):], current) {
			return ErrInvalidMedia
		}
		_, err := p.store.write(ctx, id, p.token, logEvent{Message: &logMessage{Message: p.record.Message, Usage: p.record.Usage}})
		if err == nil {
			*p = pendingImage{}
		}
		return err
	}
}

// MediaBatch owns only the new uploads in a turn. Previously committed
// references are never renamed, released or deleted by a later admission.
type MediaBatch struct {
	store  *MediaStore
	claims []*MediaClaim
}

// ReserveBatch verifies one object at a time so a large turn does not
// monopolize the spool. Recheck every ID under one lock before changing
// any owner, including expiry or a competing admission during preflight.
func (s *MediaStore) ReserveBatch(ctx context.Context, workspaceKey, treeID string, refs []providerapi.MediaRef) (*MediaBatch, error) {
	if len(refs) == 0 || providerapi.ValidateTurnMedia(refs) != nil {
		return nil, ErrInvalidMedia
	}
	b := &MediaBatch{store: s, claims: make([]*MediaClaim, len(refs))}
	for i, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := s.verifyStaged(workspaceKey, treeID, ref); err != nil {
			return nil, err
		}
		b.claims[i] = &MediaClaim{store: s, ref: ref}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, ref := range refs {
		if s.stagedLocked(workspaceKey, treeID, ref.MediaID) == nil {
			return nil, ErrMediaNotFound
		}
	}
	for _, claim := range b.claims {
		s.items[claim.ref.MediaID].claim = claim
	}
	return b, nil
}

func (s *MediaStore) verifyStaged(workspaceKey, treeID string, ref providerapi.MediaRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item := s.stagedLocked(workspaceKey, treeID, ref.MediaID)
	if item == nil {
		return ErrMediaNotFound
	}
	want := item.ref
	want.TreeID = treeID
	if want != ref {
		return ErrMediaNotFound
	}
	if item.path != "" {
		if _, err := s.mediaDir(false, mediaStagingDir); err != nil {
			return err
		}
		if _, err := readMediaFile(item.path, ref, 0, 0); err == nil {
			return nil
		}
	} else if mediaMatches(ref, item.data) {
		return nil
	}
	s.dropLocked(ref.MediaID, item)
	return ErrMediaStorage
}

// Publish must precede the single tree append. Undo every candidate on the
// first failure, including a cancellation between files.
func (b *MediaBatch) Publish(ctx context.Context, treeID string) error {
	b.store.mu.Lock()
	defer b.store.mu.Unlock()
	if b.claims[0].published != "" {
		return ErrMediaNotFound
	}
	for i, claim := range b.claims {
		if err := ctx.Err(); err != nil {
			b.abortLocked()
			return err
		}
		// All files belong to one tree. Sync its directory chain only once.
		if _, err := claim.publishLocked(treeID, i == len(b.claims)-1); err != nil {
			b.abortLocked()
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		b.abortLocked()
		return err
	}
	return nil
}

// Seal consumes all IDs on a confirmed or indeterminate append.
func (b *MediaBatch) Seal() {
	b.store.mu.Lock()
	defer b.store.mu.Unlock()
	for _, claim := range b.claims {
		claim.sealLocked()
	}
}

// Abort releases every claim on a definite rejection.
func (b *MediaBatch) Abort() {
	b.store.mu.Lock()
	defer b.store.mu.Unlock()
	b.abortLocked()
}

func (b *MediaBatch) abortLocked() {
	for _, claim := range b.claims {
		claim.releaseLocked()
	}
}
