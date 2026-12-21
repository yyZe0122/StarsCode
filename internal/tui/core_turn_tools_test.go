package tui

import (
	"context"
	"net"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func tuiReplyToolCalls(t *testing.T, peer net.Conn) {
	t.Helper()
	req := tuiRequest(t, peer, localipc.ToolCallCapabilities)
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.ToolCallCapabilitiesResult{Version: 1}})
}

// Exercise the default projection, including the connection's tool-call grant.
func tuiOpenToolTurn(t *testing.T, root localipc.RootViewSnapshot, turn localipc.ConversationTurn) *tuiFeatureWire {
	t.Helper()
	ctx := tuiTestContext(t)
	c, peer := tuiHistoryClient(t, ctx, true, localipc.ToolCallCapabilities)
	m := newCoreModel(ctx, tuiConfig(t, c, CoreTarget{TreeID: root.TreeID}, nil))
	t.Cleanup(func() { _ = m.close() })
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	stream, page := tuiHistoryCommands(t, tuiReplyRoot(t, m, peer, m.Init(), root))
	sub := tuiSubscribe(t, peer, root.TreeID, root.HeadSeq, root.HeadSeq)
	w := &tuiFeatureWire{t, m, peer, stream, sub}
	if w.turnPage(page, root.HeadSeq, 0, turn) != nil {
		t.Fatal("a collapsed process triggered a detail read")
	}
	tuiOutputKey(m)
	return w
}

func turnTool(seq, call int64, kind, name, text string, issues ...string) localipc.TurnItem {
	return localipc.TurnItem{FirstSeq: seq, LastSeq: seq, At: tuiTurnTime, Type: kind, Tool: name,
		ToolCallSeq: call, Text: text, TextBytes: int64(len(text)), Issues: issues}
}

func (w *tuiFeatureWire) sendToolProcess(cmd tea.Cmd, head int64, items ...localipc.TurnItem) {
	w.t.Helper()
	for i := range items {
		items[i].ItemIndex = int64(i)
	}
	p := localipc.RootTurnItemsParams{Workspace: w.m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: head, Section: "process"}
	w.turnRead(cmd, localipc.RootTurnItems, p)(localipc.RootTurnItemsResult{RootTurnItems: localipc.RootTurnItemsPage{
		TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: head, StartSeq: 1, Section: "process", EOF: true, Items: items,
	}})
}

func TestCoreTUITurnToolsAcrossTakeoverAndFinish(t *testing.T) {
	turn := tuiTurn(tuiRun1, 1, 0)
	turn.Process = localipc.TurnProcessSummary{ItemCount: 2, ToolCalls: 2}
	w := tuiOpenToolTurn(t, tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 5), turn)
	m := w.m
	items := []localipc.TurnItem{
		turnTool(4, 4, "tool_start", "read", ""),
		turnTool(5, 5, "tool_start", "read", ""),
		turnTool(6, 4, "tool_progress", "read", "progress one"),
		turnTool(7, 5, "tool_end", "read", "result two"),
		turnTool(8, 4, "tool_end", "read", "failure one", "failed"),
	}
	w.sendToolProcess(tuiPress(m, tea.KeyEnter), 5, items[:2]...)
	tuiPress(m, tea.KeyDown)
	if m.output.focus.seq != 4 || tuiPress(m, tea.KeyEnter) != nil {
		t.Fatalf("could not select and expand the first history call, focus = %d", m.output.focus.seq)
	}
	tuiViewContains(t, m, "› ▾ 工具调用 #4", "▸ 工具调用 #5")
	for _, item := range items[2:] {
		w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, item.FirstSeq, driver.Event{
			Type: item.Type, Tool: item.Tool, ToolCallSeq: item.ToolCallSeq, Text: item.Text,
		}))
	}
	check := func() {
		t.Helper()
		tuiViewContains(t, m, "› ▾ 工具调用 #4", "▾ 工具调用 #4 · 进度", "progress one", "failure one", "▸ 工具调用 #5 · 结果")
		out := tuiAllOutput(m)
		if strings.Contains(out, "result two") || strings.Contains(out, "未见结果") {
			t.Fatalf("mixed two calls or marked a running prefix incomplete: %s", out)
		}
		for _, id := range []string{"4", "5", "6", "7", "8"} {
			token := "事件 #" + id
			if strings.Count(out, token) != 1 {
				t.Fatalf("missing, repeated or reordered event %s: %s", id, out)
			}
			_, out, _ = strings.Cut(out, token)
		}
	}
	check()
	w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, 9, driver.Event{Type: "assistant_end"}))
	w.event(tuiTaskEvent(t, 10, "run.finished", coreEventData{State: "completed"}))
	turn = tuiTurn(tuiRun1, 1, 10)
	turn.Process = localipc.TurnProcessSummary{ItemCount: 5, ToolCalls: 2, ToolProgress: 1, ToolResults: 2,
		Issues: []localipc.TurnProcessIssue{{Kind: "failed", Count: 1, FirstItemIndex: 4, FirstSeq: 8}}}
	detail := w.turnPage(w.splitCheck(), 10, 0, turn)
	w.sendToolProcess(detail, 10, items...)
	check()
	tuiViewContains(t, m, "失败 1（首条事件 #8）", "事件 #8 · 失败")
	for _, want := range []int64{5, 6, 7, 8} {
		tuiPress(m, tea.KeyDown)
		if m.output.focus.seq != want {
			t.Fatalf("focus = %d, want %d", m.output.focus.seq, want)
		}
	}
	tuiPress(m, tea.KeyEnter)
	if out := tuiAllOutput(m); strings.Contains(out, "failure one") || strings.Contains(out, "progress one") {
		t.Fatalf("closing the result left parts of the call open: %s", out)
	}
	tuiPress(m, tea.KeyUp)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "› ▾ 工具调用 #5 · 结果", "result two", "▸ 工具调用 #4 · 开始")
}

func TestCoreTUITurnToolLiveBeforeDetailsAndReconnect(t *testing.T) {
	turn := tuiTurn(tuiRun1, 1, 0)
	turn.Process = localipc.TurnProcessSummary{ItemCount: 1, ToolCalls: 1}
	w := tuiOpenToolTurn(t, tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 4), turn)
	m := w.m
	conn, peer := tuiPipe(t, m.ctx)
	m.cfg.Redial = func(context.Context) (net.Conn, error) { return conn, nil }
	detail := tuiPress(m, tea.KeyEnter)
	w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, 5, driver.Event{Type: "tool_progress", Tool: "read", ToolCallSeq: 4, Text: "live progress"}))
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	w.sendToolProcess(detail, 4, turnTool(4, 4, "tool_start", "read", ""))
	tuiViewContains(t, m, "▾ 工具调用 #4 · 开始", "› ▾ 工具调用 #4 · 进度", "live progress")
	_ = w.peer.Close()
	reconnect := tuiStep(t, m, w.next)
	tuiReplyHello(t, peer, tuiInstance)
	tuiReplyToolCalls(t, peer)
	w.next = tuiStep(t, m, reconnect)
	w.peer, w.sub = peer, tuiSubscribe(t, peer, tuiTreeA, 5, 6)
	w.event(tuiDriverEvent(t, tuiTreeA, tuiRun1, 6, driver.Event{Type: "tool_end", Tool: "read", ToolCallSeq: 4, Text: "replayed result"}))
	tuiViewContains(t, m, "▾ 工具调用 #4 · 开始", "› ▾ 工具调用 #4 · 进度", "replayed result")
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "▸ 工具调用 #4 · 开始", "› ▸ 工具调用 #4 · 进度", "▸ 工具调用 #4 · 结果")
}

func TestCoreTUITurnToolsColdCancelledProcess(t *testing.T) {
	turn := tuiTurn(tuiRun1, 1, 14)
	turn.State = "cancelled"
	turn.Process = localipc.TurnProcessSummary{
		ItemCount: 12, ThinkingBlocks: 1, ToolCalls: 5, ToolProgress: 2, ToolResults: 4,
		Issues: []localipc.TurnProcessIssue{
			{Kind: "error", Count: 1, FirstItemIndex: 2, FirstSeq: 4},
			{Kind: "truncated", Count: 1, FirstItemIndex: 2, FirstSeq: 4},
			{Kind: "unknown", Count: 1, FirstItemIndex: 5, FirstSeq: 7},
		},
	}
	w := tuiOpenToolTurn(t, tuiRoot(tuiTreeA, tuiRun1, turn.State, "", 1, 14), turn)
	m := w.m
	w.sendToolProcess(tuiPress(m, tea.KeyEnter), 14,
		turnTool(2, 0, "thinking", "", "thought detail"),
		turnTool(3, 3, "tool_start", "read", ""),
		turnTool(4, 3, "tool_progress", "read", "partial progress", "error", "truncated"),
		turnTool(5, 0, "tool_start", "read", ""),
		turnTool(6, 0, "tool_progress", "read", "old progress\nmore progress"),
		turnTool(7, 0, "tool_end", "read", "old result", "unknown"),
		turnTool(8, 8, "tool_start", "ask_user", ""),
		turnTool(9, 8, "tool_end", "ask_user", ""),
		turnTool(10, 10, "tool_start", "recall_context", ""),
		turnTool(11, 10, "tool_end", "recall_context", "private query"),
		turnTool(12, 12, "tool_start", "mcp__starscode__recall_context", ""),
		turnTool(13, 12, "tool_end", "mcp__starscode__recall_context", "private answer"))
	tuiViewContains(t, m, "thought detail", "事件 #3 · 未见结果", "事件 #4 · 异常 · 已截断",
		"old progress", "more progress", "事件 #7 · 结果未知", "old result")
	for _, seq := range []int64{3, 4, 8, 9, 10, 11, 12, 13} {
		tuiPress(m, tea.KeyDown)
		if m.output.focus.seq != seq {
			t.Fatalf("focus = %d, want %d", m.output.focus.seq, seq)
		}
		if seq == 3 || seq == 8 || seq == 10 || seq == 12 {
			tuiPress(m, tea.KeyEnter)
		}
	}
	out := tuiAllOutput(m)
	if strings.Count(out, "未见结果") != 1 || strings.Count(out, "关联不确定") != 3 ||
		strings.Count(out, "内容已隐藏") != 2 || strings.Contains(out, "private") || strings.Contains(out, "已完成") ||
		!strings.Contains(out, "partial progress") || !strings.Contains(out, "old result") {
		t.Fatalf("cancelled process lost privacy or linked an old result: %s", out)
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	tuiPress(m, tea.KeyUp)
	tuiViewContains(t, m, "› ▾ 工具调用 #12")
	for m.output.focus.seq != 14 {
		prev := m.output.focus
		tuiPress(m, tea.KeyUp)
		if prev == m.output.focus {
			t.Fatal("could not return to the parent disclosure")
		}
	}
	if tuiPress(m, tea.KeyEnter) != nil || strings.Contains(tuiAllOutput(m), "partial progress") ||
		tuiPress(m, tea.KeyEnter) != nil || !strings.Contains(tuiAllOutput(m), "partial progress") {
		t.Fatal("folding and reopening the parent lost tool state or repeated a read")
	}
}

func TestCoreTUITurnToolFragmentsAndRetry(t *testing.T) {
	turn := tuiTurn(tuiRun1, 1, 6)
	turn.Process = localipc.TurnProcessSummary{ItemCount: 3, ToolCalls: 2, ToolResults: 1}
	w := tuiOpenToolTurn(t, tuiRoot(tuiTreeA, tuiRun1, turn.State, "", 1, 6), turn)
	m := w.m
	read := func(call int64) {
		t.Helper()
		cmd := tuiPress(m, tea.KeyEnter)
		done := make(chan tea.Msg, 1)
		go func() { done <- cmd() }()
		first := turnTool(5, 3, "tool_end", "read", "first ")
		first.ItemIndex, first.TextBytes = 2, 10
		second := turnTool(4, 4, "tool_start", "read", "")
		second.ItemIndex = 1
		cursor := first.NextCursor()
		page := localipc.RootTurnItemsPage{
			TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 6, StartSeq: 1, Section: "process", Next: &cursor,
			Items: []localipc.TurnItem{turnTool(3, 3, "tool_start", "read", ""), second, first},
		}
		req := tuiRequest(t, w.peer, localipc.RootTurnItems)
		tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.RootTurnItemsResult{RootTurnItems: page}})
		req = tuiRequest(t, w.peer, localipc.RootTurnItems)
		if p := req.Params.(localipc.RootTurnItemsParams); p.ItemIndex != 2 || p.Offset != 6 {
			t.Fatalf("wrong continuation: %+v", p)
		}
		first.Text, first.Offset, first.ToolCallSeq = "part", 6, call
		page.Items, page.Next, page.EOF = []localipc.TurnItem{first}, nil, true
		tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.RootTurnItemsResult{RootTurnItems: page}})
		m.Update(<-done)
	}
	read(4)
	tuiViewContains(t, m, "读取执行过程失败")
	if strings.Contains(tuiAllOutput(m), "事件 #5") {
		t.Fatal("invalid fragment published partial process details")
	}
	tuiPress(m, tea.KeyEnter)
	read(3)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "› ▾ 工具调用 #3 · 开始", "▸ 工具调用 #4", "▾ 工具调用 #3 · 结果", "first part")
}

func TestCoreTUITurnToolRejectsConflictingLiveContinuation(t *testing.T) {
	turn := tuiTurn(tuiRun1, 1, 0)
	turn.Process = localipc.TurnProcessSummary{ItemCount: 1, ToolCalls: 1}
	for _, liveFirst := range []bool{false, true} {
		w := tuiOpenToolTurn(t, tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 4), turn)
		m := w.m
		cmd := tuiPress(m, tea.KeyEnter)
		event := tuiDriverEvent(t, tuiTreeA, tuiRun1, 5, driver.Event{Type: "tool_end", Tool: "write", ToolCallSeq: 4})
		if liveFirst {
			w.event(event)
		}
		w.sendToolProcess(cmd, 4, turnTool(4, 4, "tool_start", "read", ""))
		if liveFirst {
			tuiViewContains(t, m, "读取执行过程失败")
		} else {
			tuiSend(t, w.peer, localipc.Event{SubscriptionID: w.sub, Event: event})
			tuiStep(t, m, w.next)
			tuiViewContains(t, m, "工具调用编号与记录不符")
		}
		if strings.Count(tuiAllOutput(m), "工具调用 #4") != 1 {
			t.Fatal("a conflicting live result was paired with a history start")
		}
	}
}
