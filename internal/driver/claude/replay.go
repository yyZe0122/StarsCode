package claude

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errReplay = errors.New("invalid Claude Code user replay")

// The only extra space in an ordinary image turn is the authorized
// base64 data. Do not use the larger text-handoff allowance here.
func (u *userFrame) readImageLine(r *bufio.Reader, first []byte) ([]byte, error) {
	limit := maxProtocolLine
	for _, ref := range u.images {
		limit += base64.StdEncoding.EncodedLen(ref.Bytes)
	}
	line := make([]byte, len(first), limit)
	copy(line, first)
	for {
		part, err := r.ReadSlice('\n')
		if len(part) > limit-len(line) || err == bufio.ErrBufferFull && len(part) == limit-len(line) {
			return nil, bufio.ErrBufferFull
		}
		line = append(line, part...)
		if err != bufio.ErrBufferFull {
			return line, err
		}
	}
}

type replayMessage struct {
	Role    string
	Content replayContent
}

func (f *streamFrame) decode(line []byte) error {
	if len(line) <= maxProtocolLine {
		return json.Unmarshal(line, f)
	}
	// Verify the only large field before decoding variable-length control
	// arrays. Keep its digest and skip the full RawMessage copy.
	var header struct {
		Type     string
		IsReplay bool
		Message  replayMessage
	}
	if json.Unmarshal(line, &header) != nil || header.Type != "user" || !header.IsReplay || !header.Message.valid(len(line)) {
		return errReplay
	}
	f.echo = &header.Message.Content
	return json.Unmarshal(line, &struct {
		*streamFrame
		Message struct{} `json:"message"`
	}{streamFrame: f})
}

type imageBytes []byte

func (b *imageBytes) UnmarshalJSON(raw []byte) error {
	// encoding/json also accepts numeric arrays for []byte. Only a bounded
	// base64 string is a valid SDK source.
	if raw[0] != '"' || len(raw)-2 > base64.StdEncoding.EncodedLen(maxImageBytes) {
		return errReplay
	}
	return json.Unmarshal(raw, (*[]byte)(b))
}

type replayContent struct {
	text       string
	textBytes  int
	imageBytes int
	images     []providerapi.MediaRef
}

// Decode at most one image at a time. Neither the encoded data nor the
// decoded bytes may reach the interaction queue, even on a late replay.
func (r *replayContent) UnmarshalJSON(raw []byte) error {
	if r.textBytes != 0 || len(r.images) != 0 {
		return errReplay
	}
	if raw[0] == '"' {
		return r.readText(raw)
	}
	if raw[0] != '[' {
		return errReplay
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if _, err := d.Token(); err != nil {
		return errReplay
	}
	for d.More() {
		var block struct {
			Type   string
			Text   json.RawMessage
			Source *imageSource
		}
		if d.Decode(&block) != nil {
			return errReplay
		}
		switch block.Type {
		case "text":
			if r.textBytes != 0 || len(r.images) != 0 || block.Source != nil || r.readText(block.Text) != nil {
				return errReplay
			}
		case "image":
			s := block.Source
			if len(r.images) == maxImagesPerTurn || block.Text != nil || s == nil || s.Type != "base64" ||
				len(s.Data) > maxImageBytes || providerapi.ValidateInputImage(s.MIME, s.Data) != nil {
				return errReplay
			}
			r.imageBytes += base64.StdEncoding.EncodedLen(len(s.Data))
			r.images = append(r.images, providerapi.MediaRef{
				MIME: s.MIME, Bytes: len(s.Data), SHA256: fmt.Sprintf("%x", sha256.Sum256(s.Data)),
			})
		default:
			return errReplay
		}
	}
	return nil
}

func (r *replayContent) readText(raw []byte) error {
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &r.text) != nil ||
		strings.ContainsRune(r.text, utf8.RuneError) && !driver.ValidJSONUnicode(raw) {
		return errReplay
	}
	r.textBytes = len(raw)
	return nil
}

func (m replayMessage) valid(size int) bool {
	r := m.Content
	return m.Role == "user" && (r.textBytes != 0 || len(r.images) != 0) && size-r.textBytes-r.imageBytes <= maxProtocolLine &&
		(len(r.images) == 0 || r.textBytes+r.imageBytes <= maxImageRequestBytes)
}

func (f streamFrame) replay(size int) (replayContent, bool) {
	if f.echo != nil {
		return *f.echo, true
	}
	var message replayMessage
	if f.Type != "user" || !f.IsReplay || json.Unmarshal(f.Message, &message) != nil {
		return replayContent{}, false
	}
	return message.Content, message.valid(size)
}

func (f streamFrame) replayText(size int) (string, bool) {
	r, ok := f.replay(size)
	return r.text, ok && len(r.images) == 0
}

func (f streamFrame) replays(user *userFrame, size int) bool {
	if f.UUID != user.UUID || !f.belongsToUser(user.UUID) {
		return false
	}
	if len(user.images) == 0 {
		text, ok := f.replayText(size)
		return ok && text == user.Message.Content
	}
	r, ok := f.replay(size)
	if !ok || r.text != user.Message.Content || (r.textBytes != 0) != (user.Message.Content != "") || len(r.images) != len(user.images) ||
		!user.ClientComposed && size-r.imageBytes > maxProtocolLine {
		return false
	}
	for i, ref := range user.images {
		got := r.images[i]
		if got.MIME != ref.MIME || got.Bytes != ref.Bytes || got.SHA256 != ref.SHA256 {
			return false
		}
	}
	return true
}
