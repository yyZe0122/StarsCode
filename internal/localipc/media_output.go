package localipc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	MediaOutput = "media_output"
	MediaRead   = "media_read"
	MediaExport = "media_export"

	MaxMediaReadBytes = 64 << 10
)

type mediaReadHost interface {
	MediaRead(context.Context, MediaReadParams) (MediaReadResult, error)
}

type mediaExportHost interface {
	MediaExport(MediaExportParams) (MediaExportResult, error)
}

type MediaReadParams struct {
	Workspace  string `json:"workspace"`
	TreeID     string `json:"tree_id"`
	MediaID    string `json:"media_id"`
	Offset     int    `json:"offset"`
	Length     int    `json:"length"`
	VideoInput bool   `json:"-"`
}

type MediaReadResult struct {
	MediaID    string `json:"media_id"`
	MIME       string `json:"mime"`
	Bytes      int    `json:"bytes"`
	SHA256     string `json:"sha256"`
	Offset     int    `json:"offset"`
	NextOffset int    `json:"next_offset"`
	EOF        bool   `json:"eof"`
	Data       []byte `json:"data_b64"`
}

type MediaExportParams struct {
	Workspace    string `json:"workspace"`
	TreeID       string `json:"tree_id"`
	MediaID      string `json:"media_id"`
	RelativePath string `json:"relative_path"`
}

type MediaExportResult struct {
	MediaID string `json:"media_id"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
}

func decodeBoundMediaParams(method, workspace, treeID string, o object) (any, error) {
	var mediaID string
	if treeID == "" || o.take("media_id", &mediaID) != nil || !hexIDPattern.MatchString(mediaID) {
		return nil, errMediaParams
	}
	if method == MediaRead {
		p := MediaReadParams{Workspace: workspace, TreeID: treeID, MediaID: mediaID}
		if o.decode(map[string]any{"offset": &p.Offset, "length": &p.Length}, nil) != nil ||
			p.Offset < 0 || p.Offset > max(providerapi.MaxVideoBytes, providerapi.MaxInputImageBytes) || p.Length < 1 || p.Length > MaxMediaReadBytes {
			return nil, errMediaParams
		}
		return p, nil
	}
	p := MediaExportParams{Workspace: workspace, TreeID: treeID, MediaID: mediaID}
	if o.decode(map[string]any{"relative_path": (*unicodeText)(&p.RelativePath)}, nil) != nil ||
		strings.TrimSpace(p.RelativePath) == "" || strings.ContainsRune(p.RelativePath, 0) {
		return nil, errMediaParams
	}
	return p, nil
}

func decodeMediaReadResult(o object, frameBytes int) (MediaReadResult, error) {
	var v MediaReadResult
	if frameBytes > MaxPayloadBytes {
		return v, ErrFrameSize
	}
	var raw json.RawMessage
	if o.decode(map[string]any{
		"media_id": &v.MediaID, "mime": &v.MIME, "bytes": &v.Bytes, "sha256": &v.SHA256,
		"offset": &v.Offset, "next_offset": &v.NextOffset, "eof": &v.EOF, "data_b64": &raw,
	}, nil) != nil || !hexIDPattern.MatchString(v.MediaID) || !driver.ValidProfileRevision(v.SHA256) {
		return MediaReadResult{}, errMediaResult
	}
	limit := providerapi.MaxInputImageBytes
	switch v.MIME {
	case "image/png", "image/jpeg", "image/webp":
	case "video/mp4", "video/webm":
		limit = providerapi.MaxVideoBytes
	default:
		return MediaReadResult{}, errMediaResult
	}
	if v.Bytes < 1 || v.Bytes > limit || v.Offset < 0 || v.Offset > v.Bytes ||
		v.NextOffset < v.Offset || v.NextOffset > v.Bytes || v.EOF != (v.NextOffset == v.Bytes) {
		return MediaReadResult{}, errMediaResult
	}
	n := v.NextOffset - v.Offset
	if n > MaxMediaReadBytes || n == 0 && !v.EOF || len(raw) != 2+base64.StdEncoding.EncodedLen(n) || raw[0] != '"' {
		return MediaReadResult{}, errMediaResult
	}
	// Decode the original string to exclude JSON escapes and nonzero padding bits.
	data, err := base64.StdEncoding.Strict().DecodeString(string(raw[1 : len(raw)-1]))
	if err != nil || len(data) != n {
		return MediaReadResult{}, errMediaResult
	}
	v.Data = data
	return v, nil
}

func decodeMediaExportResult(o object, frameBytes int) (MediaExportResult, error) {
	var v MediaExportResult
	if frameBytes > maxReceiptBytes {
		return v, ErrFrameSize
	}
	if o.decode(map[string]any{"media_id": &v.MediaID, "bytes": &v.Bytes, "sha256": &v.SHA256}, nil) != nil ||
		!hexIDPattern.MatchString(v.MediaID) || v.Bytes < 1 || v.Bytes > providerapi.MaxImageBytes || !driver.ValidProfileRevision(v.SHA256) {
		return MediaExportResult{}, errMediaResult
	}
	return v, nil
}

// Decode the exact reference schema for both completed turns and approvals.
// Only generated images and workflow gate media appear in history and
// approvals. Larger ordinary inputs use stat and bounded read replies.
func decodeMediaRef(raw json.RawMessage) (providerapi.MediaRef, error) {
	var r providerapi.MediaRef
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"workspace_key": &r.WorkspaceKey, "tree_id": &r.TreeID, "media_id": &r.MediaID,
		"mime": &r.MIME, "bytes": &r.Bytes, "sha256": &r.SHA256,
	}, map[string]any{"duration_ms": &r.DurationMS}) != nil || (o["duration_ms"] != nil) != r.IsVideo() || r.Validate() != nil ||
		!r.IsVideo() && r.Bytes > providerapi.MaxImageBytes {
		return providerapi.MediaRef{}, errMediaResult
	}
	return r, nil
}

func (p MediaReadParams) mediaReply() mediaReply {
	return mediaReply{method: MediaRead, mediaID: p.MediaID, offset: p.Offset, length: p.Length}
}

func (p MediaExportParams) mediaReply() mediaReply {
	return mediaReply{method: MediaExport, mediaID: p.MediaID}
}
