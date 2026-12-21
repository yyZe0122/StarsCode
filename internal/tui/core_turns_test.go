package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const tuiTurnTime = "2026-12-09T00:00:00Z"

func tuiTurn(run string, start, end int64) localipc.ConversationTurn {
	turn := localipc.ConversationTurn{RunID: run, StartSeq: start, StartedAt: tuiTurnTime, Source: "user", Input: &localipc.HistoryInput{Kind: "user", State: "unrecorded"}, State: "running"}
	if end != 0 {
		turn.EndSeq, turn.EndedAt, turn.State = end, tuiTurnTime, "completed"
	}
	return turn
}

// Keep the reply separate from dispatch so that subscription frames can
// advance the viewport while a detail or boundary request is in flight.
func (w *tuiFeatureWire) turnRead(cmd tea.Cmd, method string, want any) func(any) tea.Cmd {
	w.t.Helper()
	if cmd == nil {
		w.t.Fatalf("missing %s read for %+v", method, want)
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	req := tuiRequest(w.t, w.peer, method)
	if !reflect.DeepEqual(req.Params, want) {
		w.t.Fatalf("%s params = %+v, want %+v", method, req.Params, want)
	}
	return func(value any) tea.Cmd {
		w.t.Helper()
		tuiSend(w.t, w.peer, localipc.Result{RequestID: req.RequestID, Value: value})
		_, next := w.m.Update(<-done)
		return next
	}
}

func (w *tuiFeatureWire) turnPage(cmd tea.Cmd, head, before int64, turns ...localipc.ConversationTurn) tea.Cmd {
	w.t.Helper()
	p := localipc.RootTurnsParams{IncludeInput: true, Workspace: w.m.cfg.Workspace, TreeID: tuiTreeA, HeadSeq: head}
	if before != 0 {
		p.BeforeStartSeq = &before
	}
	page := localipc.RootTurnsPage{TreeID: tuiTreeA, HeadSeq: head, Turns: turns}
	if turns[0].StartSeq > 1 {
		page.HasMore, page.NextBeforeStartSeq = true, turns[0].StartSeq
	}
	return w.turnRead(cmd, localipc.RootTurns, p)(localipc.RootTurnsResult{RootTurns: page})
}

func (w *tuiFeatureWire) processRead(cmd tea.Cmd, start, head int64) func(string) {
	w.t.Helper()
	p := localipc.RootTurnItemsParams{Workspace: w.m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: head, Section: "process"}
	send := w.turnRead(cmd, localipc.RootTurnItems, p)
	return func(text string) {
		w.t.Helper()
		send(localipc.RootTurnItemsResult{RootTurnItems: localipc.RootTurnItemsPage{
			TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: head, StartSeq: start, Section: "process", EOF: true,
			Items: []localipc.TurnItem{{Type: "thinking", At: tuiTurnTime, FirstSeq: start + 1, LastSeq: start + 1, Text: text, TextBytes: int64(len(text))}},
		}})
	}
}

func TestCoreTUITerminalProcessSurvivesTurnRefresh(t *testing.T) {
	root := tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 2)
	w, page := tuiOpenHistoryFixture(t, root, 100, 40, localipc.RootTurns)
	m := w.m
	a := tuiTurn(tuiRun1, 1, 0)
	a.Process = localipc.TurnProcessSummary{ItemCount: 1, ThinkingBlocks: 1}
	w.turnPage(page, 2, 0, a)
	tuiOutputKey(m)
	running := w.processRead(tuiPress(m, tea.KeyEnter), 1, 2)
	runningID := m.output.focus
	w.event(tuiEvent(t, tuiTreeA, 3, "run.finished", coreEventData{RunID: tuiRun1, State: "completed"}))
	a.EndSeq, a.EndedAt, a.State = 3, tuiTurnTime, "completed"
	if w.turnPage(w.splitCheck(), 3, 0, a) != nil {
		t.Fatal("a running expansion triggered a terminal read")
	}
	running("stale running details")
	p := tuiHistoryBlock(t, m, 3).process
	if p == nil || len(p.details.blocks) != 0 || tuiHistoryBlock(t, m, 3).expanded || m.requestProcessFor(runningID) != nil {
		t.Fatal("first terminal projection inherited the running disclosure")
	}

	terminal := w.processRead(tuiPress(m, tea.KeyEnter), 1, 3)
	w.event(tuiEvent(t, tuiTreeA, 4, "run.started", coreEventData{RunID: tuiRun2, Selection: root.Selection}))
	if w.turnPage(w.splitCheck(), 4, 0, a, tuiTurn(tuiRun2, 4, 0)) != nil {
		t.Fatal("a new turn duplicated the in-flight terminal read")
	}
	if b := tuiHistoryBlock(t, m, 3); !b.expanded || b.process != p || p.loading != m.stream {
		t.Fatal("new turn lost the expanded terminal process or its in-flight request")
	}
	terminal("terminal details")
	if !strings.Contains(tuiAllOutput(m), "terminal details") {
		t.Fatal("the original terminal response was discarded")
	}
	w.event(tuiEvent(t, tuiTreeA, 5, "run.finished", coreEventData{RunID: tuiRun2, State: "completed"}))
	if w.turnPage(w.splitCheck(), 5, 0, a, tuiTurn(tuiRun2, 4, 5)) != nil {
		t.Fatal("loaded details were requested again")
	}
	if b := tuiHistoryBlock(t, m, 3); !b.expanded || b.process != p || !strings.Contains(tuiAllOutput(m), "terminal details") {
		t.Fatal("a later finish collapsed the terminal process or dropped its details")
	}
}

func TestCoreTUITerminalProcessReentersWindow(t *testing.T) {
	root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 7, 9)
	w, page := tuiOpenHistoryFixture(t, root, 100, 40, localipc.RootTurns)
	m := w.m
	a := tuiTurn(tuiRun1, 7, 9)
	a.Process = localipc.TurnProcessSummary{ItemCount: 1, ThinkingBlocks: 1}
	w.turnPage(page, 9, 0, a)
	tuiOutputKey(m)
	old := w.processRead(tuiPress(m, tea.KeyEnter), 7, 9)
	reenter := func() tea.Cmd {
		t.Helper()
		for m.history.older {
			before := m.history.pages[0].NextBeforeSeq
			run := map[int64]string{7: tuiRun2, 5: tuiGrandA, 3: tuiGrandB}[before]
			w.turnPage(tuiPageEdge(t, m, tea.KeyPgUp), 9, before, tuiTurn(run, before-2, before-1))
		}
		if !m.history.newer || m.history.processes[tuiRun1] != nil {
			t.Fatal("eviction retained the terminal process")
		}
		return w.turnPage(tuiPageEdge(t, m, tea.KeyPgDown), 9, 0, a)
	}
	restore := w.processRead(reenter(), 7, 9)
	old("evicted details")
	if b := tuiHistoryBlock(t, m, 9); !b.expanded || b.process.loading == nil || len(b.process.details.blocks) != 0 {
		t.Fatal("late details replaced the reloaded process")
	}
	restore("restored details")
	if !strings.Contains(tuiAllOutput(m), "restored details") {
		t.Fatal("re-entering the page did not restore the disclosure")
	}
	tuiPress(m, tea.KeyEnter)
	if reenter() != nil || tuiHistoryBlock(t, m, 9).expanded {
		t.Fatal("an explicitly closed process was reopened on re-entry")
	}
}

func TestCoreTUITurnBoundaryAtFirstLiveDelta(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		last                                 int64
		rootTool, childAfterHead             bool
		liveFirst, continued, sealDuringRead bool
	}{
		{name: "adjacent merged item", last: 4, continued: true},
		{name: "assistant_end at H", last: 3},
		{name: "root tool at H", last: 3, rootTool: true, liveFirst: true},
		{name: "child at H", last: 3, liveFirst: true, continued: true},
		{name: "child after H", last: 4, childAfterHead: true, continued: true, sealDuringRead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := tuiRoot(tuiTreeA, tuiRun1, "running", "A", 1, 4)
			w, page := tuiOpenHistoryFixture(t, root, 100, 40, localipc.RootTurns)
			m := w.m
			a := tuiTurn(tuiRun1, 1, 0)
			a.BodyCount = 1
			a.Reply = []localipc.TurnItem{{Type: "delta", At: tuiTurnTime, FirstSeq: 2, LastSeq: tc.last, Text: "A", TextBytes: 1}}
			if tc.rootTool {
				a.Process = localipc.TurnProcessSummary{ItemCount: 1, ToolCalls: 1}
			}
			if !tc.liveFirst {
				w.turnPage(page, 4, 0, a)
			}
			first := int64(5)
			if tc.childAfterHead {
				w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, first, driver.Event{TaskID: tuiChild, Type: "assistant_end"}))
				first++
			}
			w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, first, driver.Event{Type: "delta", Text: "B"}))
			var check tea.Cmd
			if tc.liveFirst {
				check = w.turnPage(page, 4, 0, a)
			} else if first != tc.last+1 {
				check = w.splitCheck()
			}
			if got := tuiHistoryBlock(t, m, 2).lastSeq; got != tc.last {
				t.Fatalf("merged delta end = %d, want %d", got, tc.last)
			}
			if first != tc.last+1 {
				if m.history.output.hiddenLast || m.output.tail().prefix != nil {
					t.Fatal("unverified gap joined two paragraphs")
				}
				p := localipc.RootTurnsParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: first}
				answer := w.turnRead(check, localipc.RootTurns, p)
				if tc.sealDuringRead {
					w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, first+1, driver.Event{Type: "assistant_end"}))
				}
				head := m.root.HeadSeq
				// A deferred body still exposes the authoritative item count.
				a.BodyPending, a.Reply, a.Input = true, nil, nil
				if !tc.continued {
					a.BodyCount++
				}
				if answer(localipc.RootTurnsResult{RootTurns: localipc.RootTurnsPage{
					TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: first, Turns: []localipc.ConversationTurn{a},
				}}) != nil || m.root.HeadSeq != head || m.history.head != 4 || m.history.notice != "" {
					t.Fatal("boundary query changed the stream or fixed window")
				}
			}
			view := tuiAllOutput(m)
			if m.history.output.hiddenLast != tc.continued || (m.output.tail().prefix != nil) != tc.continued ||
				strings.Contains(view, "AB") != tc.continued || !tc.continued && !strings.Contains(view, "A\n\nB") {
				t.Fatalf("continued = %t, output %q", tc.continued, view)
			}
		})
	}
}

func TestCoreTUITurnBoundaryRejectsDifferentAdmission(t *testing.T) {
	root := tuiRoot(tuiTreeA, tuiRun1, "running", "A", 1, 4)
	w, page := tuiOpenHistoryFixture(t, root, 100, 40, localipc.RootTurns)
	a := tuiTurn(tuiRun1, 1, 0)
	a.BodyCount = 1
	a.Reply = []localipc.TurnItem{{Type: "delta", At: tuiTurnTime, FirstSeq: 2, LastSeq: 3, Text: "A", TextBytes: 1}}
	w.turnPage(page, 4, 0, a)
	w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, 5, driver.Event{Type: "delta", Text: "B"}))
	answer := w.turnRead(w.splitCheck(), localipc.RootTurns, localipc.RootTurnsParams{
		Workspace: w.m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 5,
	})
	w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, 6, driver.Event{Type: "delta", Text: "C"}))
	a.StartSeq, a.BodyPending, a.Reply, a.Input = 2, true, nil, nil
	answer(localipc.RootTurnsResult{RootTurns: localipc.RootTurnsPage{
		TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 5, Turns: []localipc.ConversationTurn{a},
	}})
	if w.m.history.notice == "" || w.m.history.output.hiddenLast || !strings.Contains(tuiAllOutput(w.m), "A\n\nBC") {
		t.Fatal("a different admission certified the segment or lost subsequent live text")
	}
}
