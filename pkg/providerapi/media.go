package providerapi

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	MaxImageBytes      = 512 << 10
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
	} else if r.Bytes > MaxImageBytes || r.DurationMS != 0 ||
		(r.MIME != "image/png" && r.MIME != "image/jpeg" && r.MIME != "image/webp") {
		return errMediaRef
	}
	return nil
}

// ValidateImage checks the size and declared file signature without decoding pixels.
func ValidateImage(mime string, data []byte) error {
	if len(data) > MaxImageBytes {
		return errors.New("image exceeds 512 KiB")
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
func NewMediaMessage(role Role, text string, ref MediaRef) (Message, error) {
	m := Message{Role: role, Blocks: make([]MessageBlock, 0, 2)}
	if text != "" {
		m.Blocks = append(m.Blocks, MessageBlock{Type: "text", Text: text})
	}
	m.Blocks = append(m.Blocks, MessageBlock{Type: ref.blockType(), Ref: ref})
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
		len(m.Blocks) < 1 || len(m.Blocks) > 2 {
		return errMediaMessage
	}
	if len(m.Blocks) == 2 && (m.Blocks[0].Type != "text" || m.Blocks[0].validate() != nil) {
		return errMediaBlock
	}
	last := m.Blocks[len(m.Blocks)-1]
	if last.Type == "text" || m.Role != RoleUser && !(m.Role == RoleAssistant && last.Type == "image_ref") {
		return errMediaMessage
	}
	return last.validate()
}

// Text returns the single text body of a validated message.
func (m Message) Text() string {
	if len(m.Blocks) == 2 {
		return m.Blocks[0].Text
	}
	return m.Content
}

// MediaRef also returns historical assistant output. Callers must check role
// and authorization separately before using a reference as input.
func (m Message) MediaRef() (MediaRef, bool) {
	if m.Blocks == nil || m.Validate() != nil {
		return MediaRef{}, false
	}
	return m.Blocks[len(m.Blocks)-1].Ref, true
}
