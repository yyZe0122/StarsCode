package workflow

import (
	"bytes"
	"encoding/json"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// Control accompanies run.started or workflow.terminated. Private input is
// addressed by the tree, target node and its next attempt, never by a path.
type Control struct {
	PendingID        string         `json:"pending_id"`
	ExpectedStateSeq int64          `json:"expected_state_seq"`
	Action           string         `json:"action"`
	NodeID           string         `json:"node_id,omitempty"`
	EdgeID           string         `json:"edge_id,omitempty"`
	ReviewSeq        int64          `json:"review_seq,omitempty"`
	MaxTotalAttempts *int           `json:"max_total_attempts,omitempty"`
	MaxRetries       map[string]int `json:"max_retries,omitzero"`
	MaxReworks       map[string]int `json:"max_reworks,omitzero"`
	Model            string         `json:"model,omitempty"`
	InputSHA256      string         `json:"input_sha256,omitempty"`
	InputBytes       int            `json:"input_bytes,omitempty"`
}

type Resolution struct {
	PendingID        string `json:"pending_id"`
	ExpectedStateSeq int64  `json:"expected_state_seq"`
	Confirmed        bool   `json:"confirmed"`
	Terminate        bool   `json:"terminate"`
}

type AttemptOverride struct {
	Model       string `json:"model,omitempty"`
	InputSHA256 string `json:"input_sha256,omitempty"`
	InputBytes  int    `json:"input_bytes,omitempty"`
}

func (c Control) validArgs() bool {
	binding := c.Model != "" || c.InputSHA256 != "" || c.InputBytes != 0
	amend := binding || c.MaxTotalAttempts != nil || c.MaxRetries != nil || c.MaxReworks != nil
	switch c.Action {
	case "continue", "terminate":
		return !amend && c.NodeID == "" && c.EdgeID == "" && c.ReviewSeq == 0
	case "redirect":
		return !amend && (c.NodeID != "" && c.EdgeID == "" && c.ReviewSeq == 0 ||
			c.NodeID == "" && c.EdgeID != "" && c.ReviewSeq > 0)
	case "amend":
		if !amend || c.EdgeID != "" || c.ReviewSeq != 0 || binding != (c.NodeID != "") {
			return false
		}
		if _, _, ok := driver.SplitModelRef(c.Model); c.Model != "" && !ok {
			return false
		}
		return c.InputSHA256 == "" && c.InputBytes == 0 ||
			driver.ValidProfileRevision(c.InputSHA256) && c.InputBytes > 0 && c.InputBytes <= MaxPublicationBytes
	}
	return false
}

func (c *Control) UnmarshalJSON(raw []byte) error {
	var next Control
	var review *int64
	var size *int
	if err := decodeFields(raw, map[string]any{
		"pending_id": &next.PendingID, "expected_state_seq": &next.ExpectedStateSeq, "action": &next.Action,
		"node_id": &next.NodeID, "edge_id": &next.EdgeID, "review_seq": &review,
		"max_total_attempts": &next.MaxTotalAttempts, "max_retries": (*limitChanges)(&next.MaxRetries),
		"max_reworks": (*limitChanges)(&next.MaxReworks), "model": &next.Model,
		"input_sha256": &next.InputSHA256, "input_bytes": &size,
	}, "node_id", "edge_id", "review_seq", "max_total_attempts", "max_retries", "max_reworks",
		"model", "input_sha256", "input_bytes"); err != nil {
		return err
	}
	if review != nil {
		next.ReviewSeq = *review
	}
	if size != nil {
		next.InputBytes = *size
	}
	if review != nil && *review <= 0 || size != nil && *size <= 0 || !next.validArgs() {
		return invalid("control", "invalid decision arguments")
	}
	*c = next
	return nil
}

// A direct map decode silently accepts repeated keys and null values.
type limitChanges map[string]int

func (m *limitChanges) UnmarshalJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return invalid("limits", "expected limits by ID")
	}
	next := make(limitChanges)
	for d.More() {
		tok, err := d.Token()
		id, ok := tok.(string)
		var limit int
		if err != nil || !ok || !driver.ValidProfileID(id) || next[id] != 0 || d.Decode(&limit) != nil || limit <= 0 {
			return invalid("limits", "expected distinct IDs and positive limits")
		}
		next[id] = limit
	}
	if len(next) == 0 {
		return invalid("limits", "empty limits")
	}
	*m = next
	return nil
}

func (r *Resolution) UnmarshalJSON(raw []byte) error {
	var next Resolution
	if err := decodeFields(raw, map[string]any{
		"pending_id": &next.PendingID, "expected_state_seq": &next.ExpectedStateSeq,
		"confirmed": &next.Confirmed, "terminate": &next.Terminate,
	}); err != nil {
		return err
	}
	*r = next
	return nil
}
