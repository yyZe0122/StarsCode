package driver

import (
	"encoding/json"
	"errors"
	"strconv"
)

// ToolCallSequence decodes an explicitly present sequence. Zero denotes
// absence in Go and must never be sent as a value on the wire.
type ToolCallSequence int64

func (s *ToolCallSequence) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != text {
		return errors.New("invalid tool call sequence")
	}
	*s = ToolCallSequence(n)
	return nil
}

// ValidToolCallSeq checks what a single event can prove, even when a page
// starts after the call. Core also verifies the live start on commit/replay.
func ValidToolCallSeq(kind, tool string, seq, start, admission int64) bool {
	if start == 0 {
		return true
	}
	return tool != "" && start > admission && (kind == "tool_start" && start == seq ||
		(kind == "tool_progress" || kind == "tool_end") && start < seq)
}
