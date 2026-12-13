package core

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const errMediaNotFound = localipc.CommandError("media_not_found")

func mediaError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, session.ErrMediaNotFound):
		return errMediaNotFound
	case errors.Is(err, session.ErrInvalidMedia):
		return localipc.CommandError("invalid_media")
	case errors.Is(err, session.ErrMediaQuota):
		return localipc.CommandError("media_quota_exceeded")
	default:
		return errStorage
	}
}

// Keep the tree pinned through staging or lookup so deletion cannot leave a
// new upload restricted to a tree that has already been removed.
func (c *Core) withMediaScope(ctx context.Context, workspace, treeID string, use func(string, *treeState) error) error {
	if !c.beginActivity() {
		return errClosing
	}
	defer c.endActivity()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	_, info, id, err := resolveWorkspace(workspace)
	if err != nil {
		return errInvalidWorkspace
	}
	key := workspaceKey(id)
	if treeID == "" {
		return use(key, nil)
	}
	if !idPattern.MatchString(treeID) {
		return errMediaNotFound
	}
	w := sessionWorkspace{info, id}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()
	t := c.tree(treeID)
	defer c.releaseTree(t)
	if !t.mu.lockUntil(ctx) {
		return context.Cause(ctx)
	}
	defer t.mu.Unlock()
	s := t.state
	if s != nil && (s.view.Seq == 0 || !w.matches(s.workspace, s.workspaceID)) {
		return errMediaNotFound
	}
	if t.problem != nil {
		return errStorage
	}
	if t.lease.Load() == nil {
		s, err = c.syncTree(ctx, t, w.matches)
	}
	if c.life.Err() != nil {
		return errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if errors.Is(err, errNotFound) || errors.Is(err, errUnsupportedTree) {
		return errMediaNotFound
	}
	if err != nil {
		return errStorage
	}
	if s == nil || s.view.Seq == 0 {
		return errMediaNotFound
	}
	return use(key, s)
}

func (c *Core) MediaUpload(p localipc.MediaUploadParams) (localipc.MediaUploadResult, error) {
	var result localipc.MediaUploadResult
	err := c.withMediaScope(c.life, p.Workspace, p.TreeID, func(key string, _ *treeState) error {
		ref, err := c.media.StageImage(key, p.TreeID, p.MIME, p.Data)
		if err != nil {
			return mediaError(err)
		}
		result = localipc.MediaUploadResult{MediaID: ref.MediaID, MIME: ref.MIME, Bytes: ref.Bytes, SHA256: ref.SHA256}
		return nil
	})
	return result, err
}

func (c *Core) MediaStat(ctx context.Context, p localipc.MediaStatParams) (localipc.MediaStatResult, error) {
	var result localipc.MediaStatResult
	err := c.withMediaScope(ctx, p.Workspace, p.TreeID, func(key string, s *treeState) error {
		// A file alone is never evidence of a committed binding. A missing
		// file likewise cannot retract a confirmed historical reference.
		var ref providerapi.MediaRef
		var bound bool
		if s != nil {
			ref, bound = s.media[p.MediaID]
		}
		state := "bound"
		if !bound {
			state = "staged"
			var err error
			ref, err = c.media.Staged(key, p.TreeID, p.MediaID)
			if err != nil {
				return mediaError(err)
			}
		}
		if !p.VideoInput && ref.IsVideo() {
			return errVideoNotNegotiated
		}
		result = localipc.MediaStatResult{WorkspaceKey: key, TreeID: ref.TreeID, State: state,
			MediaID: ref.MediaID, MIME: ref.MIME, Bytes: ref.Bytes, SHA256: ref.SHA256, DurationMS: ref.DurationMS}
		return nil
	})
	return result, err
}
