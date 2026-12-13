package core

import (
	"bytes"
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (c *Core) MediaRead(ctx context.Context, p localipc.MediaReadParams) (localipc.MediaReadResult, error) {
	var result localipc.MediaReadResult
	err := c.withMediaScope(ctx, p.Workspace, p.TreeID, func(key string, s *treeState) error {
		// Bind after cold replay, while deletion is still excluded by the tree lock.
		if s == nil || !c.server.BindHistoryTree(ctx, p.TreeID) {
			return errMediaNotFound
		}
		ref, ok := s.media[p.MediaID]
		if !ok {
			return errMediaNotFound
		}
		if !p.VideoInput && ref.IsVideo() {
			return errVideoNotNegotiated
		}
		if p.Offset < 0 || p.Offset > ref.Bytes || p.Length < 1 || p.Length > localipc.MaxMediaReadBytes {
			return localipc.CommandError("invalid_offset")
		}
		data, err := c.media.Read(key, p.TreeID, ref)
		if err != nil {
			return mediaError(err)
		}
		// Keep only the requested bytes in a queued reply, including a non-nil empty EOF.
		end := min(p.Offset+p.Length, ref.Bytes)
		result = localipc.MediaReadResult{
			MediaID: ref.MediaID, MIME: ref.MIME, Bytes: ref.Bytes, SHA256: ref.SHA256,
			Offset: p.Offset, NextOffset: end, EOF: end == ref.Bytes, Data: bytes.Clone(data[p.Offset:end]),
		}
		return nil
	})
	return result, err
}
