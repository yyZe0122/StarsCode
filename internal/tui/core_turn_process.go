package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreTurnProcess struct {
	tree        string
	start, head int64
	end         int64
	summary     localipc.TurnProcessSummary
	loading     *coreStream
	details     string
	problem     string
	lines       []string
}

type coreProcessReply struct {
	stream  *coreStream
	process *coreTurnProcess
	run     string
	details string
	err     error
}

// While running the process is attached to the start row. Once complete
// it has a distinct disclosure on the finish row of the same turn.
func (p *coreTurnProcess) matchesBlock(id coreBlockID) bool {
	return p != nil && p.tree == id.TreeID && max(p.start, p.end) == id.seq
}

func processIssueLabel(kind string) string {
	switch kind {
	case "failed":
		return "失败"
	case "error":
		return "异常"
	case "truncated":
		return "已截断"
	case "unknown":
		return "结果未知"
	}
	return ""
}

func (p *coreTurnProcess) label() string {
	label := "执行过程"
	if p.end == 0 {
		label = "执行中"
	}
	s := p.summary
	// Keep warnings ahead of routine counts on narrow terminals.
	for _, issue := range s.Issues {
		label += fmt.Sprintf(" · %s %d", processIssueLabel(issue.Kind), issue.Count)
	}
	if s.ThinkingBlocks != 0 {
		label += fmt.Sprintf(" · 思考 %d", s.ThinkingBlocks)
	}
	if s.ToolCalls+s.ToolProgress+s.ToolResults != 0 {
		label += fmt.Sprintf(" · 调用 %d · 进度 %d · 结果 %d", s.ToolCalls, s.ToolProgress, s.ToolResults)
	}
	return label
}

func (p *coreTurnProcess) layout(width int) {
	switch {
	case p.details != "":
		p.lines = coreWrappedLines(p.details, width)
	case p.problem != "":
		p.lines = coreWrappedLines(cleanCoreText(p.problem), width)
	default:
		p.lines = []string{"正在读取执行过程…"}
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
	if !p.matchesBlock(id) || !intent.expanded || intent.processStart != p.start || p.details != "" || m.stream == nil || p.loading == m.stream {
		return nil
	}
	stream, client := m.stream, m.client
	p.loading, p.problem = stream, ""
	p.layout(m.width)
	h.output.indexFrom(0)
	params := localipc.RootTurnItemsParams{
		Workspace: m.cfg.Workspace, TreeID: id.TreeID, RunID: id.RunID, HeadSeq: p.head, Section: "process",
	}
	start, end, summary := p.start, p.end, p.summary
	return func() tea.Msg {
		items, err := readTurnSection(stream.ctx, client, params, start, summary.ItemCount)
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
		return coreProcessReply{stream: stream, process: p, run: id.RunID, details: processText(items), err: err}
	}
}

func processText(items []localipc.TurnItem) string {
	var text strings.Builder
	for _, item := range items {
		if text.Len() > 0 {
			text.WriteString("\n\n")
		}
		label := "思考"
		switch item.Type {
		case "tool_start":
			label = "调用"
		case "tool_progress":
			label = "进度"
		case "tool_end":
			label = "结果"
		}
		if item.Type != "thinking" {
			label = appendOutputLabel(label, outputToolName(item.Tool))
		}
		for _, issue := range item.Issues {
			label = appendOutputLabel(label, processIssueLabel(issue))
		}
		text.WriteString(label)
		if item.Text != "" {
			text.WriteByte('\n')
			text.WriteString(cleanCoreText(item.Text))
		}
	}
	return text.String()
}

func (m *coreModel) applyProcess(reply coreProcessReply) {
	p := reply.process
	if reply.stream != m.stream || m.history.processes[reply.run] != p || p.loading != reply.stream {
		return
	}
	anchor := m.outputAnchor()
	p.loading = nil
	if reply.err != nil {
		p.problem = "读取执行过程失败 · " + reply.err.Error()
	} else {
		p.details = reply.details
	}
	p.layout(m.width)
	m.history.output.indexFrom(0)
	m.refreshOutputFrame()
	m.restoreOutputAnchor(anchor, false)
}
