package core

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// ConversationProjection indexes one tree in start order. Only the last,
// unfinished turn can change. The tree's ruleStarts already indexes run IDs.
type ConversationProjection struct {
	turns []projectedTurn
	// Keep sealed turns immutable. The first withdrawal sequence answers
	// visibility for any pinned historical head, including after replay.
	hidden       map[string]int64
	restored     map[string]bool
	retiredTasks map[string]bool
}

type projectedTurn struct {
	meta    localipc.ConversationTurn
	input   *inputRecord
	body    []projectedTurnItem
	process []projectedTurnItem
	open    string // delta or thinking, until the next visible boundary
}

type projectedTurnItem struct {
	localipc.TurnItem
	input  *inputRecord
	chunks []string
	ends   []turnChunkEnd
}

type turnChunkEnd struct {
	seq   int64
	bytes int64
}

// The snapshot copies mutable headers, never the accumulated text. Clip the
// append-only tails so a replay draft cannot write into live spare capacity.
func (t projectedTurn) snapshot() projectedTurn {
	if t.meta.EndSeq == 0 {
		t.body = snapshotTurnItems(t.body, t.open == "delta")
		t.process = snapshotTurnItems(t.process, t.open == "thinking")
		t.meta.Process.Issues = slices.Clone(t.meta.Process.Issues)
	}
	return t
}

func snapshotTurnItems(items []projectedTurnItem, open bool) []projectedTurnItem {
	if !open {
		return slices.Clip(items)
	}
	items = slices.Clone(items)
	tail := &items[len(items)-1]
	tail.chunks = slices.Clip(tail.chunks)
	tail.ends = slices.Clip(tail.ends)
	return items
}

func turnFailure(f *providerapi.Failure) *providerapi.Failure {
	if f == nil {
		return nil
	}
	result := *f
	if f.RPCCode != nil {
		result.RPCCode = new(*f.RPCCode)
	}
	if f.ExitCode != nil {
		result.ExitCode = new(*f.ExitCode)
	}
	return &result
}

func (p ConversationProjection) clone() ConversationProjection {
	p.turns = slices.Clone(p.turns)
	p.hidden = maps.Clone(p.hidden)
	p.restored = maps.Clone(p.restored)
	p.retiredTasks = maps.Clone(p.retiredTasks)
	if i := len(p.turns) - 1; i >= 0 {
		p.turns[i] = p.turns[i].snapshot()
	}
	return p
}

// Projection needs the committed timestamp. Other consumers of apply (e.g.
// ownership scans) only validate tree state and do not retain conversations.
func (s *treeState) applyCommitted(view treeProjection, record any, history v2DriverRules, at string) {
	s.index = s.nextIndex(view, record)
	s.apply(view, record, history)
	s.conversation.apply(view.TreeID, view.Seq, at, record, s.steers)
}

func (p *ConversationProjection) apply(treeID string, seq int64, at string, record any, steers map[string]steerEntry) {
	item := projectedTurnItem{TurnItem: localipc.TurnItem{FirstSeq: seq, LastSeq: seq, At: at}}
	switch r := record.(type) {
	case startRecord:
		meta := localipc.ConversationTurn{
			RunID: r.RunID, StartSeq: seq, StartedAt: at, State: running, Source: inputUser, Steered: r.SteeredFrom != nil,
			Process: localipc.TurnProcessSummary{Issues: []localipc.TurnProcessIssue{}},
		}
		if seq > 1 && r.WorkflowAttempt != nil {
			meta.Source = "workflow_followup"
		}
		input := &inputRecord{Kind: inputUser, State: inputUnrecorded}
		if r.Input != nil {
			// The verified descriptor outlives Append, its private body must not.
			input = &inputRecord{Kind: r.Input.Kind, State: r.Input.State, Ref: r.Input.Ref}
		}
		p.turns = append(p.turns, projectedTurn{meta: meta, input: input})
	case finishRecord:
		t := &p.turns[len(p.turns)-1]
		t.meta.State, t.meta.EndSeq, t.meta.EndedAt = r.State, seq, at
		t.open = ""
		if r.State == failed {
			t.meta.Failure = turnFailure(r.Failure)
			if r.Error == string(driver.OfficialPermissionUnavailable) {
				t.meta.Reason = r.Error
			}
		}
		if r.State == completed && r.Media != nil {
			t.meta.Media = new(*r.Media)
		}
	case candidateSwitchRecord:
		if r.TaskID != treeID {
			return
		}
	case steerStateRecord:
		if r.State != steerApplied {
			return
		}
		item.Type, item.SteerID, item.input = localipc.SteerApplied, r.SteerID, steers[r.SteerID].Input
	case outputRecord:
		e := r.Event
		if e.TaskID != "" && e.TaskID != treeID {
			return
		}
		t := &p.turns[len(p.turns)-1]
		item.Type = e.Type
		switch e.Type {
		case "assistant_end":
			t.open = ""
			return
		case "delta", "thinking":
			if e.Text == "" {
				return
			}
			section := &t.body
			if e.Type == "thinking" {
				section = &t.process
			}
			if t.open != e.Type {
				if e.Type == "thinking" {
					addProcessItem(&t.meta.Process, item.TurnItem)
				}
				*section = append(*section, item)
				t.open = e.Type
			}
			tail := &(*section)[len(*section)-1]
			tail.LastSeq = seq
			tail.TextBytes += int64(len(e.Text))
			tail.chunks = append(tail.chunks, e.Text)
			tail.ends = append(tail.ends, turnChunkEnd{seq, tail.TextBytes})
			return
		case "tool_start", "tool_progress", "tool_end":
			t.open = ""
			item.Tool, item.ToolCallSeq = e.Tool, e.ToolCallSeq
			if e.Type != "tool_start" && e.Tool != "ask_user" {
				item.Text, item.TextBytes = e.Text, int64(len(e.Text))
				item.Issues = toolIssues(e.Text, e.Type == "tool_end")
			}
			addProcessItem(&t.meta.Process, item.TurnItem)
			t.process = append(t.process, item)
			return
		case driver.ModelFallback:
			if !e.IsModelFallback() {
				return
			}
			item.Text, item.TextBytes = e.Text, int64(len(e.Text))
		default:
			return
		}
	default:
		return
	}
	if item.Type == "" {
		item.Type, item.Candidate = "candidate", candidateNotice(treeID, seq, record)
		if item.Candidate == nil {
			return
		}
	}
	t := &p.turns[len(p.turns)-1]
	t.open = ""
	t.body = append(t.body, item)
}

func addProcessItem(s *localipc.TurnProcessSummary, item localipc.TurnItem) {
	switch item.Type {
	case "thinking":
		s.ThinkingBlocks++
	case "tool_start":
		s.ToolCalls++
	case "tool_progress":
		s.ToolProgress++
	case "tool_end":
		s.ToolResults++
	}
	for _, kind := range item.Issues {
		i := slices.IndexFunc(s.Issues, func(issue localipc.TurnProcessIssue) bool { return issue.Kind == kind })
		if i < 0 {
			i = len(s.Issues)
			s.Issues = append(s.Issues, localipc.TurnProcessIssue{Kind: kind, FirstItemIndex: int64(s.ItemCount), FirstSeq: item.FirstSeq})
		}
		s.Issues[i].Count++
	}
	s.ItemCount++
}

// Only the final turn at H can straddle the cut. A merged item may itself
// straddle H, even if invisible records separate the underlying chunks.
func (t projectedTurn) prefix(head int64) projectedTurn {
	if t.meta.EndSeq != 0 && t.meta.EndSeq <= head {
		return t
	}
	t.meta.State, t.meta.EndSeq, t.meta.EndedAt = running, 0, ""
	t.meta.Failure, t.meta.Reason, t.meta.Media = nil, "", nil
	t.body = turnItemPrefix(t.body, head)
	t.process = turnItemPrefix(t.process, head)
	if len(t.process) != t.meta.Process.ItemCount {
		t.meta.Process = localipc.TurnProcessSummary{Issues: []localipc.TurnProcessIssue{}}
		for _, item := range t.process {
			addProcessItem(&t.meta.Process, item.TurnItem)
		}
	}
	return t
}

func turnItemPrefix(items []projectedTurnItem, head int64) []projectedTurnItem {
	n := sort.Search(len(items), func(i int) bool { return items[i].FirstSeq > head })
	items = items[:n:n]
	if n == 0 || items[n-1].LastSeq <= head {
		return items
	}
	items = slices.Clone(items)
	item := &items[n-1]
	count := sort.Search(len(item.ends), func(i int) bool { return item.ends[i].seq > head })
	item.chunks, item.ends = item.chunks[:count:count], item.ends[:count:count]
	item.LastSeq, item.TextBytes = item.ends[count-1].seq, item.ends[count-1].bytes
	return items
}

// textWindow seeks by cumulative UTF-8 byte count and copies at most a frame.
// Neither paging nor retrying the tail of a large reply joins the whole item.
func (i projectedTurnItem) textWindow(offset, limit int64) (string, error) {
	if offset < 0 || offset > 0 && (offset >= i.TextBytes || i.Type == driver.ModelFallback) {
		return "", errInvalidHistoryCursor
	}
	if len(i.chunks) == 0 {
		if offset > 0 && !utf8.RuneStart(i.Text[offset]) {
			return "", errInvalidHistoryCursor
		}
		return i.Text[offset:], nil
	}
	first := sort.Search(len(i.ends), func(j int) bool { return i.ends[j].bytes > offset })
	start := offset - (i.ends[first].bytes - int64(len(i.chunks[first])))
	if !utf8.RuneStart(i.chunks[first][start]) {
		return "", errInvalidHistoryCursor
	}
	var text strings.Builder
	text.Grow(int(min(limit, i.TextBytes-offset)))
	for _, chunk := range i.chunks[first:] {
		chunk = chunk[start:]
		start = 0
		left := int(limit) - text.Len()
		if len(chunk) > left {
			for left > 0 && !utf8.RuneStart(chunk[left]) {
				left--
			}
			text.WriteString(chunk[:left])
			break
		}
		text.WriteString(chunk)
	}
	return text.String(), nil
}

func (p ConversationProjection) visible(run string, head int64) bool {
	at := p.hidden[run]
	return at == 0 || head < at
}

func (p *ConversationProjection) withdraw(seq int64, s *treeState, change contextChange) {
	if p.hidden == nil {
		p.hidden = make(map[string]int64)
		p.restored = make(map[string]bool)
		p.retiredTasks = make(map[string]bool)
	}
	// Ownership scans validate and replay state without retaining turn bodies.
	for id, starts := range s.ruleStarts {
		if len(starts) == 0 || starts[0].seq < change.AdmissionSeq || p.hidden[id] != 0 {
			continue
		}
		if change.Scope != "conversation" {
			p.restored[id] = true
		}
		if change.Scope != "code" {
			p.hidden[id] = seq
			for _, child := range starts[1:] {
				p.retiredTasks[child.taskID] = true
			}
		}
	}
}
