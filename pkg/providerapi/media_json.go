package providerapi

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Consume each exact field once. Struct decoding alone would merge duplicates,
// accept case aliases and silently turn null into zero values. Keep any
// unconsumed keys so callers can distinguish omission from an explicit zero.
func decodeMessageFields(data []byte, fields map[string]any) (int, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') || !utf8.Valid(data) {
		return 0, errMediaMessage
	}
	n := len(fields)
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] == nil {
			return 0, errMediaMessage
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || json.Unmarshal(value, fields[key]) != nil {
			return 0, errMediaMessage
		}
		delete(fields, key)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return 0, errMediaMessage
	}
	if _, err := d.Token(); err != io.EOF {
		return 0, errMediaMessage
	}
	return n - len(fields), nil
}

func (r *MediaRef) UnmarshalJSON(data []byte) error {
	var v MediaRef
	fields := map[string]any{
		"workspace_key": &v.WorkspaceKey, "tree_id": &v.TreeID, "media_id": &v.MediaID,
		"mime": &v.MIME, "bytes": &v.Bytes, "sha256": &v.SHA256, "duration_ms": &v.DurationMS,
	}
	if _, err := decodeMessageFields(data, fields); err != nil || fields["duration_ms"] == nil && !v.IsVideo() {
		return errMediaRef
	}
	if err := v.Validate(); err != nil {
		return err
	}
	*r = v
	return nil
}

// Skip escaped backslashes and valid pairs before checking for lone UTF-16
// surrogates, which encoding/json otherwise replaces with U+FFFD.
var blockEscapes = regexp.MustCompile(`(?i)\\\\|\\u(?:d[89ab][0-9a-f]{2}\\ud[c-f][0-9a-f]{2}|d[89a-f][0-9a-f]{2})`)

func (b *MessageBlock) UnmarshalJSON(data []byte) error {
	var v MessageBlock
	n, err := decodeMessageFields(data, map[string]any{"type": &v.Type, "text": &v.Text, "ref": &v.Ref})
	if err != nil || n != 2 || v.validate() != nil {
		return errMediaBlock
	}
	if strings.ContainsRune(v.Text, utf8.RuneError) {
		for _, escape := range blockEscapes.FindAll(data, -1) {
			if len(escape) == 6 {
				return errMediaBlock
			}
		}
	}
	*b = v
	return nil
}

func (m Message) MarshalJSON() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	type wire Message
	return json.Marshal(wire(m))
}

func (m *Message) UnmarshalJSON(data []byte) error {
	var v Message
	fields := map[string]any{
		"role": &v.Role, "content": &v.Content, "blocks": &v.Blocks, "thinking": &v.Thinking,
		"tool_call_id": &v.ToolCallID, "tool_calls": &v.ToolCalls, "replay": &v.Replay,
	}
	n, err := decodeMessageFields(data, fields)
	if err != nil || fields["role"] != nil || fields["content"] != nil || v.Blocks != nil && n != 3 {
		return errMediaMessage
	}
	if err := v.Validate(); err != nil {
		return err
	}
	*m = v
	return nil
}
