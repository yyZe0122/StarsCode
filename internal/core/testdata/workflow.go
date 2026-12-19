// Package testdata shares the scripted supervisor between the three offline peers.
package testdata

import (
	"encoding/json"
	"fmt"
	"slices"
)

const WorkflowText = "draft version one"

// Supervisor follows one two-node graph using only the pages received on the wire.
type Supervisor struct {
	Action    string
	Arguments json.RawMessage
}

func (s *Supervisor) Advance(text string) error {
	if s.Action != "" {
		var body map[string]string
		if json.Unmarshal([]byte(text), &body) != nil || body["error"] != "" || len(body["result"]) > 24<<10 {
			return fmt.Errorf("invalid %s response: %s", s.Action, text)
		}
		text = body["result"]
	}
	var page struct {
		StateSeq         int64  `json:"state_seq,string"`
		StarID           string `json:"star_id"`
		CanSeed          bool   `json:"can_seed"`
		CanComplete      bool   `json:"can_complete"`
		Ready, Unmet     []string
		Nodes, Artifacts []json.RawMessage
	}
	if json.Unmarshal([]byte(text), &page) != nil || page.StateSeq < 1 || page.StarID != "star" ||
		len(page.Nodes) != 2 || page.Ready == nil || page.Unmet == nil || page.Artifacts == nil {
		return fmt.Errorf("invalid workflow page after %q: %s", s.Action, text)
	}
	switch {
	case s.Action == "" && page.CanSeed:
		s.Action = "seed"
		s.Arguments = json.RawMessage(fmt.Sprintf(`{"action":"seed","state_seq":"%d","outputs":[{"port_id":"doc","type_id":"draft","modality":"text","text":%q}]}`, page.StateSeq, WorkflowText))
	case s.Action == "seed" && slices.Equal(page.Ready, []string{"planet"}) && len(page.Artifacts) == 1:
		s.Action = "step"
		s.Arguments = json.RawMessage(fmt.Sprintf(`{"action":"step","state_seq":"%d","node_id":"planet"}`, page.StateSeq))
	case s.Action == "step" && page.CanComplete && len(page.Unmet) == 0:
		s.Action = "complete"
		s.Arguments = json.RawMessage(fmt.Sprintf(`{"action":"complete","state_seq":"%d"}`, page.StateSeq))
	case s.Action == "complete" && !page.CanComplete && len(page.Unmet) == 0:
		*s = Supervisor{}
	default:
		return fmt.Errorf("unexpected workflow state after %q: %s", s.Action, text)
	}
	return nil
}
