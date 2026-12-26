package tui

import (
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreTurnProcess struct {
	tree        string
	start, head int64
	end         int64
	summary     localipc.TurnProcessSummary
	loading     *coreStream
	details     coreOutputSection
	resumeSeq   int64
	problem     string
	lines       []string
}

type coreProcessReply struct {
	stream  *coreStream
	process *coreTurnProcess
	run     string
	blocks  []coreOutputBlock
	open    map[int64]coreToolCall
	err     error
}

// While running the process is attached to the start row. Once complete
// it has a distinct disclosure on the finish row of the same turn.
func (p *coreTurnProcess) matchesBlock(id coreBlockID) bool {
	return p != nil && p.tree == id.TreeID && max(p.start, p.end) == id.seq
}

func (l uiLanguage) processIssueLabel(kind string) string {
	switch kind {
	case "failed":
		return l.text("失败", "Failed")
	case "error":
		return l.text("异常", "Error")
	case "truncated":
		return l.text("已截断", "Truncated")
	case "unknown":
		return l.text("结果未知", "Unknown")
	}
	return ""
}

func (p *coreTurnProcess) label(l uiLanguage) string {
	label := l.text("执行过程", "Execution details")
	if p.end == 0 {
		label = l.text("执行中", "Running")
	}
	s := p.summary
	// Keep warnings ahead of routine counts on narrow terminals.
	for _, issue := range s.Issues {
		label += fmt.Sprintf(" · %s %d", l.processIssueLabel(issue.Kind), issue.Count)
		if issue.Kind == "failed" {
			label += fmt.Sprintf(l.text("（首条事件 #%d）", " (first event #%d)"), issue.FirstSeq)
		}
	}
	if s.ThinkingBlocks != 0 {
		label += fmt.Sprintf(l.text(" · 思考 %d", " · Reasoning %d"), s.ThinkingBlocks)
	}
	if s.ToolCalls+s.ToolProgress+s.ToolResults != 0 {
		label += fmt.Sprintf(l.text(" · 工具调用 %d · 进度 %d · 结果 %d", " · Calls %d · Progress %d · Results %d"), s.ToolCalls, s.ToolProgress, s.ToolResults)
	}
	return label
}

func (p *coreTurnProcess) layout(width int, stats *corePaintStats, l uiLanguage) {
	switch {
	case len(p.details.blocks) != 0:
		p.lines = nil
		for i := range p.details.blocks {
			p.details.blocks[i].layout(width, stats)
		}
		p.details.indexFrom(0)
	case p.problem != "":
		p.lines = coreWrappedLines(cleanCoreText(p.problem), width)
	default:
		p.lines = []string{l.text("正在读取执行过程…", "Loading execution details…")}
	}
}

func (m *coreModel) requestProcess() tea.Cmd {
	return m.requestProcessFor(m.output.focus)
}

// A returning page has only a summary. Restore explicit disclosures without
// changing keyboard focus, repeating failed reads or restarting a live read.
func (m *coreModel) requestExpandedProcesses() tea.Cmd {
	var reads []tea.Cmd
	for _, b := range m.history.output.blocks {
		if b.process != nil && b.expanded && b.process.problem == "" {
			if cmd := m.requestProcessFor(b.id); cmd != nil {
				reads = append(reads, cmd)
			}
		}
	}
	return tea.Batch(reads...)
}

func (m *coreModel) requestProcessFor(id coreBlockID) tea.Cmd {
	h := &m.history
	p := h.processes[id.RunID]
	intent := h.expanded[id]
	if !p.matchesBlock(id) || !intent.expanded || intent.processStart != p.start || len(p.details.blocks) != 0 || m.stream == nil || p.loading == m.stream {
		return nil
	}
	stream, client := m.stream, m.client
	p.loading, p.problem = stream, ""
	p.layout(m.width, &m.paintStats, m.ui())
	h.output.indexFrom(0)
	params := localipc.RootTurnItemsParams{
		Workspace: m.cfg.Workspace, TreeID: id.TreeID, RunID: id.RunID, HeadSeq: p.head, Section: "process",
	}
	start, end, summary := p.start, p.end, p.summary
	l := m.ui()
	return func() tea.Msg {
		items, open, err := readTurnSection(stream.ctx, client, params, start, summary.ItemCount)
		if err == nil {
			if end != 0 && items[len(items)-1].LastSeq >= end {
				err = errTurnSection
			}
			for _, issue := range summary.Issues {
				first := items[issue.FirstItemIndex]
				if first.FirstSeq != issue.FirstSeq || !slices.Contains(first.Issues, issue.Kind) {
					err = errTurnSection
				}
			}
		}
		reply := coreProcessReply{stream: stream, process: p, run: id.RunID, open: open, err: err}
		if err == nil {
			reply.blocks = l.processBlocks(id.RunParams, items, end != 0, open)
		}
		return reply
	}
}

func processBlocks(turn localipc.RunParams, items []localipc.TurnItem, complete bool, open map[int64]coreToolCall) []coreOutputBlock {
	return uiLanguage(false).processBlocks(turn, items, complete, open)
}

func (l uiLanguage) processBlocks(turn localipc.RunParams, items []localipc.TurnItem, complete bool, open map[int64]coreToolCall) []coreOutputBlock {
	blocks := make([]coreOutputBlock, 0, len(items))
	for _, item := range items {
		b := coreOutputBlock{
			lang: l, id: coreBlockID{turn, item.FirstSeq}, lastSeq: item.LastSeq, kind: item.Type,
			tool: item.Tool, toolCallSeq: item.ToolCallSeq, sealed: true,
		}
		if !hideToolText(item.Type, item.Tool) {
			b.text = item.Text
		}
		for _, issue := range item.Issues {
			b.toolNote += " · " + l.processIssueLabel(issue)
		}
		if item.ToolCallSeq == 0 {
			// Keep thoughts and unlinked records readable in full, including
			// multiline progress. There is no call to toggle for these rows.
			if b.text != "" {
				b.text = "\n" + b.text
			}
			b.text, b.kind = b.label()+b.text, "process"
		} else if _, missing := open[item.ToolCallSeq]; complete && item.Type == "tool_start" && missing {
			b.toolNote = l.text(" · 未见结果", " · No result seen")
		}
		blocks = append(blocks, b)
	}
	return blocks
}

func (m *coreModel) applyProcess(reply coreProcessReply) {
	p := reply.process
	if reply.stream != m.stream || m.history.processes[reply.run] != p || p.loading != reply.stream {
		return
	}
	anchor := m.outputAnchor()
	resume := p.resumeSeq
	p.loading, p.resumeSeq = nil, 0
	if reply.err == nil && p.end == 0 && reply.run == m.root.RunID &&
		(p.start != m.root.StartSeq || !m.output.calls.joinRoot(p.tree, reply.open)) {
		reply.err = errTurnSection
	}
	restored := false
	if reply.err != nil {
		p.problem = m.ui().text("读取执行过程失败 · ", "Cannot load execution details · ") + reply.err.Error()
	} else {
		// A live continuation may have been toggled during the read.
		p.details.blocks = reply.blocks
		for i := range p.details.blocks {
			b := &p.details.blocks[i]
			if b.toolCallSeq != 0 {
				b.expanded = m.history.expanded[coreBlockID{b.id.RunParams, b.toolCallSeq}].expanded
				if b.id.seq == resume && m.panelMode == coreOutputPanel && p.matchesBlock(m.output.focus) && m.history.expanded[m.output.focus].expanded {
					m.output.focus, m.output.reveal, restored = b.id, true, true
				}
			}
		}
	}
	p.layout(m.width, &m.paintStats, m.ui())
	m.history.output.indexFrom(0)
	if restored {
		m.refresh(false)
		return
	}
	m.refreshOutputFrame()
	m.restoreOutputAnchor(anchor, false)
}
