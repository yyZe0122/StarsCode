package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestCoreTUIMotionFramesAreFiniteAndInterruptible(t *testing.T) {
	m := tuiOpenSelectionWire(t, CoreTarget{}, "", true).coreModel
	m.motion.enabled = true
	if cmd := m.Init(); cmd != nil {
		t.Fatal("idle draft scheduled a refresh")
	}
	m.input.SetValue("draft")
	if cmd := tuiSelectionCtrl(m, 'l'); cmd == nil {
		t.Fatal("no transition scheduled for the picker")
	}
	opening := m.View().Content
	old := m.motion.ticket
	_, cmd := m.Update(old)
	if cmd == nil || opening == m.View().Content {
		t.Fatal("animation did not change the visible terminal frame")
	}
	late := m.motion.ticket
	tuiPress(m, tea.KeyF5)
	before := m.motion
	if _, cmd := m.Update(late); cmd != nil || before != m.motion || m.panelMode != coreTasksPanel {
		t.Fatal("late picker tick affected its replacement")
	}
	tuiPress(m, tea.KeyEscape)
	for i := 0; i < corePanelFrames && m.motion.scheduled; i++ {
		m.Update(m.motion.ticket)
	}
	if m.motion.scheduled || m.scheduleMotion() != nil || m.hasPanel() || m.input.Value() != "draft" {
		t.Fatal("focus return kept ticking or intercepted the draft")
	}
	tuiSelectionSlash(m, "/model p/test")
	if !strings.Contains(ansi.Strip(m.View().Content), "✓") || !m.motion.scheduled {
		t.Fatal("staging feedback did not reach the rendered view")
	}
	tuiSelectionSlash(m, "/model p/")
	tuiViewContains(t, m, "invalid_selection", "! ")
	for range coreChangeFrames {
		m.Update(m.motion.ticket)
	}
	if m.motion.scheduled || !strings.Contains(ansi.Strip(m.View().Content), "invalid_selection") {
		t.Fatal("a transient effect kept running or cleared the error")
	}
}

func TestCoreTUIReducedMotionHasNoClock(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"TERM", "dumb"}, {"NO_COLOR", "1"}, {"SSH_CONNECTION", "ssh"}, {"STARSCODE_REDUCED_MOTION", "1"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv("TERM", "xterm-256color")
			t.Setenv(tc.key, tc.value)
			m := tuiOpenSelectionWire(t, CoreTarget{}, "", true).coreModel
			m.configureTerminal()
			m.Init()
			if m.motion.enabled || tuiSelectionCtrl(m, 'l') != nil || m.motion.scheduled {
				t.Fatal("reduced motion scheduled a clock")
			}
			tuiViewContains(t, m, "›", "手输 provider/model")
			if tc.key == "NO_COLOR" && strings.ContainsRune(m.View().Content, '\x1b') {
				t.Fatal("NO_COLOR leaked terminal styling")
			}
		})
	}
}

func TestCoreTUILiveEffectsSkipReplayAndScrollback(t *testing.T) {
	m := tuiOpenSelectionWire(t, CoreTarget{}, "", true).coreModel
	m.Init()
	m.motion.enabled = true
	m.replaceRoot(tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 1))
	m.refresh(true)
	ctx, cancel := context.WithCancel(m.ctx)
	defer cancel()
	m.stream = &coreStream{ctx: ctx, stop: cancel, gen: m.gen, applied: make(chan string, 1), liveAfter: time.Now()}
	push := func(event localipc.TreeEvent) {
		t.Helper()
		m.Update(coreStreamMsg{gen: m.gen, stream: m.stream, frame: localipc.Event{Event: event}})
		select {
		case <-m.stream.applied:
		default:
			t.Fatal("subscription confirmation waited for an animation")
		}
		if m.output.tick != nil {
			m.Update(corePaintTick{stream: m.stream, timer: m.output.tick})
		}
	}
	delta := func(seq int64, text string) localipc.TreeEvent {
		return tuiDriverEvent(t, tuiTreeA, tuiRun1, seq, driver.Event{Type: "delta", Text: text})
	}
	old := delta(2, "replay ")
	old.At = m.stream.liveAfter.Add(-time.Second).UTC().Format(time.RFC3339Nano)
	push(old)
	if m.motion.blockFrames != 0 || strings.Contains(m.viewportView(), "▏") {
		t.Fatal("history acquired a live marker")
	}
	m.stream.liveAfter = time.Time{}
	push(delta(3, "实时"))
	if got := ansi.Strip(m.viewportView()); !strings.Contains(got, "replay 实时▏") {
		t.Fatalf("latest text or end mark was delayed: %q", got)
	}
	stats := m.paintStats
	start := m.waitMark()
	for range coreChangeFrames {
		m.Update(m.motion.ticket)
	}
	if strings.Contains(m.viewportView(), "▏") || m.waitMark() == start || !m.motion.scheduled ||
		m.paintStats.markdown != stats.markdown || m.paintStats.wrappedBytes != stats.wrappedBytes {
		t.Fatal("text pulse did not settle independently of the active indicator")
	}
	push(tuiDriverEvent(t, tuiTreeA, tuiRun1, 4, driver.Event{Type: "tool_start", Tool: "read"}))
	if m.motion.blockFrames == 0 {
		t.Fatal("new tool block has no local feedback")
	}
	push(delta(5, strings.Repeat("流式正文\n", 100)))
	tuiPress(m, tea.KeyPgUp)
	anchor, view := m.outputAnchor(), m.viewportView()
	for seq := int64(6); seq < 14; seq++ {
		push(delta(seq, strings.Repeat("长回复", 1000)))
		m.Update(m.motion.ticket)
	}
	// The open block grows, but the first visible row must stay put.
	after := m.outputAnchor()
	if m.motion.blockFrames != 0 || after.id != anchor.id || after.row != anchor.row || after.offset != anchor.offset ||
		m.viewportView() != view || m.atOutputBottom() {
		t.Fatal("scrollback moved or replayed new output during a live stream")
	}
	late := m.motion.ticket
	m.resetView(CoreTarget{})
	if _, cmd := m.Update(late); cmd != nil || m.motion.scheduled || strings.Contains(m.View().Content, "流式正文") {
		t.Fatal("the outgoing stream continued to animate in a new view")
	}
}

func TestCoreTUIUsesOnlyReportedRootUsage(t *testing.T) {
	m := tuiOpenSelectionWire(t, CoreTarget{}, "", true).coreModel
	m.Init()
	m.replaceRoot(tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 1))
	m.refresh(true)
	report := driver.Event{Type: "usage", TaskID: tuiChild, Usage: &providerapi.Usage{TotalTokens: 12}}
	m.projectDriverEvent(2, coreEventData{Event: report})
	if strings.Contains(m.View().Content, "tokens") {
		t.Fatal("subtask usage or an unreported total leaked into the input")
	}
	report.TaskID = ""
	m.projectDriverEvent(3, coreEventData{Event: report})
	tuiViewContains(t, m, "最近报告 12 tokens")
	m.projectRootOutput(4, driver.Event{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{UsedTokens: 413, WindowTokens: 8192}})
	tuiViewContains(t, m, "上下文 413/8192 tokens")
	m.projectRootOutput(5, driver.Event{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{Cleared: true}})
	tuiViewContains(t, m, "最近报告 12 tokens")
	m.replaceRoot(tuiRoot(tuiTreeB, tuiRun2, "completed", "", 1, 4))
	if strings.Contains(m.View().Content, "tokens") {
		t.Fatal("a different turn inherited the previous report")
	}
}
