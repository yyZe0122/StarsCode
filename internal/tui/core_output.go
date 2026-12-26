package tui

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"charm.land/glamour/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreBlockID struct {
	localipc.RunParams
	seq int64
}

type coreOutputSource struct {
	seq   int64
	start int
}

type coreOutputBlock struct {
	lang             uiLanguage
	id               coreBlockID
	lastSeq          int64
	toolCallSeq      int64
	kind, tool, text string
	toolNote         string
	candidate        string // plain text, separate from assistant content
	process          *coreTurnProcess
	sealed, expanded bool
	dirty            bool
	truncated        bool
	stream           *coreTextStream
	lines            []string
	lineStarts       []int
	sources          []coreOutputSource
	width, end       int
	first            int // first nonblank thinking row
	prefix           *coreOutputBlock
	prefixLines      int // complete history rows borrowed by the live block
	prefixBytes      int // bytes of the history tail row in the live body buffer
}

// Each block's end includes a separating blank row. The index lets the view
// seek directly to a scroll offset even when one reply has thousands of rows.
type coreOutputSection struct {
	blocks     []coreOutputBlock
	hiddenLast bool
}

func (s *coreOutputSection) tail() *coreOutputBlock {
	if len(s.blocks) == 0 {
		return nil
	}
	return &s.blocks[len(s.blocks)-1]
}

func (s *coreOutputSection) rows() int {
	blocks := s.visibleBlocks()
	if len(blocks) != 0 {
		return max(0, blocks[len(blocks)-1].end-1)
	}
	return 0
}

func (s *coreOutputSection) visibleBlocks() []coreOutputBlock {
	if s.hiddenLast {
		return s.blocks[:len(s.blocks)-1]
	}
	return s.blocks
}

func (s *coreOutputSection) indexFrom(index int) {
	end := 0
	if index > 0 {
		end = s.blocks[index-1].end
	}
	for i := index; i < len(s.blocks); i++ {
		b := &s.blocks[i]
		if rows := b.rows(); rows > 0 {
			end += rows + 1
		}
		b.end = end
	}
}

func (s *coreOutputSection) blockAt(row int) (*coreOutputBlock, int) {
	blocks := s.visibleBlocks()
	i := sort.Search(len(blocks), func(i int) bool { return blocks[i].end > row })
	b := &blocks[i]
	within := row - (b.end - b.rows() - 1)
	if b.process != nil && b.expanded && within > 0 && within <= b.process.details.rows() {
		return b.process.details.blockAt(within - 1)
	}
	return b, within
}

// A process sits between its disclosure and the run metadata. Use the same
// row offsets for keyboard navigation and viewport anchors.
func (s *coreOutputSection) positionedBlocks(yield func(int, *coreOutputBlock) bool) {
	for i := range s.visibleBlocks() {
		b := &s.blocks[i]
		at := b.end - b.rows() - 1
		if !yield(at, b) {
			return
		}
		if b.process != nil && b.expanded {
			for j := range b.process.details.blocks {
				item := &b.process.details.blocks[j]
				if !yield(at+item.end-item.rows(), item) {
					return
				}
			}
		}
	}
}

type coreOutput struct {
	coreOutputSection
	calls coreToolCalls
	// Older peers can only restore a known pinned run from its local projection.
	reply   strings.Builder
	preview string
	ended   bool
	focus   coreBlockID
	reveal  bool
	tick    *time.Timer

	bytes      int
	tailLost   bool
	seamClosed bool // a boundary separates the history from the first live block
	seamSealed bool // a boundary has finalized the open history segment
}

func (o *coreOutput) firstLive() int {
	if len(o.blocks) != 0 && o.blocks[0].kind == "excerpt" {
		return 1
	}
	return 0
}

func (m *coreModel) resetOutput() {
	m.stopPaint()
	m.output = coreOutput{calls: coreToolCalls{after: m.root.HeadSeq}}
	m.addReplyExcerpt()
}

func (m *coreModel) addReplyExcerpt() {
	o := &m.output
	reply := m.root.RootReply
	if !m.supportsRootHistory() {
		o.reply.Reset()
		o.reply.WriteString(reply.Text)
	}
	if reply.Text != "" || reply.Truncated {
		// The excerpt has a head but carries no original block boundaries.
		b := coreOutputBlock{
			id: coreBlockID{m.turnView().RunParams, m.root.HeadSeq}, lastSeq: m.root.HeadSeq,
			lang: m.ui(), kind: "excerpt", text: reply.Text, sealed: true, truncated: reply.Truncated,
		}
		b.layout(m.width, &m.paintStats)
		o.bytes += len(b.text)
		o.blocks = slices.Insert(o.blocks, 0, b)
		o.indexFrom(0)
	}
}

func (m *coreModel) addOutput(seq int64, kind, tool, text string, sealed bool) *coreOutputBlock {
	return m.addBlock(seq, coreOutputBlock{kind: kind, tool: tool, text: text, sealed: sealed})
}

func (m *coreModel) addBlock(seq int64, b coreOutputBlock) *coreOutputBlock {
	o := &m.output
	streaming := b.kind == "delta" || b.kind == "thinking"
	switch b.kind {
	case "run.started":
		m.sealOutput()
	case "tool_start", "tool_progress", "tool_end", driver.ModelFallback, localipc.CandidateSwitched:
		// Keep the dirty blocks contiguous when inserting a non-streaming row.
		if tail := o.tail(); tail != nil && tail.dirty {
			m.paintTail()
		}
	}
	b.lang = m.ui()
	b.id, b.lastSeq = coreBlockID{m.turnView().RunParams, seq}, seq
	if streaming {
		b.stream = &coreTextStream{}
	} else {
		b.layout(m.width, &m.paintStats)
	}
	o.bytes += len(b.text) + len(b.tool) + len(b.candidate)
	o.blocks = append(o.blocks, b)
	o.indexFrom(len(o.blocks) - 1)
	if m.panelMode == coreOutputPanel && o.focus == (coreBlockID{}) && o.tail().foldable() {
		o.focus = o.tail().id
	}
	return o.tail()
}

func (o *coreOutput) sealTail(width int, stats *corePaintStats) {
	if start := sealOutputBlocks(o.blocks, width, stats); start != len(o.blocks) {
		o.indexFrom(start)
	}
}

func closesOutputSegment(kind string) bool {
	return kind == "assistant_end" || kind == "run.started" || kind == "run.finished"
}

func sealOutputBlocks(blocks []coreOutputBlock, width int, stats *corePaintStats) int {
	start := len(blocks)
	for i := len(blocks) - 1; i >= 0; i-- {
		b := &blocks[i]
		if closesOutputSegment(b.kind) || b.stream != nil && b.sealed {
			break
		}
		if b.stream != nil {
			start = i
		}
	}
	for i := start; i < len(blocks); i++ {
		b := &blocks[i]
		if b.stream == nil {
			continue
		}
		b.sealed = true
		if b.kind == "delta" {
			b.width = 0
		}
		b.paint(width, stats)
	}
	return start
}

func (m *coreModel) projectRootOutput(seq int64, event driver.Event) bool {
	o := &m.output
	b := o.tail()
	history := m.supportsRootHistory()
	switch event.Type {
	case "usage", driver.EventContextUsage:
		m.usage.observe(event)
	case driver.EventMessagePreview:
		if m.root.State != "running" || event.TaskID != "" || m.root.Selection.Driver != "codex" || m.tasks.cancelled[m.root.TreeID] {
			return false
		}
		if event.Text == "" {
			o.preview = ""
		} else {
			text := []rune(o.preview + event.Text)
			o.preview = string(text[max(0, len(text)-256):])
		}
		return true
	case "delta", "thinking":
		if event.Text == "" {
			return false
		}
		if b == nil || b.kind != event.Type || b.sealed {
			b = m.addOutput(seq, event.Type, "", "", false)
		}
		b.lastSeq = seq
		b.dirty = true
		b.stream.raw = append(b.stream.raw, event.Text...)
		o.bytes += len(event.Text)
		if !history && event.Type == "delta" {
			if o.ended && o.reply.Len() != 0 {
				o.reply.WriteString("\n\n")
			}
			o.reply.WriteString(event.Text)
			m.root.RootReply.Text = o.reply.String()
		}
		if event.Type == "delta" {
			o.ended = false
		}
		return true
	case "assistant_end":
		m.sealOutput()
		o.ended = true
	case driver.ModelFallback:
		if event.IsModelFallback() {
			m.addOutput(seq, event.Type, "", event.Text, true)
		}
	case "tool_start", "tool_progress", "tool_end":
		if hideToolText(event.Type, event.Tool) {
			event.Text = ""
		}
		block := coreOutputBlock{kind: event.Type, tool: event.Tool, text: event.Text, toolCallSeq: event.ToolCallSeq, sealed: true}
		if event.ToolCallSeq != 0 {
			block.expanded = m.history.expanded[coreBlockID{m.turnView().RunParams, event.ToolCallSeq}].expanded
		}
		m.addBlock(seq, block)
	}
	return false
}

func (m *coreModel) sealOutput() {
	m.motion.pendingText, m.motion.blockFrames = coreBlockID{}, 0
	o := &m.output
	anchor, follow := m.outputAnchor(), m.atOutputBottom()
	if m.shouldTrimLiveOutput() {
		m.paintTail()
		m.trimLiveOutput()
	}
	if o.firstLive() == len(o.blocks) {
		o.seamClosed = true
	}
	o.seamSealed = true
	m.syncOutputSeam()
	o.sealTail(m.width, &m.paintStats)
	if !m.history.newer {
		h := &m.history.output
		blocks := h.visibleBlocks()
		if start := sealOutputBlocks(blocks, m.width, &m.paintStats); start != len(blocks) {
			h.indexFrom(start)
		}
	}
	if !follow {
		m.restoreOutputAnchor(anchor, false)
	}
}

func (b *coreOutputBlock) foldable() bool {
	return b.process != nil || b.kind == "thinking" || b.toolCallSeq != 0 || b.kind == "tool_start" || b.kind == "tool_end"
}

func (b *coreOutputBlock) lineCount() int { return b.prefixLines + len(b.lines) }

func (b *coreOutputBlock) line(i int) string {
	if i < b.prefixLines {
		return b.prefix.lines[i]
	}
	return b.lines[i-b.prefixLines]
}

func (b *coreOutputBlock) rows() int {
	if b.process != nil {
		rows := b.lineCount() + 1
		if b.expanded {
			rows += len(b.process.lines) + b.process.details.rows()
		}
		return rows
	}
	if b.foldable() && !b.expanded {
		if b.width != 0 {
			return 1
		}
		return 0
	}
	if b.kind == "thinking" {
		return 1 + b.lineCount()
	}
	return b.lineCount()
}

func (b *coreOutputBlock) row(i, width int, focused bool) string {
	if i < 0 || i >= b.rows() {
		return ""
	}
	if b.foldable() && i == 0 {
		label := b.label()
		if b.kind == "thinking" && !b.expanded && b.first < b.lineCount() {
			label = appendOutputLabel(label, b.line(b.first))
		}
		mark := "▸ "
		if b.expanded {
			mark = "▾ "
		}
		if focused {
			mark = "› " + mark
		}
		return ansi.Truncate(mark+label, width, "…")
	}
	if b.process != nil {
		i--
		if b.expanded {
			if i < len(b.process.lines) {
				return b.process.lines[i]
			}
			i -= len(b.process.lines) + b.process.details.rows()
		}
	} else if b.kind == "thinking" {
		i-- // The first row is the disclosure label.
	}
	return b.line(i)
}

func (b *coreOutputBlock) label() string {
	if b.process != nil {
		return b.process.label(b.lang)
	}
	switch b.kind {
	case "thinking":
		return b.lang.text("思考", "Reasoning")
	case "tool_start", "tool_progress", "tool_end":
		label := b.lang.toolEventLabel(b.kind, b.tool, b.toolCallSeq, b.id.seq)
		if b.kind == "tool_end" && b.text == "" && (b.tool == "mcp__starscode__task" || b.tool == "mcp__starscode__task_batch" || b.tool == "task_batch") {
			label += b.lang.text(" · 未附分派明细", " · No delegation details")
		}
		return label + b.toolNote
	default:
		return ""
	}
}

func recallTool(name string) bool {
	return name == "recall_context" || name == "mcp__starscode__recall_context" ||
		name == "task_notebook" || name == "mcp__starscode__task_notebook"
}

func hideToolText(kind, name string) bool {
	return kind == "tool_start" || name == "ask_user" || recallTool(name)
}

func toolEventLabel(kind, name string, call, seq int64) string {
	return uiLanguage(false).toolEventLabel(kind, name, call, seq)
}

func (l uiLanguage) toolEventLabel(kind, name string, call, seq int64) string {
	label := l.text("工具调用 · 关联不确定", "Tool call · Uncertain link")
	if call > 0 {
		label = fmt.Sprintf(l.text("工具调用 #%d", "Tool call #%d"), call)
	}
	switch kind {
	case "tool_start":
		label += l.text(" · 开始", " · Start")
	case "tool_progress":
		label += l.text(" · 进度", " · Progress")
	case "tool_end":
		label += l.text(" · 结果", " · Result")
		if recallTool(name) {
			label += l.text(" · 内容已隐藏", " · Content hidden")
		}
	}
	return appendOutputLabel(label, l.outputToolName(name)) + fmt.Sprintf(l.text(" · 事件 #%d", " · Event #%d"), seq)
}

func (l uiLanguage) outputToolName(name string) string {
	switch name {
	case "task", "mcp__starscode__task":
		return l.text("分派子任务 (task)", "Delegate task (task)")
	case "task_batch", "mcp__starscode__task_batch":
		return l.text("批量分派子任务 (task_batch)", "Delegate tasks (task_batch)")
	}
	if strings.TrimSpace(cleanCoreText(name)) == "" {
		return l.text("工具（名称未记录）", "Tool (name unavailable)")
	}
	return name
}

func (b *coreOutputBlock) layout(width int, stats *corePaintStats) {
	if b.width == width {
		return
	}
	b.width = width
	if b.stream != nil {
		s := b.stream
		s.consume(stats)
		b.lineStarts = nil
		b.prefixLines, b.first = 0, 0
		if b.kind == "delta" && b.sealed {
			var body string
			if b.prefix == nil {
				body = string(s.body)
			} else {
				var combined strings.Builder
				combined.Grow(len(b.prefix.stream.body) + len(s.body) - b.prefixBytes)
				combined.Write(b.prefix.stream.body)
				combined.Write(s.body[b.prefixBytes:])
				body = combined.String()
			}
			markdown := terminalMarkdown{width: max(10, width)}
			stats.markdown++
			b.lines = coreWrappedLines(cleanCoreText(markdown.render(body)), width)
			if len(b.historySources()) != 0 {
				b.lineStarts = markdownSourceStarts(body, b.lines)
			}
		} else {
			if p := b.prefix; p != nil && len(p.lines) != 0 {
				b.prefixLines, b.first = len(p.lines)-1, p.first
				tail := p.stream.body[p.lineStarts[b.prefixLines]:]
				if len(tail) != 0 || b.prefixBytes != 0 {
					s.body = slices.Concat(tail, s.body[b.prefixBytes:])
					stats.copiedBytes += len(s.body)
				}
				b.prefixBytes = len(tail)
			}
			b.lines = nil
			b.wrapMore(width, stats)
		}
		return
	}
	body := cleanCoreText(b.text)
	if b.process != nil {
		b.process.layout(width, stats, b.lang)
	}
	switch b.kind {
	case driver.ModelFallback:
		switch b.text {
		case "session":
			body = b.lang.text("Claude Code 会话发生过模型回退。StarsCode 保留原模型选择。", "Claude Code fell back to another model. StarsCode kept the selected model.")
		case "local":
			body = b.lang.text("Claude Code 局部回复发生过模型回退。StarsCode 保留原模型选择。", "Claude Code used a fallback for part of this reply. StarsCode kept the selected model.")
		default:
			b.lines = nil
			return
		}
	case "excerpt":
		body = b.lang.text("历史节选\n", "History excerpt\n") + body
		if b.truncated {
			body += b.lang.text("\n… 根回复节选已截断 …", "\n… Root reply excerpt truncated …")
		}
	case "tool_progress":
		if b.toolCallSeq == 0 {
			body = strings.TrimSpace(body)
			b.lines = []string{ansi.Truncate(appendOutputLabel(b.label(), body[strings.LastIndexByte(body, '\n')+1:]), width, "…")}
			return
		}
		fallthrough
	case "tool_start", "tool_end":
		// The disclosure label is drawn independently of the cached body.
		b.lines = []string{""}
		if body != "" {
			b.lines = append(b.lines, coreWrappedLines(body, width)...)
		}
		return
	case "run.started":
		if body != "" {
			body = "\n" + body
		}
		body = b.lang.text("轮次 ID ", "Turn ID ") + b.id.RunID + body
	case "run.finished":
		body = b.lang.text("轮次 · ", "Turn · ") + body
	}
	if b.candidate != "" {
		if body != "" {
			body += "\n"
		}
		body += b.candidate
	}
	b.lines = coreWrappedLines(body, width)
}

func coreWrappedLines(text string, width int) []string {
	return strings.Split(ansi.Hardwrap(strings.ReplaceAll(text, "\t", "    "), width, true), "\n")
}

type terminalMarkdown struct {
	width    int
	renderer *glamour.TermRenderer
}

func (m *terminalMarkdown) render(text string) string {
	if m.renderer == nil {
		m.renderer, _ = glamour.NewTermRenderer(glamour.WithStandardStyle("notty"), glamour.WithWordWrap(m.width))
	}
	if m.renderer != nil {
		if rendered, err := m.renderer.Render(text); err == nil {
			return strings.TrimSpace(rendered)
		}
	}
	return ansi.Wrap(text, m.width, "")
}

func cleanText(text string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 && r != '\n' && r != '\t' || r == 127 {
			return -1
		}
		return r
	}, ansi.Strip(text))
}

func cleanCoreText(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, cleanText(text))
}

func appendOutputLabel(label, detail string) string {
	if detail = strings.Join(strings.Fields(cleanCoreText(detail)), " "); detail != "" {
		return label + " · " + detail
	}
	return label
}

func (m *coreModel) outputSections() [2]*coreOutputSection {
	if m.history.newer {
		return [2]*coreOutputSection{&m.history.output}
	}
	return [2]*coreOutputSection{&m.history.output, &m.output.coreOutputSection}
}

func (m *coreModel) outputKey(pressed string) bool {
	type target struct {
		section *coreOutputSection
		block   *coreOutputBlock
	}
	focus := m.output.focus
	if m.history.output.hiddenLast && focus == m.history.output.tail().id {
		focus = m.output.blocks[m.output.firstLive()].id
	}
	var candidates []target
	i := -1
	for _, s := range m.outputSections() {
		if s == nil {
			continue
		}
		for _, b := range s.positionedBlocks {
			if b.foldable() && b.rows() != 0 {
				if b.id == focus {
					i = len(candidates)
				}
				candidates = append(candidates, target{s, b})
			}
		}
	}
	if i < 0 {
		if len(candidates) == 0 {
			m.output.focus = coreBlockID{}
			return false
		}
		i = len(candidates) - 1
	}
	switch pressed {
	case "up":
		i = max(0, i-1)
	case "down":
		i = min(len(candidates)-1, i+1)
	}
	s, b := candidates[i].section, candidates[i].block
	m.output.focus, m.output.reveal = b.id, true
	if pressed != "enter" {
		return true
	}
	if b.toolCallSeq != 0 {
		m.toggleToolCall(b)
		return true
	}
	b.expanded = !b.expanded
	if s == &m.history.output {
		m.history.setExpanded(b)
	} else if b.prefix != nil {
		h := &m.history.output
		b.prefix.expanded = b.expanded
		m.history.setExpanded(b.prefix)
		h.indexFrom(len(h.blocks) - 1)
	}
	s.indexFrom(0)
	return true
}

// Keep each event at its own scroll anchor. A disclosure belongs to the
// start sequence, including pieces on other pages or across the live seam.
func (m *coreModel) toggleToolCall(focus *coreOutputBlock) {
	expanded := !focus.expanded
	toggle := func(section *coreOutputSection) {
		for i := range section.blocks {
			b := &section.blocks[i]
			if b.id.RunParams == focus.id.RunParams && b.toolCallSeq == focus.toolCallSeq {
				b.expanded = expanded
			}
		}
		section.indexFrom(0)
	}
	// A live event can be toggled while the loaded prefix is folded.
	if p := m.history.processes[focus.id.RunID]; p != nil {
		toggle(&p.details)
	}
	toggle(&m.history.output)
	toggle(&m.output.coreOutputSection)
	m.history.setExpanded(focus)
}
