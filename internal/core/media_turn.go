package core

import (
	"context"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// A claim exists only for a new upload. Reusing a committed reference
// requires the same tree, but never a second claim.
type rootMediaAdmission struct {
	ref   *providerapi.MediaRef
	claim *session.MediaClaim
}

func (m *rootMediaAdmission) reserve(c *Core, key, treeID, mediaID string, videoInput bool, seedModality string) error {
	// The wire ID carries no modality. Check the immutable staged metadata
	// before taking the exclusive claim, even for a host-only seed.
	ref, err := c.media.Staged(key, treeID, mediaID)
	if err != nil {
		return mediaError(err)
	}
	if !videoInput && ref.IsVideo() {
		return errVideoNotNegotiated
	}
	if seedModality != "" && mediaInputModality(ref) != seedModality {
		return localipc.CommandError("invalid_media")
	}
	claim, err := c.media.Reserve(key, treeID, mediaID)
	if err != nil {
		return mediaError(err)
	}
	m.claim, m.ref = claim, new(claim.Ref())
	return nil
}

// The caller releases any reservation on failure. Existing trees are
// checked under their lock, against the binding before a model change.
func (m *rootMediaAdmission) prepare(c *Core, workspaceID string, state *treeState, choice rootChoice, p localipc.StartTurnParams, wf *workflowTurn) error {
	if wf != nil {
		// The graph already checked the star and the consuming planets.
		// A seed is a host transfer, never a supervisor model input.
		if state != nil {
			return nil
		}
		modality, err := wf.seedModality()
		if err != nil || wf.seed == nil {
			return err
		}
		return m.reserve(c, workspaceKey(workspaceID), "", wf.seed.MediaID, p.VideoInput, modality)
	}
	var treeID string
	var committed map[string]providerapi.MediaRef
	var replay []providerapi.MediaRef
	if state != nil && p.Handoff == nil {
		treeID, committed = state.view.TreeID, state.media
		replay = state.rootMedia(state.selection)
		if !p.VideoInput && slices.ContainsFunc(replay, providerapi.MediaRef.IsVideo) {
			return errVideoNotNegotiated
		}
	}
	key := workspaceKey(workspaceID)
	if p.Attachments != nil {
		id := p.Attachments[0].MediaID
		if ref, ok := committed[id]; ok {
			if !p.VideoInput && ref.IsVideo() {
				return errVideoNotNegotiated
			}
			m.ref = &ref
		} else if err := m.reserve(c, key, treeID, id, p.VideoInput, ""); err != nil {
			return err
		}
	}
	snapshot, err := c.loadSnapshot()
	if err != nil {
		return err
	}
	if err := c.checkMediaCapabilities(snapshot, choice.spec.Selection, choice.template, replay, m.ref, p.OutputModality); err != nil {
		return selectionFailure(err)
	}
	// Fail before Resume if any committed input is missing or damaged.
	// Publish checks staged data, and the HTTP encoder rechecks each read.
	if m.ref != nil && m.claim == nil {
		replay = append(replay, *m.ref)
	}
	for _, ref := range replay {
		if _, err := c.media.Read(key, treeID, ref); err != nil {
			return mediaError(err)
		}
	}
	return nil
}

// Copy the complete authorization for one invocation. A driver cannot
// substitute another reference, even from the same tree or with the same ID.
func (c *Core) mediaReader(call *scheduledCall, refs ...providerapi.MediaRef) func(context.Context, providerapi.MediaRef) ([]byte, error) {
	if len(refs) == 0 {
		return nil
	}
	key, treeID := workspaceKey(call.run.workspaceID), call.ref.TreeID
	allowed := make(map[providerapi.MediaRef]bool, len(refs))
	for _, ref := range refs {
		allowed[ref] = true
	}
	return func(ctx context.Context, ref providerapi.MediaRef) ([]byte, error) {
		if !allowed[ref] {
			return nil, errMediaNotFound
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !c.canExecute(call) {
			return nil, context.Canceled
		}
		data, err := c.media.Read(key, treeID, ref)
		return data, mediaError(err)
	}
}
