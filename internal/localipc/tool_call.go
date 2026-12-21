package localipc

import (
	"encoding/json"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const ToolCallCapabilitiesVersion = 1

var errToolCall = errors.New("localipc: invalid tool call sequence")

func checkToolCallVersion(version int) error {
	if version != ToolCallCapabilitiesVersion {
		return errors.New("localipc: invalid tool call capabilities")
	}
	return nil
}

// Tool events have a closed public envelope. In particular, an ID or raw
// input/result alongside a valid sequence must not reach either projection.
type publicToolEvent struct {
	RunID     string       `json:"run_id"`
	Event     driver.Event `json:"event"`
	Admission int64        `json:"admission_seq,omitempty"`
}

func (e TreeEvent) checkToolCall(payload, event object) error {
	var r publicToolEvent
	v := &r.Event
	if e.Candidate != nil || payload.decode(map[string]any{"run_id": &r.RunID, "event": new(json.RawMessage)},
		map[string]any{"admission_seq": &r.Admission}) != nil || !hexIDPattern.MatchString(r.RunID) ||
		event.decode(map[string]any{"type": &v.Type, "tool_call_seq": (*driver.ToolCallSequence)(&v.ToolCallSeq)},
			map[string]any{"task_id": &v.TaskID, "tool": (*unicodeText)(&v.Tool), "text": (*unicodeText)(&v.Text)}) != nil ||
		!driver.ValidToolCallSeq(v.Type, v.Tool, e.Seq, v.ToolCallSeq, r.Admission) || validateHistoryDisplay(v.Type, v.Text, v.Tool) != nil {
		return errToolCall
	}
	if v.TaskID == "" || v.TaskID == e.TreeID {
		if payload["admission_seq"] != nil {
			return errToolCall
		}
	} else if !hexIDPattern.MatchString(v.TaskID) || r.Admission <= 0 {
		return errToolCall
	}
	return nil
}

// Called only after structural validation. Inspect the actual nested field,
// never a substring of arbitrary display text.
func (e TreeEvent) hasToolCall() bool {
	if e.Type != "driver.event" {
		return false
	}
	var p struct {
		Event struct {
			Start json.RawMessage `json:"tool_call_seq"`
		} `json:"event"`
	}
	return json.Unmarshal(e.Payload, &p) == nil && p.Event.Start != nil
}

func (e TreeEvent) withoutToolCall() (routedFrame, error) {
	var p publicToolEvent
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return routedFrame{}, err
	}
	p.Event.ToolCallSeq = 0
	raw, err := json.Marshal(p)
	if err != nil {
		return routedFrame{}, err
	}
	e.Payload = raw
	return encodeEvent(e)
}

// A page can begin in the middle of an invocation. Only starts before its
// covered range may be missing. Keep the terminal bit until the page ends.
type toolCallPage map[int64]struct {
	run, tool string
	ended     bool
}

func (p toolCallPage) accept(run, kind, tool string, seq, start, admission, first int64) bool {
	if start == 0 {
		return true
	}
	if !driver.ValidToolCallSeq(kind, tool, seq, start, admission) {
		return false
	}
	call, known := p[start]
	if known {
		if call.run != run || call.tool != tool || call.ended {
			return false
		}
	} else if kind != "tool_start" && start >= first {
		return false
	}
	call.run, call.tool, call.ended = run, tool, kind == "tool_end"
	p[start] = call
	return true
}
