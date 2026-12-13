package coreclient

import (
	"bytes"
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// MediaUpload stages a single image and returns the client carrying the receipt.
func (c *Client) MediaUpload(ctx context.Context, p localipc.MediaUploadParams) (localipc.MediaUploadResult, *Client, error) {
	// Freeze the original bytes for recovery. The wire rejects oversized
	// inputs before marshaling, after checking the negotiated capability.
	if len(p.Data) <= providerapi.MaxImageBytes {
		p.Data = bytes.Clone(p.Data)
	}
	v, next, err := write[localipc.MediaUploadResult](ctx, c, localipc.MediaUpload, p)
	return v, next, profileUseError(err)
}

// MediaUploadBegin reserves space for one video in the current Core.
func (c *Client) MediaUploadBegin(ctx context.Context, p localipc.MediaUploadBeginParams) (localipc.MediaUploadBeginResult, *Client, error) {
	v, next, err := write[localipc.MediaUploadBeginResult](ctx, c, localipc.MediaUploadBegin, p)
	return v, next, profileUseError(err)
}

// MediaUploadChunk freezes the bytes for a same-instance receipt retry.
func (c *Client) MediaUploadChunk(ctx context.Context, p localipc.MediaUploadChunkParams) (localipc.MediaUploadChunkResult, *Client, error) {
	if len(p.Data) <= localipc.MaxMediaUploadChunkBytes {
		p.Data = bytes.Clone(p.Data)
	}
	v, next, err := write[localipc.MediaUploadChunkResult](ctx, c, localipc.MediaUploadChunk, p)
	return v, next, profileUseError(err)
}

// MediaUploadCommit returns metadata for the verified, staged copy.
func (c *Client) MediaUploadCommit(ctx context.Context, p localipc.MediaUploadCommitParams) (localipc.MediaUploadCommitResult, *Client, error) {
	v, next, err := write[localipc.MediaUploadCommitResult](ctx, c, localipc.MediaUploadCommit, p)
	return v, next, profileUseError(err)
}

// MediaStat reads metadata on this connection only. It never retries.
func (c *Client) MediaStat(ctx context.Context, p localipc.MediaStatParams) (localipc.MediaStatResult, error) {
	v, _, err := query[localipc.MediaStatResult](ctx, c, localipc.MediaStat, p)
	return v, profileUseError(err)
}

// MediaRead fetches a single verified byte range without redialing.
func (c *Client) MediaRead(ctx context.Context, p localipc.MediaReadParams) (localipc.MediaReadResult, error) {
	v, _, err := query[localipc.MediaReadResult](ctx, c, localipc.MediaRead, p)
	return v, profileUseError(err)
}

// MediaExport returns the receipt and the connection that delivered it.
func (c *Client) MediaExport(ctx context.Context, p localipc.MediaExportParams) (localipc.MediaExportResult, *Client, error) {
	v, next, err := write[localipc.MediaExportResult](ctx, c, localipc.MediaExport, p)
	return v, next, profileUseError(err)
}
