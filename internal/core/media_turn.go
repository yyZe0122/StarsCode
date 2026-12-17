package core

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Refs stay in wire order. The batch owns only newly staged attachments.
type rootMediaAdmission struct {
	refs   []providerapi.MediaRef
	staged []providerapi.MediaRef
	replay []providerapi.MediaRef
	batch  *session.MediaBatch
	life   context.Context
}

func (m *rootMediaAdmission) finish(preserve bool) {
	if m.batch == nil {
		return
	}
	if preserve {
		m.batch.Seal()
	} else {
		m.batch.Abort()
	}
	m.batch = nil
}

func (m *rootMediaAdmission) publish(treeID string, started *startRecord) error {
	for _, ref := range m.refs {
		if ref.TreeID != "" && ref.TreeID != treeID {
			m.finish(false)
			return errMediaNotFound
		}
	}
	if m.batch != nil {
		if err := m.batch.Publish(m.life, treeID); err != nil {
			if m.life.Err() != nil {
				return errClosing
			}
			return mediaError(err)
		}
		for i := range m.refs {
			m.refs[i].TreeID = treeID
		}
	}
	if len(m.refs) == 1 {
		started.Media = &m.refs[0]
	} else if len(m.refs) > 1 {
		started.Attachments = m.refs
	}
	return nil
}

// The wire ID carries no modality. Verify the immutable metadata before
// taking a claim, including for a workflow's single host-only seed.
func (m *rootMediaAdmission) inspect(c *Core, key, treeID string, items []localipc.MediaAttachment, committed map[string]providerapi.MediaRef, videoInput bool, seedModality string) error {
	if items == nil && seedModality == "" {
		return nil
	}
	if len(items) == 0 || len(items) > providerapi.MaxImagesPerTurn || seedModality != "" && len(items) != 1 {
		return localipc.CommandError("invalid_media")
	}
	refs := make([]providerapi.MediaRef, len(items))
	var staged []providerapi.MediaRef
	for i, item := range items {
		ref, bound := committed[item.MediaID]
		if bound {
			if ref.MediaID != item.MediaID || ref.WorkspaceKey != key || ref.TreeID != treeID || ref.Validate() != nil {
				return errStorage
			}
		} else {
			var err error
			ref, err = c.media.Staged(key, treeID, item.MediaID)
			if err != nil {
				return mediaError(err)
			}
			ref.TreeID = treeID
			staged = append(staged, ref)
		}
		if ref.IsVideo() && !videoInput {
			return errVideoNotNegotiated
		}
		if ref.IsVideo() && len(items) != 1 || seedModality != "" &&
			(mediaInputModality(ref) != seedModality || !ref.IsVideo() && ref.Bytes > providerapi.MaxImageBytes) {
			return localipc.CommandError("invalid_media")
		}
		refs[i] = ref
	}
	if providerapi.ValidateTurnMedia(refs) != nil {
		return localipc.CommandError("invalid_media")
	}
	m.refs, m.staged = refs, staged
	return nil
}

// ReserveBatch verifies the entire spool. No candidate may reach this
// point before the metadata-only request budget has passed.
func (m *rootMediaAdmission) reserve(c *Core, key, treeID string) error {
	if len(m.staged) == 0 {
		return nil
	}
	store, ok := c.media.(*session.MediaStore)
	if !ok {
		return errStorage
	}
	batch, err := store.ReserveBatch(c.life, key, treeID, m.staged)
	if err != nil {
		if c.life.Err() != nil {
			return errClosing
		}
		return mediaError(err)
	}
	m.batch, m.life = batch, c.life
	return nil
}

func (m *rootMediaAdmission) first() *providerapi.MediaRef {
	if len(m.refs) == 0 {
		return nil
	}
	return &m.refs[0]
}

// Reserve a fresh upload once, before any paid selection. Only the local
// admission sees the reference. A workflow seed is a host-only transfer.
func (m *rootMediaAdmission) prepareFresh(c *Core, workspaceID string, roots []rootChoice, p localipc.StartTurnParams, wf *workflowTurn) ([]rootChoice, error) {
	key := workspaceKey(workspaceID)
	if wf != nil {
		modality, err := wf.seedModality()
		if err != nil || wf.seed == nil {
			return roots, err
		}
		if err := m.inspect(c, key, "", []localipc.MediaAttachment{{MediaID: wf.seed.MediaID}}, nil, p.VideoInput, modality); err != nil {
			return nil, err
		}
		return roots, m.reserve(c, key, "")
	}
	if !p.HasAttachments() {
		return roots, nil // admitRoot already checked text input and output.
	}
	if err := m.inspect(c, key, "", p.AttachmentList(), nil, p.VideoInput, ""); err != nil {
		return nil, err
	}
	var problem error
	valid := roots[:0]
	for _, choice := range roots {
		inputBytes := imageInputBytes(choice.snapshot, p.Input, choice.adapter.kind == nativeDriver)
		if err := c.checkMediaInputs(choice, nil, m.refs, inputBytes); err != nil {
			problem = err
			continue
		}
		valid = append(valid, choice)
	}
	if len(valid) == 0 {
		return nil, selectionFailure(problem)
	}
	return valid, m.reserve(c, key, "")
}

// Existing trees are checked under their lock against the prior binding.
func (m *rootMediaAdmission) prepareResume(c *Core, workspaceID string, state *treeState, choice rootChoice, p localipc.StartTurnParams, w *workspace) error {
	key := workspaceKey(workspaceID)
	var treeID string
	var committed map[string]providerapi.MediaRef
	var replay []providerapi.MediaRef
	if choice.spec.Selection.BackendRef != "" {
		treeID, committed = state.view.TreeID, state.media
		replay = state.rootMedia(choice.spec.Selection)
		if !p.VideoInput && slices.ContainsFunc(replay, providerapi.MediaRef.IsVideo) {
			return errVideoNotNegotiated
		}
		for i, ref := range replay {
			if ref.MediaID != state.rootMediaIDs[choice.spec.Selection.BackendRef][i] ||
				ref.WorkspaceKey != key || ref.TreeID != treeID || ref.Validate() != nil {
				return errStorage
			}
		}
	}
	if err := m.inspect(c, key, treeID, p.AttachmentList(), committed, p.VideoInput, ""); err != nil {
		return err
	}
	var historyBytes int
	if w != nil && choice.adapter.kind == nativeDriver && (len(replay) != 0 && !replay[0].IsVideo() || len(m.refs) != 0 && !m.refs[0].IsVideo()) {
		var err error
		replay, historyBytes, err = c.nativeImageHistory(w, choice, replay)
		if err != nil {
			return err
		}
	}
	if p.Handoff != nil {
		historyBytes += jsonTextBytes(p.Handoff.Body)
	}
	if len(replay) != 0 || len(m.refs) != 0 {
		historyBytes += imageInputBytes(choice.snapshot, p.Input, choice.adapter.kind == nativeDriver)
	}
	if err := c.checkMediaInputs(choice, replay, m.refs, historyBytes); err != nil {
		return selectionFailure(err)
	}
	if err := m.reserve(c, key, treeID); err != nil {
		return err
	}
	m.replay = replay
	// Fail before Resume if any committed input is missing or damaged.
	for _, ref := range m.refs {
		if _, bound := committed[ref.MediaID]; bound {
			replay = append(replay, ref)
		}
	}
	for _, ref := range replay {
		if c.life.Err() != nil {
			return errClosing
		}
		if _, err := c.readMediaRange(key, treeID, ref, 0, 0); err != nil {
			return err
		}
	}
	return nil
}

// The tree is the authorization ceiling. Only user images actually present
// in this Native backend's unsummarized history are required on continuation.
func (c *Core) nativeImageHistory(w *workspace, choice rootChoice, authorized []providerapi.MediaRef) ([]providerapi.MediaRef, int, error) {
	reader, ok := w.engine.(interface {
		SessionRecords(context.Context, string) ([]session.Record, error)
	})
	if !ok {
		return nil, 0, errStorage
	}
	id := choice.spec.Selection.BackendRef
	root, err := w.engine.GetSession(c.life, id)
	if err != nil {
		return nil, 0, errStorage
	}
	records, err := reader.SessionRecords(c.life, id)
	if err != nil {
		return nil, 0, errStorage
	}
	allowed := make(map[providerapi.MediaRef]int, len(authorized))
	for _, ref := range authorized {
		allowed[ref]++
	}
	var replay []providerapi.MediaRef
	size := jsonTextBytes(root.Summary)
	if root.SummaryReplay != nil {
		size += len(root.SummaryReplay.Data)
	}
	for _, record := range records {
		if record.ID <= root.SummaryThrough {
			continue
		}
		msg := record.Message
		// Count escaped content and opaque replay plus per-message and tool
		// framing, including protocols that repeat the tool name on results.
		raw, err := json.Marshal(msg)
		if err != nil {
			return nil, 0, errStorage
		}
		size += len(raw) + 256
		for _, call := range msg.ToolCalls {
			size += 256 + jsonTextBytes(call.Name) + jsonTextBytes(call.ID)
		}
		if msg.Role == providerapi.RoleUser {
			for _, ref := range msg.MediaRefs() {
				if allowed[ref] == 0 {
					return nil, 0, errStorage
				}
				allowed[ref]--
				replay = append(replay, ref)
			}
		}
	}
	return replay, size, nil
}

func (c *Core) rootMediaOptions(call *scheduledCall, opts *driver.TurnOptions) {
	r := call.run
	opts.Attachments = slices.Clone(r.rootInputMedia)
	if len(opts.Attachments) == 1 {
		opts.Media = &opts.Attachments[0]
	}
	authorized := r.rootMedia
	if call.adapter.kind == officialDriver {
		// Official backends own their replay. Never grant a new invocation
		// access to all prior uploads on an official session.
		authorized = r.rootInputMedia
	}
	opts.ReadMedia = c.mediaReader(call, authorized...)
}

// Copy the complete authorization for one invocation. A driver cannot
// substitute another reference, even from the same tree or with the same ID.
func (c *Core) mediaReader(call *scheduledCall, refs ...providerapi.MediaRef) func(context.Context, providerapi.MediaRef) ([]byte, error) {
	if len(refs) == 0 {
		return nil
	}
	t, parent := call.run.tree, call.ref
	key := workspaceKey(call.run.workspaceID)
	t.mu.Lock()
	attempt := len(t.state.calls[parent.TaskID].rejectedTargets)
	t.mu.Unlock()
	allowed := make(map[providerapi.MediaRef]bool, len(refs))
	for _, ref := range refs {
		allowed[ref] = true
	}
	// A replaced candidate can retain its callback while the scheduled call
	// itself stays live. Check this exact attempt on both sides of file I/O.
	authorize := func(ctx context.Context, ref providerapi.MediaRef) error {
		if ref.WorkspaceKey != key || ref.TreeID != parent.TreeID || !allowed[ref] {
			return errMediaNotFound
		}
		if !t.mu.lockUntil(ctx) {
			return ctx.Err()
		}
		defer t.mu.Unlock()
		current := t.state.calls[parent.TaskID]
		if t.lease.Load() != call.run || t.problem != nil || t.state.instance != c.instance || t.state.active != parent.RunID ||
			current.seq != parent.Seq || current.state != running || len(current.rejectedTargets) != attempt || !c.canExecute(call) {
			return context.Canceled
		}
		if t.state.media[ref.MediaID] != ref {
			return errMediaNotFound
		}
		return ctx.Err()
	}
	return func(ctx context.Context, ref providerapi.MediaRef) ([]byte, error) {
		if err := authorize(ctx, ref); err != nil {
			return nil, err
		}
		data, err := c.media.Read(key, parent.TreeID, ref)
		if err != nil {
			return nil, mediaError(err)
		}
		if err := authorize(ctx, ref); err != nil {
			return nil, err
		}
		return data, nil
	}
}
