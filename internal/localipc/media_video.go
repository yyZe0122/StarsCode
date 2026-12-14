package localipc

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	MediaVideoInput   = "media_video_input"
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

type MediaUploadChunkParams struct {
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
	Workspace string `json:"workspace"`
	TreeID    string `json:"tree_id,omitempty"`
	UploadID  string `json:"upload_id"`
}

type MediaUploadCommitResult struct {
	MediaID    string `json:"media_id"`
	MIME       string `json:"mime"`
	Bytes      int    `json:"bytes"`
	SHA256     string `json:"sha256"`
	DurationMS int64  `json:"duration_ms"`
}

// SupportsVideoInput requires both media capabilities on the same connection.
func (h HelloAck) SupportsVideoInput() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, MediaVideoInput) && slices.Contains(h.Capabilities, MediaAttachments)
}

// MayUseVideo includes text follow-ups that replay a session's media.
// A handoff replays only its confirmed text.
func (p StartTurnParams) MayUseVideo() bool {
	return p.Attachments != nil || p.SessionID != nil && p.Handoff == nil
}

// NeedsMediaPrivacy applies the same redaction on both sides of the wire.
func (p StartTurnParams) NeedsMediaPrivacy(videoInput, mediaOutput bool) bool {
	return mediaOutput || p.Attachments != nil || videoInput && p.MayUseVideo()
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

func decodeVideoUploadParams(method, workspace, treeID string, o object) (any, error) {
	if method == MediaUploadBegin {
		p := MediaUploadBeginParams{Workspace: workspace, TreeID: treeID}
		if o.decode(map[string]any{"mime": &p.MIME, "bytes": &p.Bytes, "sha256": &p.SHA256}, nil) != nil ||
			!videoMIME(p.MIME) || p.Bytes < 1 || p.Bytes > providerapi.MaxVideoBytes || !driver.ValidProfileRevision(p.SHA256) {
			return nil, errMediaParams
		}
		return p, nil
	}
	var id string
	if o.take("upload_id", &id) != nil || !hexIDPattern.MatchString(id) {
		return nil, errMediaParams
	}
	if method == MediaUploadCommit {
		if len(o) != 0 {
			return nil, errMediaParams
		}
		return MediaUploadCommitParams{Workspace: workspace, TreeID: treeID, UploadID: id}, nil
	}
	p := MediaUploadChunkParams{Workspace: workspace, TreeID: treeID, UploadID: id}
	if len(o) != 2 || o.take("offset", &p.Offset) != nil ||
		p.Offset < 0 || p.Offset >= providerapi.MaxVideoBytes {
		return nil, errMediaParams
	}
	// Only the host knows the declared size and next expected offset.
	data, err := decodeMediaData(o["data_b64"], min(MaxMediaUploadChunkBytes, providerapi.MaxVideoBytes-p.Offset))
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
	if o.decode(map[string]any{"next_offset": &v.NextOffset}, nil) != nil || v.NextOffset < 1 || v.NextOffset > providerapi.MaxVideoBytes {
		return nil, errMediaResult
	}
	return v, nil
}

func (MediaUploadBeginParams) mediaReply() mediaReply {
	return mediaReply{method: MediaUploadBegin}
}

func (p MediaUploadChunkParams) mediaReply() mediaReply {
	return mediaReply{method: MediaUploadChunk, offset: p.Offset, length: len(p.Data)}
}

func (p MediaUploadCommitParams) mediaReply() mediaReply {
	return mediaReply{method: MediaUploadCommit, mediaID: p.UploadID}
}
