package tui

import (
	"maps"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func inspectWire(t *testing.T, extra ...string) *tuiSelectionWire {
	t.Helper()
	ctx := tuiTestContext(t)
	conn, peer := tuiPipe(t, ctx)
	ready := make(chan *coreclient.Client, 1)
	go func() {
		c, err := coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: append([]string{localipc.GroupCore, localipc.GroupWorkflows}, extra...)}, nil)
		if err != nil {
			t.Error(err)
		}
		ready <- c
	}()
	starsTestHandshake(t, peer, tuiInstance)
	c := <-ready
	if c == nil {
		t.Fatal("fixture handshake failed")
	}
	m := tuiTestModel(t, ctx, tuiConfig(t, c, CoreTarget{}, nil))
	m.Init()
	m.stars.open, m.stars.client = true, c
	row := starsTestRow(tuiTreeB, "/另一个项目", "completed")
	step := m.openStarsTask(row)
	page := starsTestGraph()
	page.HeadSeq, page.StateSeq = 10, 9
	page.Items[2].Node = &localipc.WorkflowNode{NodeID: "n", TaskID: tuiChild, RunID: tuiRun1, AdmissionSeq: 3, AttemptNo: 1, Status: workflow.NodeFailed}
	page.Items[3].Node = &localipc.WorkflowNode{NodeID: "s", TaskID: tuiTreeB, RunID: tuiRun1, AdmissionSeq: 1, AttemptNo: 1, Status: workflow.NodeCompleted}
	page.Items[4].State = &localipc.WorkflowState{Completed: true, TotalAttempts: 2, RemainingAttempts: 2}
	starsTestSnapshot(t, peer, localipc.WorkflowViewParams{Workspace: row.Workspace, TreeID: row.TreeID}, page)
	tuiStep(t, m, step)
	sub := tuiRequest(t, peer, localipc.WorkflowSubscribe)
	tuiSend(t, peer, localipc.Result{RequestID: sub.RequestID, Value: localipc.WorkflowSubscribeResult{WorkflowSubscription: localipc.WorkflowSubscription{TreeID: tuiTreeB, AfterStateSeq: 9, SubscriptionID: sub.RequestID}}})
	return &tuiSelectionWire{coreModel: m, peer: peer}
}

func inspectNotebookPage(t *testing.T, w *tuiSelectionWire, key rune, section string, offset, next int, items ...localipc.TaskNotebookItem) tea.Msg {
	t.Helper()
	done := runConnectCmd(t, tuiPress(w.coreModel, key))
	b := localipc.TaskNotebookPage{Workspace: "/另一个项目", TreeID: tuiTreeB, HeadSeq: 10, Section: section, Version: 10, Offset: offset, NextOffset: next, Items: items}
	r := connectReply(t, w, localipc.ReadTaskNotebook, localipc.ReadTaskNotebookResult{TaskNotebook: b})
	q := r.Params.(localipc.ReadTaskNotebookParams)
	if q.Workspace != b.Workspace || q.TreeID != b.TreeID || q.HeadSeq != 10 || q.Offset != offset || q.Section != section {
		t.Fatal("wrong notebook cursor", q)
	}
	return <-done
}

func TestStarInspectNotebookCursorAndRevocation(t *testing.T) {
	w := inspectWire(t)
	m := w.coreModel
	one := localipc.TaskNotebookItem{Seq: 1, Version: 1, Kind: "input", Author: "user", Text: "获准正文"}
	two := localipc.TaskNotebookItem{Seq: 2, Version: 2, Kind: "supplement", Author: "user", Text: "追加正文"}
	m.Update(inspectNotebookPage(t, w, 'b', "requirements", 0, 1, one))
	tuiViewContains(t, m, "获准正文", "] 下页")
	for _, key := range []rune{'a', 'm', 'v', tea.KeyF6, tea.KeyEnter} {
		if tuiPress(m, key) != nil || m.stars.controls.panel != nil || m.stars.watch.focus != 0 {
			t.Fatal("read-only detail changed target or entered controls")
		}
	}
	tuiPress(m, tea.KeyEscape)
	m.Update(inspectNotebookPage(t, w, ']', "requirements", 1, 0, two))
	tuiViewContains(t, m, "追加正文", "[ 上页")
	if strings.Contains(m.View().Content, one.Text) {
		t.Fatal("prior page retained")
	}
	m.Update(inspectNotebookPage(t, w, '[', "requirements", 0, 1, one))
	report := localipc.TaskNotebookItem{Seq: 4, Version: 4, Kind: "report", Author: "model", Text: "行星证据"}
	accepted := localipc.TaskNotebookItem{Seq: 6, Version: 6, Kind: "acceptance", Author: "core", Text: "核实依据"}
	m.Update(inspectNotebookPage(t, w, tea.KeyTab, "progress", 0, 0, report, accepted))
	tuiViewContains(t, m, "行星交付", "验收结果", accepted.Text)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "核实依据")
	p := m.stars.watch.inspect
	if len(p.lines) == 0 {
		t.Fatal("expected cached wrapped body")
	}
	m.client, _ = tuiScriptClient(t, m.ctx, nil)
	m.Update(tea.WindowSizeMsg{Width: 45, Height: 12})
	if p.page.items != nil || p.lines != nil || m.stars.watch != nil || strings.Contains(m.View().Content, accepted.Text) {
		t.Fatal("revoked body survived client replacement")
	}
}

func TestStarInspectLateReplyAndSnapshotChange(t *testing.T) {
	w := inspectWire(t)
	m := w.coreModel
	body := localipc.TaskNotebookItem{Seq: 1, Version: 1, Kind: "input", Author: "user", Text: "旧目标私有正文"}
	late := inspectNotebookPage(t, w, 'b', "requirements", 0, 0, body)
	tuiPress(m, tea.KeyEscape)
	m.Update(late)
	if m.stars.watch.inspect != nil || strings.Contains(m.View().Content, body.Text) {
		t.Fatal("closed inspector accepted late response")
	}
	late = inspectNotebookPage(t, w, 'b', "requirements", 0, 0, body)
	watch := m.stars.watch
	v := watch.snapshot
	v.HeadSeq, v.StateSeq = 11, 11
	m.Update(starsWatchMsg{watch: watch, snapshot: v})
	m.Update(late)
	tuiViewContains(t, m, "执行图已更新")
	if strings.Contains(m.View().Content, body.Text) || watch.inspect.page.items != nil || watch.inspect.stop != nil {
		t.Fatal("stale body returned")
	}
	tuiPress(m, tea.KeyEnter)
	if m.stars.controls.panel != nil || watch.detail {
		t.Fatal("stale inspector allowed Enter to fall through")
	}
	tuiPress(m, tea.KeyEscape)
	m.stars.pending = []*starsWrite{{row: watch.row}}
	if cmd := tuiPress(m, 'u'); cmd != nil || m.stars.receipt != nil {
		t.Fatal("graph U reached management receipts or made an unauthorized request")
	}
	tuiViewContains(t, m, "无此读取权限")
	tuiPress(m, tea.KeyEscape)
	if cmd := tuiPress(m, 'd'); cmd != nil {
		t.Fatal("sent workspace query without inspection")
	}
	tuiViewContains(t, m, "inspection")
}

func inspectUsagePage(t *testing.T, w *tuiSelectionWire, offset int64) {
	t.Helper()
	sel := localipc.TurnUsageSelection{ProviderID: "fixture", ModelRef: "fixture/alias", Driver: "native", Role: "general"}
	total := localipc.TurnUsageSummary{Calls: 1, UsageReportedCalls: 1, OutputTokens: new(int64(0)), OutputTokensCalls: 1, TotalTokens: new(int64(9007199254740993)), TotalTokensCalls: 1}
	page := localipc.TurnUsagePage{TreeID: tuiTreeB, RunID: tuiRun1, State: "completed", StartSeq: 1, HeadSeq: 10, Offset: offset, Summary: total, Selection: sel}
	if offset == 0 {
		page.Rows = []localipc.TurnUsageRow{{TaskID: tuiTreeB, AdmissionSeq: 1, StartSeq: 1, Scope: "primary", Selection: &sel}}
		page.NextOffset = 1
	} else {
		page.Rows = []localipc.TurnUsageRow{{TaskID: tuiChild, ParentTaskID: tuiTreeB, ParentAdmissionSeq: 1, AdmissionSeq: 3, StartSeq: 4, Scope: "primary", Selection: &sel, FirstCallSeq: 5,
			Call: &localipc.ModelUsageKey{ProviderID: "fixture", ModelRef: "fixture/alias", ModelID: "actual", Purpose: "workflow"}, Summary: total}}
	}
	req := connectReply(t, w, localipc.TurnUsage, localipc.TurnUsageResult{TurnUsage: page})
	if req.Params != (localipc.TurnUsageParams{Workspace: "/另一个项目", TreeID: tuiTreeB, RunID: tuiRun1, HeadSeq: 10, Offset: offset}) {
		t.Fatal("usage was not pinned to the turn", req)
	}
}

func TestStarInspectInvocationFailureAndUsage(t *testing.T) {
	w := inspectWire(t, localipc.GroupProfiles)
	m := w.coreModel
	done := runConnectCmd(t, tuiPress(m, 'h'))
	const at = "2026-01-01T00:00:00Z"
	h := localipc.TaskHistoryPage{TreeID: tuiTreeB, TaskID: tuiChild, HeadSeq: 10, AdmissionSeq: new(int64(3)), NextBeforeSeq: 3, NextAfterSeq: 10, Records: []localipc.TaskHistoryRecord{
		{Seq: 3, At: at, Type: "task.admitted", RunID: tuiRun1, AdmissionSeq: 3, Input: &localipc.HistoryInput{Kind: "delegation", State: "recorded", Text: "read", Bytes: 4}},
		{Seq: 6, At: at, Type: "tool_start", RunID: tuiRun1, AdmissionSeq: 3, Tool: "read", Text: "must not display raw arguments"},
		{Seq: 7, At: at, Type: "tool_end", RunID: tuiRun1, AdmissionSeq: 3, Tool: "read", Text: "authorized result"},
		{Seq: 8, At: at, Type: "task_end", RunID: tuiRun1, AdmissionSeq: 3, State: "failed", Failure: providerapi.NewFailure("response_invalid"), PlanetFailure: &localipc.PlanetFailure{Version: 1, Reason: "output_truncated", CallSeq: 5, MaxOutputTokens: 400, OutputTokens: new(int64(0)), CheckToolEffects: true}},
	}}
	r := connectReply(t, w, localipc.TaskHistory, localipc.TaskHistoryResult{TaskHistory: h})
	q := r.Params.(localipc.TaskHistoryParams)
	if q.Workspace != "/另一个项目" || q.TreeID != h.TreeID || q.HeadSeq != 10 || q.TaskID != tuiChild || *q.AdmissionSeq != 3 || *q.AfterSeq != 2 || !q.IncludePlanetFailure {
		t.Fatal("wrong invocation", q)
	}
	inspectUsagePage(t, w, 0)
	inspectUsagePage(t, w, 1)
	m.Update(<-done)
	tuiViewContains(t, m, "执行 #3", "工具调用", "输出截断", "fixture/actual")
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	if strings.Contains(m.View().Content, "must not display") {
		t.Fatal("tool arguments visible")
	}
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyEnd)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "输出上限 400", "输出 0", "推理 未知", "先核实工具实际效果", "fixture/actual")
	done = runConnectCmd(t, tuiPress(m, 'u'))
	inspectUsagePage(t, w, 0)
	m.Update(<-done)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "9007199254740993", "输出 0 tokens", "缓存读 未知")
	done = runConnectCmd(t, tuiPress(m, ']'))
	inspectUsagePage(t, w, 1)
	m.Update(<-done)
	tuiViewContains(t, m, "行星 #3", "fixture/actual", "实例额度")
	if strings.Count(m.View().Content, "整轮汇总") != 1 {
		t.Fatal("summary accumulated over pages")
	}
}

func TestStarInspectDiffSelectionAndNarrowScreen(t *testing.T) {
	w := inspectWire(t, localipc.GroupInspection)
	m := w.coreModel
	m.motion.plain = true
	id := strings.Repeat("d", 64)
	page := localipc.WorkspaceDiffPage{Staged: []localipc.DiffEntry{}, Unstaged: []localipc.DiffEntry{{Status: "M", Path: "src/main.go", EntryID: id}}, Untracked: []string{"notes.md"}, Truncated: true}
	fetch := func(key rune) {
		t.Helper()
		done := runConnectCmd(t, tuiPress(m, key))
		r := connectReply(t, w, localipc.WorkspaceDiff, localipc.WorkspaceDiffResult{WorkspaceDiff: page})
		q := r.Params.(localipc.WorkspaceDiffParams)
		if q.Workspace != "/另一个项目" || (page.Preview != nil) != (q.EntryID == id) {
			t.Fatal("unexpected workspace/entry", q)
		}
		m.Update(<-done)
	}
	fetch('d')
	tuiViewContains(t, m, "全目录差异", "/另一个项目", "清单已截断", "无法判断本任务归属", "未跟踪", "src/main.go")
	page.Preview = &localipc.DiffPreview{EntryID: id, Kind: "text", Text: "+\x1b[31m文本\u202e\n" + strings.Repeat("+测试新增行\n", 100) + "+最后一行"}
	page.Staged = []localipc.DiffEntry{{Path: "other", Status: "A"}}
	fetch(tea.KeyEnter)
	tuiViewContains(t, m, "src/main.go", "文本")
	m.Update(tea.WindowSizeMsg{Width: 18, Height: 7})
	tuiPress(m, tea.KeyEnd)
	tuiViewContains(t, m, "最后一行")
	for _, width := range []int{18, 35, 106, 135} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 7})
		tuiPress(m, tea.KeyHome)
		text := m.View().Content
		if strings.ContainsAny(text, "\u202e\x1b") || strings.Count(text, "\n") >= m.height || m.motion.scheduled {
			t.Fatal("unsafe or moving plain view", text)
		}
		for _, line := range strings.Split(text, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatal("overflow", line)
			}
		}
	}
	page.Preview = nil
	fetch(tea.KeyEscape)
	if strings.Contains(m.View().Content, "最后一行") || m.stars.watch.inspect.focus != 1 {
		t.Fatal("Back retained the preview or lost the selected entry after reordering")
	}
	if strings.Contains(inspectBody("+ api_key=privatefixture"), "privatefixture") {
		t.Fatal("secret in preview")
	}
}

func TestStarInspectStarHistoryPinsPhysicalHead(t *testing.T) {
	w := inspectWire(t)
	m := w.coreModel
	watch := m.stars.watch
	state := watch.snapshot.Items["state"].State
	state.Completed, state.RunID = false, tuiRun1
	tuiPress(m, tea.KeyTab)
	done := runConnectCmd(t, tuiPress(m, 'h'))
	page := starsTestGraph()
	page.HeadSeq, page.StateSeq = 14, 9
	page.Items, page.NextAfterKey = page.Items[:1], "edge/e"
	query := localipc.WorkflowViewParams{Workspace: watch.row.Workspace, TreeID: tuiTreeB}
	starsTestSnapshot(t, w.peer, query, page)
	h := localipc.TaskHistoryPage{TreeID: tuiTreeB, TaskID: tuiTreeB, HeadSeq: 14, AdmissionSeq: new(int64(1)), NextBeforeSeq: 1, NextAfterSeq: 14, Records: []localipc.TaskHistoryRecord{
		{Seq: 1, AdmissionSeq: 1, At: tuiTurnTime, RunID: tuiRun1, Type: "run.started", Input: &localipc.HistoryInput{Kind: "user", State: "withheld"}},
		{Seq: 3, AdmissionSeq: 1, At: tuiTurnTime, RunID: tuiRun1, Type: "child.admitted", Child: &localipc.LineageEntry{TaskID: tuiChild, AdmissionSeq: 3}},
		{Seq: 13, AdmissionSeq: 1, At: tuiTurnTime, RunID: tuiRun1, Type: "delta", Text: "本轮新输出"},
	}}
	r := connectReply(t, w, localipc.TaskHistory, localipc.TaskHistoryResult{TaskHistory: h})
	q := r.Params.(localipc.TaskHistoryParams)
	if q.HeadSeq != 14 || q.TaskID != tuiTreeB || *q.AdmissionSeq != 1 || *q.AfterSeq != 0 || q.IncludePlanetFailure {
		t.Fatal("star cursor does not cover latest output", q)
	}
	m.Update(<-done)
	tuiViewContains(t, m, "恒星开始", "子任务 #3", "截至 #14")
	tuiPress(m, tea.KeyEnd)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "本轮新输出", "恒星 s · 尝试 #1")
	done = runConnectCmd(t, tuiPress(m, tea.KeyTab))
	h.AdmissionSeq = nil
	r = connectReply(t, w, localipc.TaskHistory, localipc.TaskHistoryResult{TaskHistory: h})
	q = r.Params.(localipc.TaskHistoryParams)
	if q.AdmissionSeq != nil || q.HeadSeq != 14 || q.AfterSeq != nil || q.BeforeSeq != nil {
		t.Fatal("all invocations lost the fixed head", q)
	}
	m.Update(<-done)
	tuiViewContains(t, m, "历次执行")
	if len(watch.inspect.page.details) != 0 {
		t.Fatal("current attempt metadata leaked into other executions")
	}
	tuiPress(m, tea.KeyDown)
	done = runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	child := localipc.TaskHistoryPage{TreeID: tuiTreeB, TaskID: tuiChild, HeadSeq: 14, AdmissionSeq: new(int64(3)), NextBeforeSeq: 3, NextAfterSeq: 14,
		Records: []localipc.TaskHistoryRecord{{Seq: 3, AdmissionSeq: 3, RunID: tuiRun1, At: tuiTurnTime, Type: "task.admitted", Input: &localipc.HistoryInput{Kind: "delegation", State: "unrecorded"}}}}
	r = connectReply(t, w, localipc.TaskHistory, localipc.TaskHistoryResult{TaskHistory: child})
	q = r.Params.(localipc.TaskHistoryParams)
	if q.HeadSeq != 14 || q.TaskID != tuiChild || *q.AdmissionSeq != 3 {
		t.Fatal("lost child invocation", q)
	}
	m.Update(<-done)
	tuiViewContains(t, m, "行星准入")
	done = runConnectCmd(t, tuiPress(m, 'r'))
	page.StateSeq = 12
	starsTestSnapshot(t, w.peer, query, page)
	m.Update(<-done)
	tuiViewContains(t, m, "树头或游标已变化")
	if watch.inspect.page.items != nil || watch.focus != 1 || watch.snapshot.HeadSeq != 10 {
		t.Fatal("inconsistent graph interleaved with execution details")
	}
}

func TestStarInspectHistoryEmptyPageAndLongInput(t *testing.T) {
	w := inspectWire(t)
	m := w.coreModel
	first, tail := strings.Repeat("长", 3000), "最后一段"
	h := localipc.TaskHistoryPage{TreeID: tuiTreeB, TaskID: tuiChild, AdmissionSeq: new(int64(3)), HeadSeq: 10, NextBeforeSeq: 3, NextAfterSeq: 4, HasMore: true,
		Records: []localipc.TaskHistoryRecord{{Seq: 3, AdmissionSeq: 3, At: tuiTurnTime, RunID: tuiRun1, Type: "task.admitted", Input: &localipc.HistoryInput{Kind: "delegation", State: "truncated", Bytes: len(first + tail)}}}}
	history := func(key rune, page localipc.TaskHistoryPage) localipc.TaskHistoryParams {
		t.Helper()
		done := runConnectCmd(t, tuiPress(m, key))
		r := connectReply(t, w, localipc.TaskHistory, localipc.TaskHistoryResult{TaskHistory: page})
		m.Update(<-done)
		return r.Params.(localipc.TaskHistoryParams)
	}
	history('h', h)
	tuiViewContains(t, m, "归档已截断")
	empty := h
	empty.NextBeforeSeq, empty.NextAfterSeq, empty.Records = 5, 8, nil
	if q := history(']', empty); q.AfterSeq == nil || *q.AfterSeq != 4 || q.BeforeSeq != nil {
		t.Fatal("wrong newer cursor", q)
	}
	tuiViewContains(t, m, "本页无匹配记录", "[ 更早", "] 更晚")
	if q := history('[', h); q.BeforeSeq == nil || *q.BeforeSeq != 5 || q.AfterSeq != nil {
		t.Fatal("wrong earlier cursor", q)
	}
	input := func(key rune, offset int, text string, eof bool) {
		t.Helper()
		done := runConnectCmd(t, tuiPress(m, key))
		r := connectReply(t, w, localipc.HistoryInputRead, localipc.HistoryInputReadResult{Text: text, NextOffset: offset + len(text), EOF: eof})
		if r.Params != (localipc.HistoryInputReadParams{Workspace: "/另一个项目", TreeID: tuiTreeB, RunID: tuiRun1, TaskID: tuiChild, AdmissionSeq: 3, HeadSeq: 10, Offset: offset}) {
			t.Fatal("wrong chunk identity", r.Params)
		}
		m.Update(<-done)
	}
	input(tea.KeyEnter, 0, first, false)
	tuiViewContains(t, m, "归档已截断", "] 下页")
	input(']', len(first), tail, true)
	tuiViewContains(t, m, tail, "[ 上页")
	input('[', 0, first, false)
	tuiViewContains(t, m, "] 下页")
}

func TestStarInspectTurnDiff(t *testing.T) {
	w := inspectWire(t)
	m := w.coreModel
	if tuiPress(m, 'd') != nil {
		t.Fatal("workspace inspection was not offered")
	}
	tuiViewContains(t, m, "Tab 轮次差异")
	done := runConnectCmd(t, tuiPress(m, tea.KeyTab))
	turn := tuiTurn(tuiRun1, 1, 10)
	turn.Input = nil
	turns := localipc.RootTurnsPage{TreeID: tuiTreeB, HeadSeq: 10, Turns: []localipc.ConversationTurn{turn}}
	r := connectReply(t, w, localipc.RootTurns, localipc.RootTurnsResult{RootTurns: turns})
	if r.Params != (localipc.RootTurnsParams{Workspace: "/另一个项目", TreeID: tuiTreeB, HeadSeq: 10}) {
		t.Fatal("wrong turn list", r.Params)
	}
	m.Update(<-done)
	tuiViewContains(t, m, "选择轮次", tuiRun1)
	diff := func(key rune, page localipc.CheckpointPage, entry string) {
		t.Helper()
		done := runConnectCmd(t, tuiPress(m, key))
		c := localipc.CheckpointReply{Method: localipc.TurnDiff, TreeID: tuiTreeB, RunID: tuiRun1, HeadSeq: 10, Diff: &page}
		r := connectReply(t, w, localipc.TurnDiff, localipc.CheckpointResult{Checkpoint: c})
		if r.Params != (localipc.CheckpointParams{Workspace: "/另一个项目", TreeID: tuiTreeB, RunID: tuiRun1, HeadSeq: 10, Offset: page.Offset, EntryID: entry}) {
			t.Fatal("wrong turn diff cursor", r.Params)
		}
		m.Update(<-done)
	}
	diff(tea.KeyEnter, localipc.CheckpointPage{Kind: "git", NextOffset: 1, Entries: []localipc.CheckpointEntry{{Path: "first.go", Status: "M"}}}, "")
	tuiViewContains(t, m, "first.go", "可能含其他进程写入", "] 下页")
	id := strings.Repeat("a", 64)
	page := localipc.CheckpointPage{Kind: "git", Offset: 1, Entries: []localipc.CheckpointEntry{{Path: "second.go", Status: "M", EntryID: id}}}
	diff(']', page, "")
	tuiViewContains(t, m, "second.go", "[ 上页")
	page.Preview = &localipc.DiffPreview{EntryID: id, Kind: "text", Text: "+second line"}
	diff(tea.KeyEnter, page, id)
	tuiViewContains(t, m, "轮次 #1", "second.go", "+second line", "可能含其他进程写入")
}

func TestStarInspectVersionAcceptanceAndMotion(t *testing.T) {
	w := inspectWire(t)
	m := w.coreModel
	watch := m.stars.watch
	v := watch.snapshot
	st := v.Items["state"].State
	st.Completed = false
	st.CompleteRequested = true
	st.Acceptance = &localipc.WorkflowAcceptance{Verified: 1}
	if starsGraphStatus(v) != "正在汇总" {
		t.Fatal("finish request counted as completion")
	}
	st.Completed, st.CompleteRequested = true, false
	if starsGraphStatus(v) != "已完成 · 已核实" {
		t.Fatal("verified status missing")
	}
	st.StrictAcceptance = true
	st.Acceptance = &localipc.WorkflowAcceptance{Verified: 1, Unverified: 1, AcceptedGaps: true}
	if starsGraphStatus(v) != "已完成 · 有待验证" {
		t.Fatal("accepting gaps erased them")
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	tuiViewContains(t, m, " │ ", "已接受缺口", "有待验证", "行星 n ← s")
	st.Acceptance = &localipc.WorkflowAcceptance{Verified: 1, Unverified: 1, Failed: 1}
	if starsGraphStatus(v) != "已完成 · 验收未通过" {
		t.Fatal("failure did not take precedence")
	}
	st.Acceptance = nil
	if starsGraphStatus(v) != "已完成" {
		t.Fatal("invented verification")
	}
	m.motion.enabled = true
	m.motion.plain = false
	g := v.Items["graph"].Graph
	g.Edges = append(g.Edges, workflow.Edge{EdgeID: "out", From: "n", To: "s", Kind: workflow.Artifact, OutputPort: "result", InputPort: "source"}, workflow.Edge{EdgeID: "back", Kind: workflow.Rework, From: "s", To: "n"})
	v.Items["edge/out"] = localipc.WorkflowItem{Edge: &localipc.WorkflowEdge{EdgeID: "out", Traversed: true}}
	v.Items["edge/back"] = localipc.WorkflowItem{Edge: &localipc.WorkflowEdge{EdgeID: "back", RemainingReworks: 1}}
	a, b := v.Items["node/n"].Node, v.Items["node/s"].Node
	o := workflow.Output{PortID: "result", Modality: "text", TypeID: "text", SHA256: strings.Repeat("b", 64), Bytes: 14}
	a.Valid, a.OutputAttemptNo, a.Outputs = true, 1, []workflow.Output{o}
	b.Inputs = []workflow.Input{{NodeID: "n", OutputPort: "result", InputPort: "source", AttemptNo: 1, SHA256: o.SHA256, Bytes: o.Bytes, Modality: o.Modality, TypeID: o.TypeID}}
	if !strings.Contains(starVersionLines(v, b)[0], "来源有效") {
		t.Fatal("published version not visible")
	}
	next := v
	next.Items = maps.Clone(v.Items)
	n := *a
	n.AttemptNo, n.OutputAttemptNo = 2, 2
	next.Items["node/n"] = localipc.WorkflowItem{Node: &n}
	next.Items["edge/back"] = localipc.WorkflowItem{Edge: &localipc.WorkflowEdge{EdgeID: "back", Traversed: true, Reworks: 1}}
	m.markStarChanges(watch, next)
	if !watch.changed["n"] || watch.changed["s"] || !watch.changedEdges["out"] || !watch.changedEdges["back"] || m.motion.starFrames != coreChangeFrames || !strings.Contains(starVersionLines(next, b)[0], "来源版本已失效") {
		t.Fatal("same digest reused a prior attempt")
	}
	watch.snapshot = next
	m.scheduleMotion()
	for range coreChangeFrames {
		m.Update(m.motion.ticket)
	}
	if m.motion.scheduled {
		t.Fatal("ended workflow kept ticking")
	}
	st.Completed, st.RunID, st.InFlight = false, tuiRun1, "n"
	n.Status, b.Status = workflow.NodeRunning, workflow.NodeRunning
	if starRunningNode(next) != "n" || m.scheduleMotion() == nil {
		t.Fatal("missing running marker")
	}
	tuiViewContains(t, m, "等待节点")
	n.Status, n.InteractionID = workflow.NodeWaiting, "11"
	m.Update(m.motion.ticket)
	if m.motion.scheduled || starsGraphStatus(next) != "待审批" {
		t.Fatal("approval still ticking")
	}
}
