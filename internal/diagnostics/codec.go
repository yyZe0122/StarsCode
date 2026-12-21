package diagnostics

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

// MaxLineBytes includes the terminating LF.
const MaxLineBytes = 4 << 10

// Sequence is a canonical decimal string on disk and on the wire. Cursors
// may be zero. An entry always requires a positive sequence.
type Sequence int64

var errSequence = errors.New("diagnostics: invalid sequence")

func (s Sequence) MarshalJSON() ([]byte, error) {
	if s < 0 {
		return nil, errSequence
	}
	return json.Marshal(strconv.FormatInt(int64(s), 10))
}

func (s *Sequence) UnmarshalJSON(data []byte) error {
	var text string
	if json.Unmarshal(data, &text) != nil || len(text) > 1 && text[0] == '0' {
		return errSequence
	}
	n, err := strconv.ParseUint(text, 10, 63)
	if err != nil {
		return errSequence
	}
	*s = Sequence(n)
	return nil
}

func (id ProviderID) MarshalText() ([]byte, error) { return []byte(id.digest), nil }

func (e Entry) MarshalJSON() ([]byte, error) {
	if !e.valid() {
		return nil, errEntry
	}
	type wire Entry
	b, err := json.Marshal(wire(e))
	if err != nil || len(b)+1 > MaxLineBytes {
		return nil, errEntry
	}
	return b, nil
}

func (e *Entry) UnmarshalJSON(data []byte) error {
	if len(data)+1 > MaxLineBytes || !utf8.Valid(data) {
		return errEntry
	}
	var v Entry
	err := decodeFields(data, map[string]any{
		"failure": &v.Failure, "seq": &v.Seq, "at": &v.At, "level": &v.Level, "component": &v.Component,
		"operation": &v.Operation, "result": &v.Result, "duration_ms": &v.DurationMS,
		"tree_id": &v.TreeID, "run_id": &v.RunID, "task_id": &v.TaskID,
		"provider_id": &v.ProviderID.digest, "instance_id": &v.InstanceID, "correlation_id": &v.CorrelationID, "attrs": &v.Attrs,
	})
	if err != nil || !v.valid() {
		return errEntry
	}
	*e = v
	return nil
}

func (a *Attrs) UnmarshalJSON(data []byte) error {
	var v Attrs
	if err := decodeFields(data, map[string]any{
		"count": &v.Count, "http_status": &v.HTTPStatus, "driver": &v.Driver, "reclaim_scope": &v.ReclaimScope,
	}); err != nil || !v.valid() {
		return errEntry
	}
	*a = v
	return nil
}

// Consume exact field names once. The standard struct decoder also accepts
// case aliases, duplicates and nulls. Never include input in an error.
func decodeFields(data []byte, fields map[string]any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return errEntry
	}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] == nil {
			return errEntry
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || bytes.Equal(value, []byte(`""`)) ||
			json.Unmarshal(value, fields[key]) != nil {
			return errEntry
		}
		delete(fields, key)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return errEntry
	}
	if _, err := d.Token(); err != io.EOF {
		return errEntry
	}
	return nil
}

func (e Entry) Line() ([]byte, error) {
	data, err := e.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// DecodeLine accepts one complete record. Only the decoded fields survive
// for re-encoding on the wire.
func DecodeLine(line []byte) (Entry, error) {
	var e Entry
	if len(line) == 0 || len(line) > MaxLineBytes || bytes.IndexByte(line, '\n') != len(line)-1 ||
		e.UnmarshalJSON(line[:len(line)-1]) != nil {
		return Entry{}, errEntry
	}
	return e, nil
}
