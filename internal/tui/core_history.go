package tui

import (
	"context"
	"errors"
	"maps"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const coreHistoryPages = 3

type coreHistoryDirection uint8

const (
	coreHistoryFirst coreHistoryDirection = iota
	coreHistoryOlder
	coreHistoryNewer
	coreHistoryRefresh
)

type coreHistoryToken struct {
	instance string
	view     coreRunView
	run      string
	head     int64
	id       uint64
	dir      coreHistoryDirection
	cursor   int64
}

type coreHistoryReply struct {
	token     coreHistoryToken
	page      localipc.RootHistoryPage
	processes map[string]*coreTurnProcess
	spans     map[int64]*coreTurnSpan
	err       error
}

type coreExpandState struct {
	expanded     bool
	rev          uint64
	processStart int64
}

type coreHistory struct {
	head           int64
	initial, ready bool
	older, newer   bool
	pages          []localipc.RootHistoryPage
	turnCursors    []int64 // before_start_seq of evicted newer pages, newest first
	processes      map[string]*coreTurnProcess
	spans          map[int64]*coreTurnSpan // first sequence to merged reply metadata
	pendingHead    int64                   // a live turn boundary to read once the viewport follows again
	waiting        coreHistoryToken
	requestAnchor  coreOutputAnchor
	cancel         context.CancelFunc
	notice         string
	expandRev      uint64
	expanded       map[coreBlockID]coreExpandState
	output         coreOutputSection
}

func (m *coreModel) supportsRootHistory() bool { return m.historyCapable || m.turnsCapable }

func (m *coreModel) stopHistoryQuery() {
	h := &m.history
	if h.cancel != nil {
		h.cancel()
		if !h.ready {
			h.initial = false
		}
		h.cancel, h.waiting = nil, coreHistoryToken{}
	}
	h.requestAnchor = coreOutputAnchor{}
}

func (m *coreModel) setHistoryHead(head int64) {
	m.stopHistoryQuery()
	m.history = coreHistory{head: head}
}

func (m *coreModel) requestInitialHistory() tea.Cmd {
	if head := m.history.pendingHead; head != 0 && m.history.notice == "" && (!m.history.ready || m.atOutputBottom()) {
		return m.requestHistory(coreHistoryRefresh, head)
	}
	if m.history.initial {
		return nil
	}
	return m.requestHistory(coreHistoryFirst, 0)
}

func (m *coreModel) requestHistory(dir coreHistoryDirection, cursor int64) tea.Cmd {
	h := &m.history
	if h.head == 0 && dir != coreHistoryRefresh || h.cancel != nil || m.stream == nil || !m.supportsRootHistory() {
		return nil
	}
	m.historyRequestID++
	client, stream := m.client, m.stream
	token := coreHistoryToken{
		instance: client.Negotiated().InstanceID, view: m.turnView(),
		run: m.target.RunID, head: h.head, id: m.historyRequestID, dir: dir, cursor: cursor,
	}
	if dir == coreHistoryRefresh {
		token.head = cursor
	}
	turns := m.turnsCapable
	l := m.ui()
	var before int64
	if turns && dir == coreHistoryOlder {
		before = cursor
	} else if turns && dir == coreHistoryNewer {
		before = h.turnCursors[len(h.turnCursors)-1]
	}
	params := localipc.RootHistoryParams{Workspace: m.cfg.Workspace, TreeID: token.view.TreeID, RunID: token.run, HeadSeq: token.head}
	switch dir {
	case coreHistoryOlder:
		params.BeforeSeq = &token.cursor
	case coreHistoryNewer:
		params.AfterSeq = &token.cursor
	}
	ctx, cancel := context.WithCancel(stream.ctx)
	h.initial, h.waiting, h.cancel = true, token, cancel
	// The request-time anchor is only used to choose an eviction end.
	h.requestAnchor = coreOutputAnchor{id: m.outputAnchor().id}
	return func() tea.Msg {
		// Put the subscription on the transport first. History is independent
		// of its replay and does not wait for any events or snapshot.
		select {
		case <-stream.subscribed:
		case <-ctx.Done():
			return coreHistoryReply{token: token, err: ctx.Err()}
		}
		if turns {
			reply := l.readCoreTurns(ctx, client, token, params.Workspace, before)
			// Turn pages can trigger detail and segment reads after installation.
			return coreStreamMsg{stream: stream, gen: stream.gen, turns: &reply}
		}
		result, err := client.RootHistory(ctx, params)
		return coreHistoryReply{token: token, page: result.RootHistory, err: err}
	}
}

func (m *coreModel) applyHistory(reply coreHistoryReply) {
	h, token := &m.history, reply.token
	if h.cancel == nil || h.waiting != token || token.view != m.turnView() || token.run != m.target.RunID ||
		token.dir != coreHistoryRefresh && token.head != h.head || token.instance != m.client.Negotiated().InstanceID {
		return
	}
	requested := h.requestAnchor
	h.cancel()
	h.cancel, h.waiting, h.requestAnchor = nil, coreHistoryToken{}, coreOutputAnchor{}
	page := reply.page
	if reply.err == nil && (!token.matches(page) || !m.turnsCapable && !h.acceptsTools(page, token.dir)) {
		reply.err = errors.New(m.ui().text("Core 返回了不匹配的根历史页", "Core returned a mismatched root history page"))
	}
	anchor := m.outputAnchor()
	if token.dir == coreHistoryRefresh {
		if h.ready && !m.atOutputBottom() {
			return // Keep the current fixed head until the user returns to the live edge.
		}
		if reply.err == nil && h.pendingHead == token.head {
			h.pendingHead = 0
		}
	}
	if reply.err != nil {
		h.notice = m.ui().text("读取根历史失败 · ", "Cannot load root history · ") + reply.err.Error()
		m.refreshOutputFrame()
		m.restoreOutputAnchor(anchor, false)
		return
	}
	follow := (token.dir == coreHistoryFirst || token.dir == coreHistoryRefresh) && m.atOutputBottom()
	if token.dir == coreHistoryRefresh {
		m.replaceTurnPrefix(reply)
		token.dir = coreHistoryFirst
	}
	h.notice = ""
	if page.NextBeforeSeq != 0 && len(h.pages) == coreHistoryPages &&
		h.evictsAnchor(token.dir, anchor) && !h.evictsAnchor(token.dir, requested) {
		// The user scrolled to the opposite end during the read. The new
		// page is now the farthest one. Keep the visible window intact.
		m.refreshOutputFrame()
		m.restoreOutputAnchor(anchor, false)
		return
	}
	switch token.dir {
	case coreHistoryFirst:
		h.ready, h.older = true, page.HasMore
		if len(m.output.blocks) > 0 && m.output.blocks[0].kind == "excerpt" {
			m.output.bytes -= len(m.output.blocks[0].text)
			m.output.blocks = deleteOutputBlocks(m.output.blocks, 0, 1)
			m.output.indexFrom(0)
		}
	case coreHistoryOlder:
		h.older = page.HasMore
	case coreHistoryNewer:
		if m.turnsCapable {
			h.turnCursors = h.turnCursors[:len(h.turnCursors)-1]
			page.HasMore = len(h.turnCursors) != 0
		}
		h.newer = page.HasMore
	}
	if page.NextBeforeSeq != 0 {
		if len(h.pages) == coreHistoryPages {
			// Clear the evicted page's original records before installing its
			// replacement. projectHistory releases the corresponding rows.
			if token.dir == coreHistoryOlder {
				if m.turnsCapable {
					evicted := h.pages[coreHistoryPages-1]
					var before int64
					if evicted.NextAfterSeq < h.head {
						before = evicted.NextAfterSeq + 1
					}
					h.turnCursors = append(h.turnCursors, before)
					h.dropTurnPage(evicted)
				}
				h.pages[coreHistoryPages-1] = localipc.RootHistoryPage{}
				h.pages = h.pages[:coreHistoryPages-1]
				h.newer = true
			} else {
				h.dropTurnPage(h.pages[0])
				h.pages[0] = localipc.RootHistoryPage{}
				h.pages = h.pages[1:]
				h.older = true
			}
		}
		if token.dir == coreHistoryOlder {
			h.pages = slices.Insert(h.pages, 0, page)
		} else {
			h.pages = append(h.pages, page)
		}
	}
	if token.dir == coreHistoryFirst {
		h.processes, h.spans = reply.processes, reply.spans
	} else {
		maps.Copy(h.processes, reply.processes)
		maps.Copy(h.spans, reply.spans)
	}
	m.projectHistory()
	m.syncOutputSeam()
	if m.panelMode == coreOutputPanel {
		m.outputKey("")
		m.output.reveal = false
	}
	m.refreshOutputFrame()
	m.restoreOutputAnchor(anchor, follow)
	tailLost := m.output.tailLost
	m.trimLiveOutput()
	if m.output.tailLost != tailLost {
		m.refreshOutputFrame()
		m.restoreOutputAnchor(anchor, follow)
	}
}

func (h *coreHistory) evictsAnchor(dir coreHistoryDirection, anchor coreOutputAnchor) bool {
	if anchor.id == (coreBlockID{}) {
		return false
	}
	switch dir {
	case coreHistoryOlder:
		return anchor.id.seq >= h.pages[len(h.pages)-1].NextBeforeSeq
	case coreHistoryNewer:
		return anchor.id.seq <= h.pages[0].NextAfterSeq
	default:
		return false
	}
}

func (t coreHistoryToken) matches(p localipc.RootHistoryPage) bool {
	if t.view.TreeID != p.TreeID || t.head != p.HeadSeq || t.run != p.RunID {
		return false
	}
	if p.NextBeforeSeq == 0 {
		return !p.HasMore
	}
	switch t.dir {
	case coreHistoryOlder:
		return p.NextAfterSeq == t.cursor-1
	case coreHistoryNewer:
		return p.NextBeforeSeq == t.cursor+1
	default:
		return t.run != "" || p.NextAfterSeq == t.head
	}
}

func (h *coreHistory) setExpanded(b *coreOutputBlock) {
	h.expandRev++
	state := coreExpandState{expanded: b.expanded, rev: h.expandRev}
	if b.process != nil {
		state.processStart = b.process.start
	}
	h.syncExpanded(b, state)
}

func (h *coreHistory) syncExpanded(b *coreOutputBlock, state coreExpandState) {
	if state.rev == 0 {
		return
	}
	if h.expanded == nil {
		h.expanded = make(map[coreBlockID]coreExpandState)
	}
	id := b.id
	if b.toolCallSeq != 0 {
		id.seq = b.toolCallSeq
	}
	h.expanded[id] = state
	for _, source := range b.sources {
		id.seq = source.seq
		h.expanded[id] = state
	}
}

func (m *coreModel) projectHistory() {
	h := &m.history
	type span struct {
		coreOutputBlock
		expandState coreExpandState
		parts       []localipc.RootHistoryRecord
	}
	var spans []span
	open := 0
	for _, page := range h.pages {
		for _, record := range page.Records {
			id := coreBlockID{localipc.RunParams{TreeID: page.TreeID, RunID: record.RunID}, record.Seq}
			body := record.Type == "delta" || record.Type == "thinking"
			if body && record.Text == "" {
				continue
			}
			if closesOutputSegment(record.Type) || m.turnsCapable && body {
				for i := open; i < len(spans); i++ {
					spans[i].sealed = true
				}
				open = len(spans)
			}
			if len(spans) != 0 {
				b := &spans[len(spans)-1]
				if body && b.kind == record.Type && b.id.RunID == record.RunID && !b.sealed {
					b.lastSeq = record.Seq
					if st := h.expanded[id]; st.rev > b.expandState.rev {
						b.expandState = st
						b.expanded = st.expanded
					}
					b.parts = append(b.parts, record)
					continue
				}
			}
			if record.Type == "assistant_end" {
				continue
			}
			text := record.Text
			switch {
			case hideToolText(record.Type, record.Tool):
				text = ""
			case record.Type == "run.finished":
				text = m.ui().taskStateName(record.State)
				if m.turnsCapable && record.Reason != "" {
					text += " · " + record.Reason
				} else if m.turnsCapable && record.Failure != nil {
					text += " · " + record.Failure.Code
				}
			}
			st := h.expanded[id]
			if record.ToolCallSeq != 0 {
				st = h.expanded[coreBlockID{id.RunParams, record.ToolCallSeq}]
			}
			b := span{
				coreOutputBlock: coreOutputBlock{
					lang: m.ui(), id: id, lastSeq: record.Seq, kind: record.Type, tool: record.Tool, toolCallSeq: record.ToolCallSeq, text: text,
					sealed: !body, expanded: st.expanded, candidate: rootCandidateText(record.Candidate, record.Seq),
				},
				expandState: st,
			}
			if body {
				b.text = ""
				b.parts = append(b.parts, record)
				if span := h.spans[record.Seq]; span != nil {
					b.lastSeq = span.last
				}
			}
			if process := h.processes[record.RunID]; process.matchesBlock(id) {
				b.process = process
				b.expanded = st.expanded && st.processStart == process.start
			}
			spans = append(spans, b)
		}
	}
	if !h.newer && m.output.seamSealed {
		end := len(spans)
		if end > open && m.joinsOutputSeam(&spans[end-1].coreOutputBlock) {
			end-- // This span is finalized together with its live continuation.
		}
		for i := open; i < end; i++ {
			spans[i].sealed = true
		}
	}
	// The same block can span adjacent pages. Reuse its rendered lines if
	// its source interval and closing boundary survived the page change.
	prior := make(map[coreBlockID]coreOutputBlock, len(h.output.blocks))
	for _, b := range h.output.blocks {
		prior[b.id] = b
	}
	blocks := make([]coreOutputBlock, 0, len(spans))
	for _, s := range spans {
		b := s.coreOutputBlock
		if old, ok := prior[b.id]; ok && old.lang == b.lang && old.lastSeq == b.lastSeq && old.sealed == b.sealed && old.process == b.process && old.toolCallSeq == b.toolCallSeq {
			old.expanded = b.expanded
			b = old
		} else {
			if len(s.parts) != 0 {
				b.stream = &coreTextStream{}
				for _, part := range s.parts {
					b.sources = append(b.sources, coreOutputSource{seq: part.Seq, start: len(b.stream.body)})
					b.stream.raw = append(b.stream.raw, part.Text...)
					b.stream.consume(&m.paintStats)
				}
			}
			b.layout(m.width, &m.paintStats)
		}
		if b.kind == "thinking" && s.expandState.rev > 0 {
			h.syncExpanded(&b, s.expandState)
		}
		blocks = append(blocks, b)
	}
	h.output.blocks = blocks
	h.output.hiddenLast = false
	h.output.indexFrom(0)
}

func (m *coreModel) matchingLiveBlock(b *coreOutputBlock) *coreOutputBlock {
	h, o := &m.history, &m.output
	first := o.firstLive()
	if b == nil || !h.ready || h.newer || o.tailLost || o.seamClosed || first == len(o.blocks) {
		return nil
	}
	next := &o.blocks[first]
	if next.kind != b.kind || next.id.RunParams != b.id.RunParams {
		return nil
	}
	return next
}

func (m *coreModel) joinsOutputSeam(b *coreOutputBlock) bool {
	next := m.matchingLiveBlock(b)
	if next == nil || b.sealed {
		return false
	}
	if !m.turnsCapable || b.lastSeq == next.id.seq-1 {
		return true
	}
	span := m.history.spans[b.id.seq]
	return span != nil && span.continued
}

// A page can end in the middle of the live segment. Share its complete rows
// and seed the live decoder and affected tail row from that boundary.
func (m *coreModel) syncOutputSeam() {
	h, o := &m.history, &m.output
	h.output.hiddenLast = false
	i := o.firstLive()
	if i == len(o.blocks) || o.blocks[i].stream == nil {
		return
	}
	b := &o.blocks[i]
	prefix := h.output.tail()
	if !m.joinsOutputSeam(prefix) {
		prefix = nil
	}
	h.output.hiddenLast = prefix != nil
	if b.prefix == prefix {
		return
	}
	unchanged := prefix != nil && b.prefix != nil && prefix.id == b.prefix.id && prefix.lastSeq == b.prefix.lastSeq
	b.prefix = prefix
	if prefix != nil && b.kind == "thinking" {
		b.expanded = b.expanded || prefix.expanded
		if b.expanded && !prefix.expanded {
			prefix.expanded = true
			h.setExpanded(prefix)
			h.output.indexFrom(len(h.output.blocks) - 1)
		}
	}
	if !unchanged {
		s := b.stream
		s.body, s.state, s.processed = nil, 0, 0
		b.prefixBytes, b.width = 0, 0
		if prefix != nil {
			s.state = prefix.stream.state
		}
		b.layout(m.width, &m.paintStats)
	}
	o.indexFrom(i)
}

func (m *coreModel) pageOutput(older bool) tea.Cmd {
	if m.motion.blockFrames != 0 || m.motion.pendingText != (coreBlockID{}) {
		m.motion.pendingText, m.motion.blockFrames = coreBlockID{}, 0
		m.viewport.invalidate()
	}
	h := &m.history
	if older {
		m.viewport.offset = max(0, m.viewport.offset-m.viewport.height)
		if m.shouldTrimLiveOutput() {
			anchor := m.outputAnchor()
			m.trimLiveOutput()
			m.refreshOutputFrame()
			m.restoreOutputAnchor(anchor, false)
		}
		if m.viewport.offset == 0 {
			if !h.ready {
				if h.pendingHead != 0 {
					return m.requestHistory(coreHistoryRefresh, h.pendingHead)
				}
				return m.requestHistory(coreHistoryFirst, 0)
			}
			if h.older {
				return m.requestHistory(coreHistoryOlder, h.pages[0].NextBeforeSeq)
			}
		}
	} else {
		m.viewport.offset = min(m.outputBottom(), m.viewport.offset+m.viewport.height)
		if m.viewport.offset == m.outputBottom() && h.newer {
			return m.requestHistory(coreHistoryNewer, h.pages[len(h.pages)-1].NextAfterSeq)
		}
		if h.pendingHead != 0 && m.atOutputBottom() {
			return m.requestHistory(coreHistoryRefresh, h.pendingHead)
		}
	}
	return nil
}
