package localipc

import (
	"encoding/json"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

var errRootTurns = errors.New("localipc: invalid root turns page")

func (p RootTurnsPage) MarshalJSON() ([]byte, error) {
	if p.Turns == nil {
		p.Turns = []ConversationTurn{}
	}
	type page RootTurnsPage
	return json.Marshal(page(p))
}

func (t ConversationTurn) MarshalJSON() ([]byte, error) {
	if t.Reply == nil {
		t.Reply = []TurnItem{}
	}
	if t.Notices == nil {
		t.Notices = []TurnItem{}
	}
	if t.Process.Issues == nil {
		t.Process.Issues = []TurnProcessIssue{}
	}
	type turn ConversationTurn
	return json.Marshal(turn(t))
}

func (p *RootTurnsPage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var page RootTurnsPage
	if err != nil || o.decode(map[string]any{
		"tree_id": &page.TreeID, "head_seq": (*wireSequence)(&page.HeadSeq), "turns": &page.Turns, "has_more": &page.HasMore,
	}, map[string]any{
		"run_id": &page.RunID, "next_before_start_seq": (*wireSequence)(&page.NextBeforeStartSeq),
	}) != nil || o["run_id"] != nil && page.RunID == "" || (o["next_before_start_seq"] != nil) != page.HasMore ||
		page.validate() != nil {
		return errRootTurns
	}
	*p = page
	return nil
}

func (t *ConversationTurn) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return errRootTurns
	}
	var turn ConversationTurn
	if raw := o["media"]; raw != nil {
		ref, err := decodeMediaRef(raw)
		if err != nil {
			return errRootTurns
		}
		turn.Media = &ref
		delete(o, "media")
	}
	if o.takeTurnFailure(&turn.Failure, true) != nil || o.decode(map[string]any{
		"run_id": &turn.RunID, "start_seq": (*wireSequence)(&turn.StartSeq), "started_at": &turn.StartedAt,
		"source": &turn.Source, "state": &turn.State, "reply": &turn.Reply, "notices": &turn.Notices,
		"body_count": &turn.BodyCount, "body_pending": &turn.BodyPending, "process": &turn.Process,
	}, map[string]any{
		"end_seq": (*wireSequence)(&turn.EndSeq), "ended_at": &turn.EndedAt, "input": &turn.Input,
		"steered": &turn.Steered, "reason": &turn.Reason,
	}) != nil || o["end_seq"] != nil && turn.EndSeq == 0 || o["ended_at"] != nil && turn.EndedAt == "" ||
		turn.Failure != nil && turn.State != "failed" ||
		o["steered"] != nil && !turn.Steered || o["reason"] != nil && turn.Reason == "" {
		return errRootTurns
	}
	*t = turn
	return nil
}

func (s *TurnProcessSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"item_count": &s.ItemCount, "thinking_blocks": &s.ThinkingBlocks, "tool_calls": &s.ToolCalls,
		"tool_progress": &s.ToolProgress, "tool_results": &s.ToolResults, "issues": &s.Issues,
	}, nil) != nil {
		return errRootTurns
	}
	return nil
}

func (i *TurnProcessIssue) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"kind": &i.Kind, "count": &i.Count, "first_item_index": (*wireSequence)(&i.FirstItemIndex), "first_seq": (*wireSequence)(&i.FirstSeq),
	}, nil) != nil {
		return errRootTurns
	}
	return nil
}

func (s TurnProcessSummary) valid(start, last int64) bool {
	remaining := s.ItemCount
	if remaining < 0 || int64(remaining) > last-start {
		return false
	}
	for _, n := range []int{s.ThinkingBlocks, s.ToolCalls, s.ToolProgress, s.ToolResults} {
		if n < 0 || n > remaining {
			return false
		}
		remaining -= n
	}
	seen := make(map[string]bool)
	for _, issue := range s.Issues {
		if !validTurnIssue(issue.Kind) || seen[issue.Kind] || issue.Count < 1 || issue.FirstItemIndex < 0 ||
			int64(issue.Count) > int64(s.ItemCount)-issue.FirstItemIndex ||
			issue.FirstSeq <= start || issue.FirstSeq > last || issue.FirstSeq-start <= issue.FirstItemIndex ||
			issue.Kind == "failed" && issue.Count > s.ToolResults || issue.Kind == "error" && issue.Count > s.ToolProgress ||
			issue.Count > s.ToolResults+s.ToolProgress {
			return false
		}
		seen[issue.Kind] = true
	}
	return remaining == 0
}

func (p RootTurnsPage) validate() error {
	if !hexIDPattern.MatchString(p.TreeID) || p.HeadSeq < 1 || len(p.Turns) > RootTurnsMaxLimit ||
		p.RunID != "" && (p.HasMore || len(p.Turns) != 1 || p.Turns[0].RunID != p.RunID) ||
		p.HasMore && (len(p.Turns) == 0 || p.NextBeforeStartSeq != p.Turns[0].StartSeq || p.NextBeforeStartSeq <= 1) ||
		!p.HasMore && p.NextBeforeStartSeq != 0 {
		return errRootTurns
	}
	var prev int64
	seen := make(map[string]bool, len(p.Turns))
	for _, t := range p.Turns {
		if seen[t.RunID] || t.StartSeq <= prev || t.StartSeq > p.HeadSeq || !hexIDPattern.MatchString(t.RunID) ||
			!validTimestamp(t.StartedAt) || t.Source != "user" && (t.Source != "workflow_followup" || t.StartSeq == 1 || t.Input != nil || t.Steered) ||
			t.Input != nil && (t.Input.Kind != "user" || t.Input.validate() != nil) ||
			t.Failure != nil && (t.State != "failed" || !t.Failure.Valid()) ||
			t.Reason != "" && (t.State != "failed" || t.Reason != string(driver.OfficialPermissionUnavailable)) ||
			t.Media != nil && (t.State != "completed" || t.Media.TreeID != p.TreeID || t.Media.IsVideo() || t.Media.Validate() != nil) {
			return errRootTurns
		}
		seen[t.RunID] = true
		last := p.HeadSeq
		if t.State == "running" {
			if t.EndSeq != 0 || t.EndedAt != "" {
				return errRootTurns
			}
		} else {
			if !driver.TaskTerminal(t.State).Valid() || t.EndSeq <= t.StartSeq || t.EndSeq > last || !validTimestamp(t.EndedAt) {
				return errRootTurns
			}
			last = t.EndSeq
		}
		prev = last
		if !t.Process.valid(t.StartSeq, last) || t.BodyCount < 0 || int64(t.BodyCount)-1 > last-t.StartSeq ||
			t.BodyPending && (len(p.Turns) != 1 || t.BodyCount == 0 || len(t.Reply)+len(t.Notices) != 0) ||
			!t.BodyPending && !t.validBody(last) {
			return errRootTurns
		}
	}
	return nil
}

// FillBody validates the reassembled item stream against the original turn,
// including candidate transitions that crossed a frame boundary.
func (t *ConversationTurn) FillBody(items []TurnItem, head int64) error {
	if !t.BodyPending || len(items) != t.BodyCount {
		return errRootTurns
	}
	filled := *t
	filled.BodyPending = false
	for _, item := range items {
		if item.Type == "delta" {
			filled.Reply = append(filled.Reply, item)
		} else {
			filled.Notices = append(filled.Notices, item)
		}
	}
	if filled.EndSeq != 0 {
		head = filled.EndSeq
	}
	if !filled.validBody(head) {
		return errRootTurns
	}
	*t = filled
	return nil
}

// The two arrays are ordered subsequences of a single, gap-free body.
func (t ConversationTurn) validBody(last int64) bool {
	if t.BodyCount != len(t.Reply)+len(t.Notices) {
		return false
	}
	var chain candidateChain
	var prev int64
	reply, notices := t.Reply, t.Notices
	for index := range t.BodyCount {
		var item TurnItem
		if len(reply) > 0 && reply[0].ItemIndex == int64(index) {
			item, reply = reply[0], reply[1:]
			if item.Type != "delta" {
				return false
			}
		} else {
			if len(notices) == 0 || notices[0].ItemIndex != int64(index) || notices[0].Type == "delta" {
				return false
			}
			item, notices = notices[0], notices[1:]
		}
		if item.FirstSeq <= prev || item.Offset != 0 || item.TextBytes != int64(len(item.Text)) ||
			!item.valid("body", t.StartSeq, last) || !chain.accept(t.RunID, item.FirstSeq, item.Candidate, t.StartSeq) ||
			item.LastSeq == t.EndSeq && item.Candidate == nil ||
			item.exhausted() != (item.LastSeq == t.EndSeq && t.State == "failed") {
			return false
		}
		prev = item.LastSeq
	}
	return true
}

func (p RootTurnsParams) matches(value any) bool {
	result, ok := value.(RootTurnsResult)
	return ok && result.Matches(p)
}

func (v RootTurnsResult) Matches(p RootTurnsParams) bool {
	page := v.RootTurns
	if page.TreeID != p.TreeID || page.HeadSeq != p.HeadSeq || page.RunID != p.RunID ||
		len(page.Turns) > p.PageLimit() || len(page.Turns) == 0 && p.RunID != "" {
		return false
	}
	for _, t := range page.Turns {
		if p.BeforeStartSeq != nil && (t.StartSeq >= *p.BeforeStartSeq || t.EndSeq == 0 || t.EndSeq >= *p.BeforeStartSeq) ||
			(t.Input != nil) != (p.IncludeInput && t.Source == "user") || t.Media != nil && !p.IncludeMedia || t.Steered && !p.Steering ||
			!authorizedTurnItems(t.Notices, p.IncludeInput, p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering) {
			return false
		}
	}
	return true
}
