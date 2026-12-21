package localipc

import (
	"encoding/json"
	"errors"
	"math"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

var errTurnItems = errors.New("localipc: invalid root turn items page")

func (p RootTurnItemsPage) MarshalJSON() ([]byte, error) {
	if p.Items == nil {
		p.Items = []TurnItem{}
	}
	type page RootTurnItemsPage
	return json.Marshal(page(p))
}

func (p *RootTurnItemsPage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var page RootTurnItemsPage
	if err != nil || o.decode(map[string]any{
		"tree_id": &page.TreeID, "head_seq": (*wireSequence)(&page.HeadSeq), "run_id": &page.RunID,
		"start_seq": (*wireSequence)(&page.StartSeq), "section": &page.Section, "items": &page.Items, "eof": &page.EOF,
	}, map[string]any{"next": &page.Next}) != nil || page.validate() != nil {
		return errTurnItems
	}
	*p = page
	return nil
}

func (c *TurnItemCursor) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"item_index": (*wireSequence)(&c.ItemIndex), "offset": (*wireSequence)(&c.Offset)}, nil) != nil {
		return errTurnItems
	}
	return nil
}

func (i *TurnItem) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var item TurnItem
	if err != nil || o.decode(map[string]any{
		"item_index": (*wireSequence)(&item.ItemIndex), "type": &item.Type, "at": &item.At,
		"first_seq": (*wireSequence)(&item.FirstSeq), "last_seq": (*wireSequence)(&item.LastSeq),
		"offset": (*wireSequence)(&item.Offset), "text_bytes": (*wireSequence)(&item.TextBytes),
	}, map[string]any{
		"text": (*unicodeText)(&item.Text), "tool": (*unicodeText)(&item.Tool), "issues": &item.Issues,
		"tool_call_seq": (*driver.ToolCallSequence)(&item.ToolCallSeq),
		"candidate":     &item.Candidate, "steer_id": &item.SteerID, "input": &item.Input,
	}) != nil || o["text"] != nil && item.Text == "" || o["tool"] != nil && item.Tool == "" ||
		o["issues"] != nil && len(item.Issues) == 0 || o["steer_id"] != nil && item.SteerID == "" {
		return errTurnItems
	}
	*i = item
	return nil
}

func validTurnIssue(kind string) bool {
	return kind == "failed" || kind == "error" || kind == "truncated" || kind == "unknown"
}

func (i TurnItem) exhausted() bool {
	return i.Candidate != nil && len(i.Candidate.Steps) > 0 && i.Candidate.Steps[len(i.Candidate.Steps)-1].Reason != "selected"
}

func (i TurnItem) valid(section string, start, last int64) bool {
	if i.ItemIndex < 0 || i.ItemIndex == math.MaxInt64 || i.FirstSeq < start || i.LastSeq < i.FirstSeq || i.LastSeq > last ||
		i.ItemIndex > i.FirstSeq-start || !validTimestamp(i.At) || i.Offset < 0 || i.TextBytes < i.Offset ||
		int64(len(i.Text)) > i.TextBytes-i.Offset || i.TextBytes > 0 && i.Text == "" || checkFrameStrings(i.Text, i.Tool) != nil ||
		i.Type != "candidate" && (i.Candidate != nil || i.FirstSeq == start) ||
		i.Type != SteerApplied && (i.SteerID != "" || i.Input != nil) ||
		i.FirstSeq != i.LastSeq && i.Type != "delta" && i.Type != "thinking" {
		return false
	}
	if section == "body" {
		if i.Tool != "" || i.ToolCallSeq != 0 || len(i.Issues) != 0 {
			return false
		}
		switch i.Type {
		case "delta":
			return i.TextBytes > 0
		case driver.ModelFallback:
			return i.Offset == 0 && i.TextBytes == int64(len(i.Text)) && validateHistoryDisplay(i.Type, i.Text, "") == nil
		case SteerApplied:
			return i.TextBytes == 0 && ValidSteerID(i.SteerID) && (i.Input == nil ||
				i.Input.Kind == "user" && i.Input.Bytes <= HistoryInputInlineBytes && i.Input.validate() == nil)
		case "candidate":
			if i.Candidate == nil || i.Candidate.AdmissionSeq != start || i.TextBytes != 0 {
				return false
			}
			kind := CandidateSwitched
			if i.FirstSeq == start {
				kind = "run.started"
			} else if i.exhausted() {
				kind = "run.finished"
			}
			return i.Candidate.valid(kind, i.FirstSeq, "failed", false)
		}
		return false
	}
	switch i.Type {
	case "thinking":
		return i.TextBytes > 0 && i.Tool == "" && len(i.Issues) == 0
	case "tool_start":
		return i.TextBytes == 0 && len(i.Issues) == 0
	case "tool_progress", "tool_end":
		if i.Tool == "ask_user" && i.TextBytes != 0 || len(i.Issues) != 0 && i.TextBytes == 0 {
			return false
		}
		for j, kind := range i.Issues {
			if !validTurnIssue(kind) || slices.Contains(i.Issues[:j], kind) ||
				kind == "failed" && i.Type != "tool_end" || kind == "error" && i.Type != "tool_progress" ||
				(kind == "failed" || kind == "error") && slices.Contains(i.Issues, "unknown") {
				return false
			}
		}
		return true
	}
	return false
}

// NextCursor points to the first byte or item not included in this fragment.
func (i TurnItem) NextCursor() TurnItemCursor {
	if offset := i.Offset + int64(len(i.Text)); offset < i.TextBytes {
		return TurnItemCursor{ItemIndex: i.ItemIndex, Offset: offset}
	}
	return TurnItemCursor{ItemIndex: i.ItemIndex + 1}
}

func (p RootTurnItemsPage) validate() error {
	if !hexIDPattern.MatchString(p.TreeID) || !hexIDPattern.MatchString(p.RunID) || p.StartSeq < 1 || p.HeadSeq < p.StartSeq ||
		p.Section != "body" && p.Section != "process" || (p.Next == nil) != p.EOF || !p.EOF && len(p.Items) == 0 {
		return errTurnItems
	}
	var next TurnItemCursor
	var chain candidateChain
	tools := make(toolCallPage)
	var prev int64
	for j, item := range p.Items {
		first := p.Items[0].FirstSeq
		if p.Items[0].ItemIndex == 0 {
			first = p.StartSeq
		}
		if item.FirstSeq <= prev || !item.valid(p.Section, p.StartSeq, p.HeadSeq) ||
			!tools.accept(p.RunID, item.Type, item.Tool, item.FirstSeq, item.ToolCallSeq, p.StartSeq, first) ||
			j > 0 && (next.Offset != 0 || item.ItemIndex != next.ItemIndex || item.Offset != 0) ||
			!chain.accept(p.RunID, item.FirstSeq, item.Candidate, p.Items[0].FirstSeq) ||
			item.exhausted() && (j != len(p.Items)-1 || !p.EOF) {
			return errTurnItems
		}
		prev, next = item.LastSeq, item.NextCursor()
	}
	if p.EOF && next.Offset != 0 || !p.EOF && *p.Next != next {
		return errTurnItems
	}
	return nil
}

func authorizedTurnItems(items []TurnItem, input, fallback, candidates, steering bool) bool {
	for _, item := range items {
		if item.Type == driver.ModelFallback && !fallback || item.Candidate != nil && !candidates ||
			item.Type == SteerApplied && !steering || (item.Input != nil) != (input && item.Type == SteerApplied) {
			return false
		}
	}
	return true
}

func (p RootTurnItemsParams) matches(value any) bool {
	result, ok := value.(RootTurnItemsResult)
	return ok && result.Matches(p)
}

func (v RootTurnItemsResult) Matches(p RootTurnItemsParams) bool {
	page := v.RootTurnItems
	if page.TreeID != p.TreeID || page.HeadSeq != p.HeadSeq || page.RunID != p.RunID || page.Section != p.Section ||
		!p.ToolCalls && slices.ContainsFunc(page.Items, func(i TurnItem) bool { return i.ToolCallSeq != 0 }) ||
		!authorizedTurnItems(page.Items, p.IncludeInput, p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering) {
		return false
	}
	if len(page.Items) == 0 {
		return page.EOF && p.ItemIndex == 0 && p.Offset == 0
	}
	return page.Items[0].ItemIndex == p.ItemIndex && page.Items[0].Offset == p.Offset
}
