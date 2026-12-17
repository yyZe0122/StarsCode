package providerapi

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxImageBytes remains the limit for inline uploads, workflow images and generated output.
	MaxImageBytes      = 512 << 10
	MaxInputImageBytes = 10 << 20
	MaxImagesPerTurn   = 64
	MaxVideoBytes      = 8 << 20
	MaxVideoDurationMS = 60_000
)

// MediaRef names a bound copy. Its metadata alone never grants read access.
type MediaRef struct {
	WorkspaceKey string `json:"workspace_key"`
	TreeID       string `json:"tree_id"`
	MediaID      string `json:"media_id"`
	MIME         string `json:"mime"`
	Bytes        int    `json:"bytes"`
	SHA256       string `json:"sha256"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
}

var (
	mediaID         = regexp.MustCompile(`^[0-9a-f]{32}$`)
	mediaDigest     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	mediaURL        = regexp.MustCompile(`(?i)data:(?:image|audio|video)/[^,\s]+,`)
	errMediaRef     = errors.New("invalid media reference")
	errMediaBlock   = errors.New("invalid message block")
	errMediaMessage = errors.New("invalid message body")
)

func (r MediaRef) IsVideo() bool {
	return r.MIME == "video/mp4" || r.MIME == "video/webm"
}

func (r MediaRef) Validate() error {
	if !mediaDigest.MatchString(r.WorkspaceKey) || !mediaID.MatchString(r.TreeID) ||
		!mediaID.MatchString(r.MediaID) || !mediaDigest.MatchString(r.SHA256) || r.Bytes <= 0 {
		return errMediaRef
	}
	if r.IsVideo() {
		if r.Bytes > MaxVideoBytes || r.DurationMS <= 0 || r.DurationMS > MaxVideoDurationMS {
			return errMediaRef
		}
	} else if r.Bytes > MaxInputImageBytes || r.DurationMS != 0 ||
		!IsImageMIME(r.MIME) {
		return errMediaRef
	}
	return nil
}

// ValidateImage checks the size and declared file signature without decoding pixels.
func ValidateImage(mime string, data []byte) error {
	if len(data) > MaxImageBytes {
		return errors.New("image exceeds 512 KiB")
	}
	return ValidateInputImage(mime, data)
}

func IsImageMIME(mime string) bool {
	return mime == "image/png" || mime == "image/jpeg" || mime == "image/webp"
}

// ValidateInputImage also covers images received in bounded chunks.
func ValidateInputImage(mime string, data []byte) error {
	if len(data) > MaxInputImageBytes {
		return errors.New("image exceeds 10 MiB")
	}
	if mime == "image/png" && bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) ||
		mime == "image/jpeg" && bytes.HasPrefix(data, []byte("\xff\xd8\xff")) ||
		mime == "image/webp" && len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return nil
	}
	return errors.New("unsupported image or mismatched MIME type")
}

// MessageBlock holds either text or one reference, never inline media.
type MessageBlock struct {
	Type string   `json:"type"`
	Text string   `json:"text,omitempty"`
	Ref  MediaRef `json:"ref,omitzero"`
}

func (r MediaRef) blockType() string {
	if r.IsVideo() {
		return "video_ref"
	}
	return "image_ref"
}

func (b MessageBlock) validate() error {
	if b.Type == "text" {
		if b.Ref != (MediaRef{}) || !utf8.ValidString(b.Text) || strings.TrimSpace(b.Text) == "" || mediaURL.MatchString(b.Text) {
			return errMediaBlock
		}
		return nil
	}
	if b.Type != b.Ref.blockType() || b.Text != "" {
		return errMediaBlock
	}
	return b.Ref.Validate()
}

// NewMediaMessage builds a user input or an assistant image for history only.
func NewMediaMessage(role Role, text string, refs ...MediaRef) (Message, error) {
	m := Message{Role: role, Blocks: make([]MessageBlock, 0, len(refs)+1)}
	if text != "" {
		m.Blocks = append(m.Blocks, MessageBlock{Type: "text", Text: text})
	}
	for _, ref := range refs {
		m.Blocks = append(m.Blocks, MessageBlock{Type: ref.blockType(), Ref: ref})
	}
	if err := m.Validate(); err != nil {
		return Message{}, err
	}
	return m, nil
}

// Validate checks the body shape at input and storage boundaries. Assistant
// images may be kept in history but must never be replayed as model inputs.
func (m Message) Validate() error {
	if m.Blocks == nil {
		if !utf8.ValidString(m.Content) {
			return errors.New("invalid UTF-8 in message body")
		}
		if m.Role == RoleUser && strings.TrimSpace(m.Content) == "" {
			return errors.New("user message requires text or media")
		}
		return nil
	}
	if m.Content != "" || m.Thinking != "" || m.ToolCallID != "" || m.ToolCalls != nil || m.Replay != nil ||
		len(m.Blocks) < 1 || len(m.Blocks) > MaxImagesPerTurn+1 {
		return errMediaMessage
	}
	blocks := m.Blocks
	if blocks[0].Type == "text" {
		if err := blocks[0].validate(); err != nil {
			return err
		}
		blocks = blocks[1:]
	}
	if len(blocks) == 0 || len(blocks) > MaxImagesPerTurn ||
		m.Role != RoleUser && !(m.Role == RoleAssistant && len(blocks) == 1 && blocks[0].Type == "image_ref" && blocks[0].Ref.Bytes <= MaxImageBytes) {
		return errMediaMessage
	}
	refs := make([]MediaRef, len(blocks))
	for i, block := range blocks {
		if block.Type == "text" || block.validate() != nil {
			return errMediaBlock
		}
		refs[i] = block.Ref
	}
	return ValidateTurnMedia(refs)
}

// ValidateTurnMedia checks the shape shared by staged and bound inputs.
// The store or the message decoder checks each reference and its ownership.
func ValidateTurnMedia(refs []MediaRef) error {
	if len(refs) > MaxImagesPerTurn {
		return errMediaMessage
	}
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if seen[ref.MediaID] || ref.IsVideo() && len(refs) != 1 ||
			ref.WorkspaceKey != refs[0].WorkspaceKey || ref.TreeID != refs[0].TreeID {
			return errMediaMessage
		}
		seen[ref.MediaID] = true
	}
	return nil
}

// Text returns the single text body of a validated message.
func (m Message) Text() string {
	if len(m.Blocks) > 0 && m.Blocks[0].Type == "text" {
		return m.Blocks[0].Text
	}
	return m.Content
}

// MediaRefs returns references in message order. Historical assistant images
// are never an input authorization.
func (m Message) MediaRefs() []MediaRef {
	if m.Blocks == nil || m.Validate() != nil {
		return nil
	}
	refs := make([]MediaRef, 0, len(m.Blocks))
	for _, b := range m.Blocks {
		if b.Type != "text" {
			refs = append(refs, b.Ref)
		}
	}
	return refs
}

// MediaRef is for consumers requiring exactly one attachment.
func (m Message) MediaRef() (MediaRef, bool) {
	refs := m.MediaRefs()
	if len(refs) != 1 {
		return MediaRef{}, false
	}
	return refs[0], true
}
