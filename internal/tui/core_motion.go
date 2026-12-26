package tui

import (
	"os"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// The terminal clock only decorates the current projection. It never owns a
// subscription read, an input event, a write or a copy of the previous panel.
const (
	coreFocusFrames  = int(100 * time.Millisecond / corePaintInterval)
	coreChangeFrames = int(150 * time.Millisecond / corePaintInterval)
	corePanelFrames  = int(200 * time.Millisecond / corePaintInterval)
)

type coreMotionTick uint64

type coreMotion struct {
	enabled, plain bool
	ticket         coreMotionTick
	scheduled      bool
	spin           int
	focus, panel   int
	feedback       int
	success        bool

	changedTask string
	taskFrames  int
	starFrames  int
	block       coreBlockID
	pendingText coreBlockID
	blockFrames int
	tailStart   int
}

func (m *coreModel) configureTerminal() {
	term := strings.ToLower(os.Getenv("TERM"))
	weak := term == "dumb" || term == "linux" || strings.HasPrefix(term, "vt") ||
		term == "" && (runtime.GOOS != "windows" || os.Getenv("WT_SESSION") == "")
	m.motion.plain = weak || os.Getenv("NO_COLOR") != ""
	m.motion.enabled = !m.motion.plain && os.Getenv("SSH_CLIENT") == "" &&
		os.Getenv("SSH_TTY") == "" && os.Getenv("SSH_CONNECTION") == "" &&
		os.Getenv("STARSCODE_REDUCED_MOTION") != "1"
}

func (a *coreMotion) reset() {
	*a = coreMotion{enabled: a.enabled, plain: a.plain, ticket: a.ticket}
}

func (a *coreMotion) openPanel() {
	if a.enabled {
		a.scheduled = false
		a.taskFrames, a.feedback = 0, 0
		a.panel, a.focus = corePanelFrames, coreFocusFrames
	}
}

func (a *coreMotion) key(key string) {
	if !a.enabled {
		return
	}
	switch key {
	case "up", "down", "left", "right", "pgup", "pgdown", "ctrl+p", "ctrl+n", "tab", "enter", "space":
		a.focus = coreFocusFrames
	}
}

func (a *coreMotion) result(success bool) {
	if a.enabled {
		a.feedback, a.success = coreChangeFrames, success
	}
}

func (m *coreModel) waiting() bool {
	if p := m.starProfiles.panel; p != nil {
		return p.job != nil && p.current(m)
	}
	if m.stars.open {
		return m.stars.waiting() || m.starActivityVisible()
	}
	return m.connectWaiting() || m.modelPicker != nil && m.modelPicker.stop != nil ||
		m.sessions != nil && m.sessions.loading || m.rewind != nil && m.rewind.loading ||
		m.handoff != nil && m.handoff.stop != nil || m.handoffInfo != nil && m.handoffInfo.loading ||
		m.shared != nil && m.shared.stop != nil || m.interactions.query != nil ||
		m.work != nil && m.work.gen == m.gen || m.resume != nil || m.history.cancel != nil ||
		m.phase == coreReady && m.busy()
}

func (m *coreModel) scheduleMotion() tea.Cmd {
	a := &m.motion
	if !a.enabled {
		return nil
	}
	if !m.stars.open && !m.hasPanel() {
		a.panel = 0
	}
	if !m.waiting() {
		a.spin = 0
		if a.focus+a.panel+a.feedback+a.blockFrames+a.taskFrames+a.starFrames == 0 {
			a.scheduled = false
			return nil
		}
	}
	if a.scheduled {
		return nil
	}
	a.scheduled = true
	a.ticket++
	ticket := a.ticket
	return tea.Tick(corePaintInterval, func(time.Time) tea.Msg { return ticket })
}

func (m *coreModel) stepMotion(ticket coreMotionTick) tea.Cmd {
	a := &m.motion
	if !a.scheduled || ticket != a.ticket {
		return nil
	}
	a.scheduled = false
	if a.blockFrames > 0 || a.focus > 0 && m.panelMode == coreOutputPanel {
		m.viewport.invalidate()
	}
	a.spin = (a.spin + 1) % 20
	a.focus = max(0, a.focus-1)
	a.panel = max(0, a.panel-1)
	a.feedback = max(0, a.feedback-1)
	a.blockFrames = max(0, a.blockFrames-1)
	a.taskFrames = max(0, a.taskFrames-1)
	a.starFrames = max(0, a.starFrames-1)
	return m.scheduleMotion()
}

func (m *coreModel) waitMark() string {
	if !m.motion.enabled {
		return "…"
	}
	return string([]rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")[m.motion.spin/2])
}

// Events already committed when we attached are replay, including on
// reconnect. The local Core and terminal share the same clock.
func (m *coreModel) liveMotion(event localipc.TreeEvent, row coreEventData, follow bool) {
	if row.RunID != m.root.RunID {
		return
	}
	at, err := time.Parse(time.RFC3339Nano, event.At)
	if err != nil || !at.After(m.stream.liveAfter) {
		return
	}
	a := &m.motion
	switch event.Type {
	case "run.finished":
		a.blockFrames = 0
		if row.State == "completed" || row.State == "failed" {
			a.result(row.State == "completed")
		}
	case "handoff.applied":
		a.result(m.binding.handoffState == localipc.HandoffApplied)
	case "interaction.requested":
		if card := m.currentInteraction(); card != nil && card.key.ID == row.ID && card.key.TaskID == row.TaskID {
			a.openPanel()
		}
	}
	id := row.TaskID
	if event.Type == "driver.event" && (row.Event.Type == "task_start" || row.Event.Type == "task_end") {
		id = row.Event.TaskID
	}
	if id != "" && m.panelMode == coreTasksPanel {
		a.changedTask, a.taskFrames = id, coreChangeFrames
	}
	if !follow || m.panelMode == coreOutputPanel {
		return
	}
	b := m.output.tail()
	if b == nil || b.lastSeq != event.Seq {
		return
	}
	// Start the pulse for coalesced text only once it has been painted.
	if b.dirty {
		a.pendingText = b.id
	} else {
		a.block, a.blockFrames = b.id, coreChangeFrames
	}
}

var (
	muted      = lipgloss.NewStyle().Foreground(lipgloss.Color("#999AB3"))
	accent     = lipgloss.NewStyle().Foreground(lipgloss.Color("#BAA5FF"))
	positive   = lipgloss.NewStyle().Foreground(lipgloss.Color("#74D7B2"))
	caution    = lipgloss.NewStyle().Foreground(lipgloss.Color("#F5C783"))
	danger     = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF929D"))
	focusStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("#F6F3FF")).Background(lipgloss.Color("#39344F"))
)

func (m *coreModel) connectRow(text string, focused bool) string {
	if !focused || m.motion.plain {
		return text
	}
	style := focusStyle
	switch m.motion.focus {
	case 2:
		style = style.Background(lipgloss.Color("#695196"))
	case 1:
		style = style.Background(lipgloss.Color("#51406F"))
	}
	return style.Render(text)
}

func (m *coreModel) panelTitle(text string) string {
	switch m.motion.panel {
	case 4:
		return focusStyle.Render(text)
	case 3:
		return accent.Bold(true).Underline(true).Render(text)
	case 2, 1:
		return accent.Bold(true).Render(text)
	}
	return accent.Render(text)
}

func (m *coreModel) outputStyle(b *coreOutputBlock, row int, text string, focused bool) string {
	if row == 0 && focused {
		return m.connectRow(text, true)
	}
	a := &m.motion
	if a.blockFrames > 0 && a.block == b.id && row == b.rows()-1 && m.atOutputBottom() {
		style := accent
		if a.blockFrames == coreChangeFrames {
			style = style.Bold(true)
		}
		if b.kind != "delta" || b.sealed {
			return style.Render(text)
		}
		// Keep the previous words and the cached layout unchanged. Only the
		// newly arrived part of the last row and its end mark take a tone.
		if row < b.prefixLines {
			return text
		}
		from := max(b.lineStarts[row-b.prefixLines], a.tailStart)
		suffix := strings.ReplaceAll(string(b.stream.body[min(from, len(b.stream.body)):]), "\t", "    ")
		if !strings.HasSuffix(text, suffix) {
			return text
		}
		mark := ""
		if ansi.StringWidth(text) < m.width {
			mark = "▏"
		}
		return strings.TrimSuffix(text, suffix) + style.Render(suffix+mark)
	}
	if row == 0 {
		switch {
		case b.foldable() || b.kind == "tool_progress":
			return accent.Render(text)
		case b.kind == "run.started" || b.kind == "run.finished" || b.kind == "excerpt":
			return muted.Render(text)
		}
	}
	return text
}
