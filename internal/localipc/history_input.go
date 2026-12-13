package localipc

import "errors"

const (
	HistoryInputInlineBytes = 8 << 10
	HistoryInputChunkBytes  = 64 << 10
	maxHistoryInputBytes    = 1 << 20
)

// HistoryInput describes the archived text, including only the retained
// prefix for a truncated delegation. Private storage references stay in Core.
type HistoryInput struct {
	Kind  string `json:"kind"`
	State string `json:"state"`
	Text  string `json:"text,omitempty"`
	Bytes int    `json:"bytes,omitempty"`
}

type HistoryInputReadParams struct {
	Workspace    string `json:"workspace"`
	TreeID       string `json:"tree_id"`
	RunID        string `json:"run_id"`
	TaskID       string `json:"task_id"`
	AdmissionSeq int64  `json:"admission_seq,string"`
	HeadSeq      int64  `json:"head_seq,string"`
	Offset       int    `json:"offset"`
}

type HistoryInputReadResult struct {
	Text       string `json:"text"`
	NextOffset int    `json:"next_offset"`
	EOF        bool   `json:"eof"`
}

func decodeHistoryInputReadParams(o object) (HistoryInputReadParams, error) {
	var p HistoryInputReadParams
	if o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "run_id": &p.RunID,
		"task_id": &p.TaskID, "admission_seq": (*wireSequence)(&p.AdmissionSeq),
		"head_seq": (*wireSequence)(&p.HeadSeq), "offset": &p.Offset,
	}, nil) != nil || p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) ||
		!hexIDPattern.MatchString(p.RunID) || !hexIDPattern.MatchString(p.TaskID) ||
		p.AdmissionSeq < 1 || p.Offset < 0 {
		return HistoryInputReadParams{}, errors.New("localipc: invalid history_input_read parameters")
	}
	return p, nil
}

func decodeHistoryInputReadResult(o object) (HistoryInputReadResult, error) {
	var v HistoryInputReadResult
	if err := o.decode(map[string]any{
		"text": (*unicodeText)(&v.Text), "next_offset": &v.NextOffset, "eof": &v.EOF,
	}, nil); err != nil {
		return HistoryInputReadResult{}, err
	}
	return v, v.validate()
}

func (v HistoryInputReadResult) validate() error {
	if len(v.Text) > HistoryInputChunkBytes || v.NextOffset < len(v.Text) ||
		v.NextOffset < 1 || v.NextOffset > maxHistoryInputBytes ||
		!v.EOF && (v.Text == "" || v.NextOffset == maxHistoryInputBytes) {
		return errors.New("localipc: invalid history input chunk")
	}
	return checkFrameStrings(v.Text)
}

// Matches checks the byte position of a decoded chunk against its request.
func (v HistoryInputReadResult) Matches(p HistoryInputReadParams) bool {
	return v.NextOffset-len(v.Text) == p.Offset
}

func (in *HistoryInput) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	var v HistoryInput
	if err := o.decode(map[string]any{"kind": &v.Kind, "state": &v.State}, map[string]any{
		"text": (*unicodeText)(&v.Text), "bytes": &v.Bytes,
	}); err != nil {
		return err
	}
	if o["text"] != nil && v.Text == "" || o["bytes"] != nil && v.Bytes == 0 {
		return errors.New("localipc: empty optional history input field")
	}
	if err := v.validate(); err != nil {
		return err
	}
	*in = v
	return nil
}

func (in HistoryInput) validate() error {
	if in.Kind != "user" && in.Kind != "delegation" || in.Kind == "user" && in.State == "truncated" {
		return errors.New("localipc: invalid history input source")
	}
	switch in.State {
	case "unrecorded", "withheld":
		if in.Bytes == 0 && in.Text == "" {
			return nil
		}
	case "recorded", "truncated":
		if in.Bytes > 0 && in.Bytes <= HistoryInputInlineBytes && len(in.Text) == in.Bytes {
			return checkFrameStrings(in.Text)
		}
		if in.Bytes > HistoryInputInlineBytes && in.Bytes <= maxHistoryInputBytes && in.Text == "" {
			return nil
		}
	}
	return errors.New("localipc: invalid history input content")
}
