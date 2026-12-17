package localipc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	MediaAttachments = "media_attachments"
	MediaUpload      = "media_upload"
	MediaStat        = "media_stat"
)

type mediaHost interface {
	MediaUpload(MediaUploadParams) (MediaUploadResult, error)
	MediaStat(context.Context, MediaStatParams) (MediaStatResult, error)
}

func mediaCapability(method string) string {
	switch method {
	case MediaRead, MediaExport:
		return method
	case MediaUpload, MediaStat, MediaUploadBegin, MediaUploadChunk, MediaUploadCommit:
		return MediaAttachments
	}
	return ""
}

func mediaCapabilityName(name string) bool {
	return name == MediaAttachments || name == MediaImageChunked || name == MediaVideoInput || name == MediaOutput || name == MediaRead || name == MediaExport
}

func hasAttachments(fields object) bool {
	return fields["attachments"] != nil || fields["seed_attachment"] != nil
}

type MediaAttachment struct {
	MediaID string `json:"media_id"`
}

type SeedAttachment struct {
	PortID  string `json:"port_id"`
	MediaID string `json:"media_id"`
}

type MediaUploadParams struct {
	Workspace string `json:"workspace"`
	TreeID    string `json:"tree_id,omitempty"`
	MIME      string `json:"mime"`
	Data      []byte `json:"data_b64"`
}

type MediaUploadResult struct {
	MediaID string `json:"media_id"`
	MIME    string `json:"mime"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
}

type MediaStatParams struct {
	Workspace  string `json:"workspace"`
	TreeID     string `json:"tree_id,omitempty"`
	MediaID    string `json:"media_id"`
	VideoInput bool   `json:"-"`
}

type MediaStatResult struct {
	WorkspaceKey string `json:"workspace_key"`
	TreeID       string `json:"tree_id,omitempty"`
	State        string `json:"state"`
	MediaID      string `json:"media_id"`
	MIME         string `json:"mime"`
	Bytes        int    `json:"bytes"`
	SHA256       string `json:"sha256"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
}

var (
	errMediaParams = errors.New("localipc: invalid media parameters")
	errMediaResult = errors.New("localipc: invalid media metadata")
)

func checkMediaUpload(p MediaUploadParams) error {
	if len(p.Data) > providerapi.MaxImageBytes {
		return errMediaParams
	}
	return checkFrameStrings(p.Workspace, p.TreeID, p.MIME)
}

func decodeMediaParams(method string, raw json.RawMessage) (any, error) {
	o, err := parseObject(raw)
	var workspace, treeID string
	if err != nil || o.take("workspace", (*unicodeText)(&workspace)) != nil ||
		strings.TrimSpace(workspace) == "" || strings.ContainsRune(workspace, 0) {
		return nil, errMediaParams
	}
	if o["tree_id"] != nil && (o.take("tree_id", &treeID) != nil || !hexIDPattern.MatchString(treeID)) {
		return nil, errMediaParams
	}
	if method == MediaRead || method == MediaExport {
		return decodeBoundMediaParams(method, workspace, treeID, o)
	}
	if chunkedUpload(method) {
		return decodeChunkedUploadParams(method, workspace, treeID, o)
	}
	if method == MediaStat {
		p := MediaStatParams{Workspace: workspace, TreeID: treeID}
		if o.decode(map[string]any{"media_id": &p.MediaID}, nil) != nil || !hexIDPattern.MatchString(p.MediaID) {
			return nil, errMediaParams
		}
		return p, nil
	}
	p := MediaUploadParams{Workspace: workspace, TreeID: treeID}
	if len(o) != 2 || o.take("mime", &p.MIME) != nil {
		return nil, errMediaParams
	}
	p.Data, err = decodeMediaData(o["data_b64"], providerapi.MaxImageBytes)
	if err != nil || providerapi.ValidateImage(p.MIME, p.Data) != nil {
		return nil, errMediaParams
	}
	return p, nil
}

func decodeMediaData(data json.RawMessage, limit int) ([]byte, error) {
	// Bound the original JSON string before decoding. Reading the bytes between
	// the quotes also excludes JSON escapes, including escaped CR and LF.
	if len(data) <= 2 || data[0] != '"' || len(data)-2 > base64.StdEncoding.EncodedLen(limit) {
		return nil, errMediaParams
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(string(data[1 : len(data)-1]))
	if err != nil || len(decoded) > limit {
		return nil, errMediaParams
	}
	return decoded, nil
}

// Freeze the whole ordered list for retries. Nil clears it, an explicit
// empty list is invalid. A caller must not supply both representations.
func (p *StartTurnParams) SetAttachments(items []MediaAttachment) error {
	if items != nil && (len(items) == 0 || len(items) > providerapi.MaxImagesPerTurn) {
		return errMediaParams
	}
	seen := make(map[string]bool, len(items))
	for _, a := range items {
		if !hexIDPattern.MatchString(a.MediaID) || seen[a.MediaID] {
			return errMediaParams
		}
		seen[a.MediaID] = true
	}
	p.Attachments, p.attachments = nil, nil
	switch len(items) {
	case 0:
	case 1:
		p.Attachments = &[1]MediaAttachment{items[0]}
	default:
		p.attachments = new(slices.Clone(items))
	}
	return nil
}

func (p StartTurnParams) ValidateAttachments() error {
	if p.Attachments != nil && (p.attachments != nil || !hexIDPattern.MatchString(p.Attachments[0].MediaID)) {
		return errMediaParams
	}
	return nil
}

func (p StartTurnParams) HasAttachments() bool {
	return p.Attachments != nil || p.attachments != nil
}

func (p StartTurnParams) AttachmentList() []MediaAttachment {
	if p.attachments != nil {
		return slices.Clone(*p.attachments)
	}
	if p.Attachments != nil {
		return []MediaAttachment{p.Attachments[0]}
	}
	return nil
}

func (p StartTurnParams) MarshalJSON() ([]byte, error) {
	if p.ValidateAttachments() != nil {
		return nil, errMediaParams
	}
	type fields StartTurnParams
	return json.Marshal(struct {
		fields
		Attachments []MediaAttachment `json:"attachments,omitempty"`
	}{fields(p), p.AttachmentList()})
}

// Stop at the first extra element. Each object has exactly one opaque ID.
func decodeAttachments(raw json.RawMessage) ([]MediaAttachment, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('[') {
		return nil, errMediaParams
	}
	items := []MediaAttachment{}
	for d.More() {
		var item json.RawMessage
		if len(items) == providerapi.MaxImagesPerTurn || d.Decode(&item) != nil {
			return nil, errMediaParams
		}
		var a MediaAttachment
		o, err := parseObject(item)
		if err != nil || o.decode(map[string]any{"media_id": &a.MediaID}, nil) != nil {
			return nil, errMediaParams
		}
		items = append(items, a)
	}
	return items, nil
}

func decodeMediaResult(o object, frameBytes int) (any, error) {
	if o["data_b64"] != nil {
		return decodeMediaReadResult(o, frameBytes)
	}
	if o["mime"] == nil {
		return decodeMediaExportResult(o, frameBytes)
	}
	var v MediaUploadCommitResult
	if o.take("media_id", &v.MediaID) != nil || !hexIDPattern.MatchString(v.MediaID) ||
		o.take("mime", &v.MIME) != nil || o.take("bytes", &v.Bytes) != nil || v.Bytes <= 0 ||
		o.take("sha256", &v.SHA256) != nil || !driver.ValidProfileRevision(v.SHA256) {
		return nil, errMediaResult
	}
	if videoMIME(v.MIME) {
		if v.Bytes > providerapi.MaxVideoBytes || o.take("duration_ms", &v.DurationMS) != nil ||
			v.DurationMS <= 0 || v.DurationMS > providerapi.MaxVideoDurationMS {
			return nil, errMediaResult
		}
	} else if v.Bytes > providerapi.MaxInputImageBytes || !providerapi.IsImageMIME(v.MIME) {
		return nil, errMediaResult
	}
	if o["upload_id"] != nil {
		if videoMIME(v.MIME) || o.take("upload_id", &v.UploadID) != nil || len(o) != 0 ||
			!hexIDPattern.MatchString(v.UploadID) || v.UploadID == v.MediaID {
			return nil, errMediaResult
		}
	}
	if len(o) == 0 {
		if frameBytes > maxReceiptBytes {
			return nil, ErrFrameSize
		}
		if v.DurationMS != 0 || v.UploadID != "" {
			return v, nil
		}
		if v.Bytes > providerapi.MaxImageBytes {
			return nil, errMediaResult
		}
		return MediaUploadResult{MediaID: v.MediaID, MIME: v.MIME, Bytes: v.Bytes, SHA256: v.SHA256}, nil
	}
	s := MediaStatResult{MediaID: v.MediaID, MIME: v.MIME, Bytes: v.Bytes, SHA256: v.SHA256, DurationMS: v.DurationMS}
	if o.decode(map[string]any{"workspace_key": &s.WorkspaceKey, "state": &s.State}, map[string]any{"tree_id": &s.TreeID}) != nil ||
		!driver.ValidProfileRevision(s.WorkspaceKey) || o["tree_id"] != nil && !hexIDPattern.MatchString(s.TreeID) ||
		s.State != "staged" && (s.State != "bound" || s.TreeID == "") {
		return nil, errMediaResult
	}
	return s, nil
}

// Keep only the expected metadata while awaiting a reply, never the path or data.
type mediaReply struct {
	method, treeID, mediaID, mime, digest string
	size, offset, length                  int
}

func (p MediaUploadParams) mediaReply() mediaReply {
	sum := sha256.Sum256(p.Data)
	return mediaReply{method: MediaUpload, mime: p.MIME, size: len(p.Data), digest: hex.EncodeToString(sum[:])}
}

func (p MediaStatParams) mediaReply() mediaReply {
	return mediaReply{method: MediaStat, treeID: p.TreeID, mediaID: p.MediaID}
}

func (want mediaReply) checked(value any, err error) (any, error) {
	if err == nil && !want.matches(value) {
		return nil, CommandError("invalid_result")
	}
	return value, profileUseError(err)
}

func (want mediaReply) matches(value any) bool {
	switch v := value.(type) {
	case MediaUploadBeginResult:
		return want.method == MediaUploadBegin
	case MediaUploadChunkResult:
		return want.method == MediaUploadChunk && v.NextOffset == want.offset+want.length
	case MediaUploadCommitResult:
		return want.method == MediaUploadCommit && v.MediaID != want.mediaID &&
			(want.mime == "" && videoMIME(v.MIME) && v.UploadID == "" ||
				want.mime != "" && v.MIME == want.mime && v.UploadID == want.mediaID)
	case MediaUploadResult:
		return want.method == MediaUpload && v.Bytes == want.size && v.MIME == want.mime && v.SHA256 == want.digest
	case MediaStatResult:
		return want.method == MediaStat && v.MediaID == want.mediaID && (v.TreeID == "" || v.TreeID == want.treeID)
	case MediaReadResult:
		return want.method == MediaRead && v.MediaID == want.mediaID && v.Offset == want.offset &&
			v.NextOffset == min(v.Bytes, want.offset+want.length)
	case MediaExportResult:
		return want.method == MediaExport && v.MediaID == want.mediaID
	}
	return false
}
