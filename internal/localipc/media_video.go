package localipc

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	MediaVideoInput   = "media_video_input"
	MediaImageChunked = "media_image_chunked"
	MediaUploadBegin  = "media_upload_begin"
	MediaUploadChunk  = "media_upload_chunk"
	MediaUploadCommit = "media_upload_commit"

	MaxMediaUploadChunkBytes = 256 << 10
)

type mediaVideoHost interface {
	MediaUploadBegin(MediaUploadBeginParams) (MediaUploadBeginResult, error)
	MediaUploadChunk(MediaUploadChunkParams) (MediaUploadChunkResult, error)
	MediaUploadCommit(MediaUploadCommitParams) (MediaUploadCommitResult, error)
}

type MediaUploadBeginParams struct {
	Workspace string `json:"workspace"`
	TreeID    string `json:"tree_id,omitempty"`
	MIME      string `json:"mime"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
}

type MediaUploadBeginResult struct {
	UploadID   string `json:"upload_id"`
	NextOffset int    `json:"next_offset"`
}

// Image chunks and commits repeat the exact MIME from begin. Video
// continuations omit MIME. The store checks it against the reserved slot.
type MediaUploadChunkParams struct {
	MIME      string `json:"mime,omitempty"`
	Workspace string `json:"workspace"`
	TreeID    string `json:"tree_id,omitempty"`
	UploadID  string `json:"upload_id"`
	Offset    int    `json:"offset"`
	Data      []byte `json:"data_b64"`
}

type MediaUploadChunkResult struct {
	NextOffset int `json:"next_offset"`
}

type MediaUploadCommitParams struct {
	MIME      string `json:"mime,omitempty"`
	Workspace string `json:"workspace"`
	TreeID    string `json:"tree_id,omitempty"`
	UploadID  string `json:"upload_id"`
}

type MediaUploadCommitResult struct {
	UploadID   string `json:"upload_id,omitempty"` // Image only, distinguishes the inline receipt.
	MediaID    string `json:"media_id"`
	MIME       string `json:"mime"`
	Bytes      int    `json:"bytes"`
	SHA256     string `json:"sha256"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

func chunkedUpload(method string) bool {
	return method == MediaUploadBegin || method == MediaUploadChunk || method == MediaUploadCommit
}

func (h HelloAck) SupportsImageChunked() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, MediaImageChunked) && slices.Contains(h.Capabilities, MediaAttachments)
}

func (r mediaReply) uploadAllowed(images, videos bool) bool {
	if providerapi.IsImageMIME(r.mime) {
		return images
	}
	return videos && (r.mime == "" || videoMIME(r.mime))
}

// SupportsVideoInput requires both media capabilities on the same connection.
func (h HelloAck) SupportsVideoInput() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, MediaVideoInput) && slices.Contains(h.Capabilities, MediaAttachments)
}

// MayUseVideo includes text follow-ups that replay a session's media.
// A handoff replays only its confirmed text.
func (p StartTurnParams) MayUseVideo() bool {
	return p.HasAttachments() || p.SessionID != nil && p.Handoff == nil
}

// NeedsMediaPrivacy applies the same redaction on both sides of the wire.
func (p StartTurnParams) NeedsMediaPrivacy(videoInput, mediaOutput bool) bool {
	return mediaOutput || p.HasAttachments() || videoInput && p.MayUseVideo()
}

func videoMIME(mime string) bool {
	return (providerapi.MediaRef{MIME: mime}).IsVideo()
}

func containsVideo(value any) bool {
	switch v := value.(type) {
	case MediaReadResult:
		return videoMIME(v.MIME)
	case MediaStatResult:
		return videoMIME(v.MIME)
	case InteractionResult:
		return slices.ContainsFunc(v.Interaction.Media, providerapi.MediaRef.IsVideo)
	}
	return false
}

func withoutVideos(refs []providerapi.MediaRef) []providerapi.MediaRef {
	// Filtering an approval must not mutate the host's frozen references.
	return slices.DeleteFunc(slices.Clone(refs), providerapi.MediaRef.IsVideo)
}

func decodeChunkedUploadParams(method, workspace, treeID string, o object) (any, error) {
	if method == MediaUploadBegin {
		p := MediaUploadBeginParams{Workspace: workspace, TreeID: treeID}
		if o.decode(map[string]any{"mime": &p.MIME, "bytes": &p.Bytes, "sha256": &p.SHA256}, nil) != nil ||
			p.Bytes < 1 || !driver.ValidProfileRevision(p.SHA256) ||
			!(videoMIME(p.MIME) && p.Bytes <= providerapi.MaxVideoBytes ||
				providerapi.IsImageMIME(p.MIME) && p.Bytes <= providerapi.MaxInputImageBytes) {
			return nil, errMediaParams
		}
		return p, nil
	}
	var id string
	if o.take("upload_id", &id) != nil || !hexIDPattern.MatchString(id) {
		return nil, errMediaParams
	}
	var mime string
	limit := providerapi.MaxVideoBytes
	if o["mime"] != nil {
		if o.take("mime", &mime) != nil || !providerapi.IsImageMIME(mime) {
			return nil, errMediaParams
		}
		limit = providerapi.MaxInputImageBytes
	}
	if method == MediaUploadCommit {
		if len(o) != 0 {
			return nil, errMediaParams
		}
		return MediaUploadCommitParams{Workspace: workspace, TreeID: treeID, UploadID: id, MIME: mime}, nil
	}
	p := MediaUploadChunkParams{Workspace: workspace, TreeID: treeID, UploadID: id, MIME: mime}
	if len(o) != 2 || o.take("offset", &p.Offset) != nil ||
		p.Offset < 0 || p.Offset >= limit {
		return nil, errMediaParams
	}
	// Only the host knows the declared size and next expected offset.
	data, err := decodeMediaData(o["data_b64"], min(MaxMediaUploadChunkBytes, limit-p.Offset))
	if err != nil {
		return nil, err
	}
	p.Data = data
	return p, nil
}

func decodeUploadProgress(o object, frameBytes int) (any, error) {
	if frameBytes > maxReceiptBytes {
		return nil, ErrFrameSize
	}
	if o["upload_id"] != nil {
		var v MediaUploadBeginResult
		if o.decode(map[string]any{"upload_id": &v.UploadID, "next_offset": &v.NextOffset}, nil) != nil ||
			!hexIDPattern.MatchString(v.UploadID) || v.NextOffset != 0 {
			return nil, errMediaResult
		}
		return v, nil
	}
	var v MediaUploadChunkResult
	if o.decode(map[string]any{"next_offset": &v.NextOffset}, nil) != nil || v.NextOffset < 1 || v.NextOffset > max(providerapi.MaxVideoBytes, providerapi.MaxInputImageBytes) {
		return nil, errMediaResult
	}
	return v, nil
}

func (p MediaUploadBeginParams) mediaReply() mediaReply {
	return mediaReply{method: MediaUploadBegin, mime: p.MIME}
}

func (p MediaUploadChunkParams) mediaReply() mediaReply {
	return mediaReply{method: MediaUploadChunk, mime: p.MIME, offset: p.Offset, length: len(p.Data)}
}

func (p MediaUploadCommitParams) mediaReply() mediaReply {
	return mediaReply{method: MediaUploadCommit, mime: p.MIME, mediaID: p.UploadID}
}
