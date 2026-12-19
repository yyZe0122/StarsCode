package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func (c *Core) readMediaRange(key, treeID string, ref providerapi.MediaRef, offset, length int) ([]byte, error) {
	store, ok := c.media.(*session.MediaStore)
	if !ok {
		return nil, errStorage
	}
	data, err := store.ReadRange(key, treeID, ref, offset, length)
	return data, mediaError(err)
}

func (c *Core) MediaRead(ctx context.Context, p localipc.MediaReadParams) (localipc.MediaReadResult, error) {
	var result localipc.MediaReadResult
	err := c.mediaScope(ctx, p.Workspace, p.TreeID, true, func(key string, s *treeState) error {
		// Bind after cold replay, while deletion is still excluded by the tree lock.
		if s == nil || !c.server.BindHistoryTree(ctx, p.TreeID) {
			return errMediaNotFound
		}
		ref, ok := s.media[p.MediaID]
		if !ok || ref.MediaID != p.MediaID || ref.WorkspaceKey != key || ref.TreeID != p.TreeID {
			return errMediaNotFound
		}
		if !p.VideoInput && ref.IsVideo() {
			return errVideoNotNegotiated
		}
		if p.Offset < 0 || p.Offset > ref.Bytes || p.Length < 1 || p.Length > localipc.MaxMediaReadBytes {
			return localipc.CommandError("invalid_offset")
		}
		end := min(p.Offset+p.Length, ref.Bytes)
		data, err := c.readMediaRange(key, p.TreeID, ref, p.Offset, end-p.Offset)
		if err != nil {
			return err
		}
		if err := context.Cause(ctx); err != nil {
			return err
		}
		// Keep only the requested bytes in a queued reply, including a non-nil empty EOF.
		result = localipc.MediaReadResult{
			MediaID: ref.MediaID, MIME: ref.MIME, Bytes: ref.Bytes, SHA256: ref.SHA256,
			Offset: p.Offset, NextOffset: end, EOF: end == ref.Bytes, Data: data,
		}
		return nil
	})
	return result, err
}
