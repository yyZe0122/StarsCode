package core

import "github.com/yyZe0122/starscode/v2/internal/localipc"

const errVideoNotNegotiated = localipc.CommandError("unsupported_command")

func (c *Core) MediaUploadBegin(p localipc.MediaUploadBeginParams) (localipc.MediaUploadBeginResult, error) {
	var result localipc.MediaUploadBeginResult
	err := c.withMediaScope(c.life, p.Workspace, p.TreeID, func(key string, _ *treeState) error {
		id, err := c.stagingMedia().BeginUpload(key, p.TreeID, p.MIME, p.Bytes, p.SHA256)
		result.UploadID = id
		return mediaError(err)
	})
	return result, err
}

func (c *Core) MediaUploadChunk(p localipc.MediaUploadChunkParams) (localipc.MediaUploadChunkResult, error) {
	var result localipc.MediaUploadChunkResult
	err := c.withMediaScope(c.life, p.Workspace, p.TreeID, func(key string, _ *treeState) error {
		next, err := c.media.ChunkUpload(key, p.TreeID, p.UploadID, p.MIME, p.Offset, p.Data)
		result.NextOffset = next
		return mediaError(err)
	})
	return result, err
}

func (c *Core) MediaUploadCommit(p localipc.MediaUploadCommitParams) (localipc.MediaUploadCommitResult, error) {
	var result localipc.MediaUploadCommitResult
	err := c.withMediaScope(c.life, p.Workspace, p.TreeID, func(key string, _ *treeState) error {
		ref, err := c.media.CommitUpload(key, p.TreeID, p.UploadID, p.MIME)
		if err != nil {
			return mediaError(err)
		}
		result = localipc.MediaUploadCommitResult{
			MediaID: ref.MediaID, MIME: ref.MIME, Bytes: ref.Bytes, SHA256: ref.SHA256, DurationMS: ref.DurationMS,
		}
		if !ref.IsVideo() {
			result.UploadID = p.UploadID
		}
		return nil
	})
	return result, err
}
