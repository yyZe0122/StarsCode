package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func turnInputAllowed(h localipc.HelloAck) bool {
	return h.Supports(localipc.GroupCore)
}

func (l uiLanguage) readCoreTurns(ctx context.Context, client *coreclient.Client, token coreHistoryToken, workspace string, before int64) coreHistoryReply {
	p := localipc.RootTurnsParams{
		Workspace: workspace, TreeID: token.view.TreeID, RunID: token.run, HeadSeq: token.head,
		IncludeInput: turnInputAllowed(client.Negotiated()),
	}
	if before != 0 {
		p.BeforeStartSeq = &before
	}
	result, err := client.RootTurns(ctx, p)
	if err != nil {
		return coreHistoryReply{token: token, err: err}
	}
	page := result.RootTurns
	reply := coreHistoryReply{
		token:     token,
		page:      localipc.RootHistoryPage{TreeID: page.TreeID, RunID: page.RunID, HeadSeq: page.HeadSeq, HasMore: page.HasMore},
		processes: make(map[string]*coreTurnProcess),
		spans:     make(map[int64]*coreTurnSpan),
	}
	if len(page.Turns) == 0 {
		return reply
	}
	// The viewport uses inclusive display bounds for anchors and eviction.
	// Only the first real start is ever sent back as a pagination cursor.
	reply.page.NextBeforeSeq, reply.page.NextAfterSeq = page.Turns[0].StartSeq, page.HeadSeq
	if before != 0 {
		reply.page.NextAfterSeq = before - 1
	}
	for _, turn := range page.Turns {
		if turn.BodyPending {
			items, _, err := readTurnSection(ctx, client, localipc.RootTurnItemsParams{
				Workspace: workspace, TreeID: p.TreeID, HeadSeq: p.HeadSeq, RunID: turn.RunID,
				Section: "body", IncludeInput: p.IncludeInput,
			}, turn.StartSeq, turn.BodyCount)
			if err != nil {
				return coreHistoryReply{token: token, err: err}
			}
			if err := turn.FillBody(items, p.HeadSeq); err != nil {
				return coreHistoryReply{token: token, err: err}
			}
		}
		reply.appendTurnDisplay(turn, l)
	}
	return reply
}

// Share the renderer and its scroll anchors with the event-history fallback.
// The turn boundary is never split or truncated to the physical page size.
func (reply *coreHistoryReply) appendTurnDisplay(t localipc.ConversationTurn, l uiLanguage) {
	if t.Process.ItemCount > 0 {
		reply.processes[t.RunID] = &coreTurnProcess{
			tree: reply.page.TreeID, start: t.StartSeq, head: reply.page.HeadSeq, end: t.EndSeq, summary: t.Process,
		}
	}
	rows := reply.page.Records
	start := localipc.RootHistoryRecord{RunID: t.RunID, Seq: t.StartSeq, At: t.StartedAt, Type: "run.started"}
	if t.Source == "workflow_followup" {
		start.Text = l.text("工作流续轮", "Workflow follow-up")
	} else if t.Input != nil {
		start.Text = l.turnInputText(t.Input)
	}
	finish := localipc.RootHistoryRecord{
		RunID: t.RunID, Seq: t.EndSeq, At: t.EndedAt, Type: "run.finished", State: t.State, Reason: t.Reason, Failure: t.Failure,
	}
	first := len(rows)
	rows = append(rows, start)
	for i := range t.BodyCount {
		var item localipc.TurnItem
		if len(t.Reply) > 0 && t.Reply[0].ItemIndex == int64(i) {
			item, t.Reply = t.Reply[0], t.Reply[1:]
		} else {
			item, t.Notices = t.Notices[0], t.Notices[1:]
		}
		row := localipc.RootHistoryRecord{RunID: t.RunID, Seq: item.FirstSeq, At: item.At, Type: item.Type, Text: item.Text}
		switch item.Type {
		case "delta":
			// Event-history rows have only one sequence. Preserve the full
			// interval of a merged turn item alongside its display anchor.
			reply.spans[item.FirstSeq] = &coreTurnSpan{start: t.StartSeq, last: item.LastSeq, count: t.BodyCount}
		case "candidate":
			if item.FirstSeq == t.StartSeq {
				rows[first].Candidate = item.Candidate
				continue
			}
			if item.FirstSeq == t.EndSeq {
				finish.Candidate = item.Candidate
				continue
			}
			row.Type, row.Candidate = localipc.CandidateSwitched, item.Candidate
		case localipc.SteerApplied:
			row.Text = l.text("已应用引导", "Steering applied")
			if item.Input != nil {
				row.Text += "\n" + l.turnInputText(item.Input)
			}
		}
		rows = append(rows, row)
	}
	if t.EndSeq != 0 {
		rows = append(rows, finish)
	}
	reply.page.Records = rows
}

func (l uiLanguage) turnInputText(input *localipc.HistoryInput) string {
	switch input.State {
	case "withheld":
		return l.text("用户输入已隐藏", "User input hidden")
	case "unrecorded":
		return l.text("用户输入未记录", "User input not recorded")
	}
	if input.Text == "" {
		return fmt.Sprintf(l.text("用户输入 · %d 字节，未内联", "User input · %d bytes, not inlined"), input.Bytes)
	}
	return l.text("用户\n", "User\n") + input.Text
}

var errTurnSection = errors.New("Core 返回的轮次分片与原轮次不匹配")

// Validate the seams between individually checked frames. A partial item
// retains its original identity, timestamp, tool and issue flags. Only
// still-open calls can continue past the fixed head.
func readTurnSection(ctx context.Context, client *coreclient.Client, p localipc.RootTurnItemsParams, start int64, count int) ([]localipc.TurnItem, map[int64]coreToolCall, error) {
	var items []localipc.TurnItem
	var text strings.Builder
	calls := coreToolCalls{after: start}
	for {
		result, err := client.RootTurnItems(ctx, p)
		if err != nil {
			return nil, nil, err
		}
		page := result.RootTurnItems
		if page.StartSeq != start {
			return nil, nil, errTurnSection
		}
		for _, item := range page.Items {
			if item.Offset == 0 {
				if item.ItemIndex != int64(len(items)) || len(items) >= count ||
					len(items) > 0 && items[len(items)-1].LastSeq >= item.FirstSeq {
					return nil, nil, errTurnSection
				}
				if !calls.accept(item.ToolCallSeq, item.Type, item.Tool, p.TreeID, start) {
					return nil, nil, errTurnSection
				}
				items = append(items, item)
			} else {
				if len(items) == 0 || int64(text.Len()) != item.Offset {
					return nil, nil, errTurnSection
				}
				prior := items[len(items)-1]
				if item.ItemIndex != prior.ItemIndex || item.Type != prior.Type || item.FirstSeq != prior.FirstSeq ||
					item.LastSeq != prior.LastSeq || item.At != prior.At || item.TextBytes != prior.TextBytes ||
					item.Tool != prior.Tool || item.ToolCallSeq != prior.ToolCallSeq || !slices.Equal(item.Issues, prior.Issues) {
					return nil, nil, errTurnSection
				}
			}
			if item.Offset != 0 || int64(len(item.Text)) < item.TextBytes {
				text.WriteString(item.Text)
				if int64(text.Len()) == item.TextBytes {
					items[len(items)-1].Text = text.String()
					text.Reset()
				}
			}
		}
		if page.EOF {
			if len(items) != count || text.Len() != 0 {
				return nil, nil, errTurnSection
			}
			return items, calls.seen, nil
		}
		p.ItemIndex, p.Offset = page.Next.ItemIndex, page.Next.Offset
	}
}

func (h *coreHistory) dropTurnPage(page localipc.RootHistoryPage) {
	for _, record := range page.Records {
		delete(h.spans, record.Seq)
		if record.Type == "run.started" {
			delete(h.processes, record.RunID)
		}
	}
}

type coreTurnSpan struct {
	start, last int64
	count       int
	checking    *coreStream
	continued   bool
}

type coreTurnBoundaryReply struct {
	span      *coreTurnSpan
	first     coreBlockID
	continued bool
	err       error
}

// A gap on either side of H can hide a child event or a root separator.
// Compare the visible body count at the first live delta, without importing
// any text, moving the history head or acknowledging a subscription event.
func (m *coreModel) requestTurnBoundary() tea.Cmd {
	b := m.history.output.tail()
	next := m.matchingLiveBlock(b)
	if next == nil || next.kind != "delta" || b.lastSeq == next.id.seq-1 {
		return nil
	}
	span := m.history.spans[b.id.seq]
	if span == nil || span.continued || span.checking == m.stream {
		return nil
	}
	stream, client, first := m.stream, m.client, next.id
	span.checking = stream
	params := localipc.RootTurnsParams{
		Workspace: m.cfg.Workspace, TreeID: first.TreeID, RunID: first.RunID, HeadSeq: first.seq,
	}
	return func() tea.Msg {
		result, err := client.RootTurns(stream.ctx, params)
		reply := coreTurnBoundaryReply{span: span, first: first, err: err}
		if err == nil {
			turn := result.RootTurns.Turns[0]
			if turn.StartSeq != span.start || turn.BodyCount < span.count {
				reply.err = errTurnSection
			} else {
				reply.continued = turn.BodyCount == span.count
			}
		}
		return coreStreamMsg{stream: stream, gen: stream.gen, boundary: &reply}
	}
}

func (m *coreModel) applyTurnBoundary(reply coreTurnBoundaryReply) {
	b := m.history.output.tail()
	next := m.matchingLiveBlock(b)
	if next == nil || next.id != reply.first || m.history.spans[b.id.seq] != reply.span || reply.span.checking != m.stream {
		return
	}
	anchor, follow := m.outputAnchor(), m.atOutputBottom()
	reply.span.checking = nil
	reply.span.continued = reply.continued
	if !reply.continued {
		m.output.seamClosed, m.output.seamSealed = true, true
		if reply.err != nil {
			m.history.notice = m.ui().text("无法核实实时输出的分段，请重新打开会话", "Cannot verify live output boundaries. Reopen the session.")
		}
	}
	// assistant_end may have sealed both halves while the query was in flight.
	m.projectHistory()
	m.syncOutputSeam()
	m.refreshOutputFrame()
	m.restoreOutputAnchor(anchor, follow)
}

// A live start or finish gives the following viewport a fresh committed head.
// Keep the subscription and all output received after that boundary intact.
func (m *coreModel) replaceTurnPrefix(reply coreHistoryReply) {
	h, o := &m.history, &m.output
	// Only a completed turn is immutable across heads. Keep its object
	// identity so an in-flight detail read still belongs to this window.
	for run, next := range reply.processes {
		old := h.processes[run]
		if old != nil && old.tree == next.tree && old.start == next.start && old.end != 0 && old.end == next.end {
			reply.processes[run] = old
		}
	}
	// Keep a selected process item or an explicitly expanded live call in
	// view. Merely receiving a live event must not trigger a detail read.
	if p := reply.processes[o.focus.RunID]; m.panelMode == coreOutputPanel && p != nil && p.end != 0 && p != h.processes[o.focus.RunID] {
		for _, section := range m.outputSections() {
			if section == nil {
				continue
			}
			for _, b := range section.positionedBlocks {
				if b.id == o.focus && b.toolCallSeq != 0 && (section == &h.output || b.expanded) {
					p.resumeSeq, o.focus.seq = b.id.seq, p.end
					h.setExpanded(&coreOutputBlock{id: o.focus, expanded: true, process: p})
					break
				}
			}
		}
	}
	head := reply.token.head
	h.head, h.pages, h.turnCursors = head, nil, nil
	h.output, h.newer = coreOutputSection{}, false
	i := 0
	for i < len(o.blocks) && o.blocks[i].lastSeq <= head {
		b := &o.blocks[i]
		o.bytes -= len(b.text) + len(b.tool) + len(b.candidate)
		if b.stream != nil {
			o.bytes -= len(b.stream.raw) + b.stream.keptBytes
		}
		i++
	}
	o.blocks = deleteOutputBlocks(o.blocks, 0, i)
	o.indexFrom(0)
	o.seamClosed, o.seamSealed = true, false
	if len(o.blocks) == 0 {
		o.tailLost = false
	}
}
