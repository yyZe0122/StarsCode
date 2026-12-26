package tui

import (
	"context"
	"net"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func starsTestClient(t *testing.T, ctx context.Context, instance string) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := tuiPipe(t, ctx)
	done := make(chan *coreclient.Client, 1)
	go func() {
		c, err := coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: []string{localipc.GroupCore}, OptionalCapabilities: []string{localipc.GroupWorkflows}}, nil)
		if err != nil {
			t.Error(err)
		}
		done <- c
	}()
	starsTestHandshake(t, peer, instance)
	c := <-done
	t.Cleanup(func() { _ = c.Close() })
	return c, peer
}

func starsTestHandshake(t *testing.T, peer net.Conn, instance string) {
	t.Helper()
	hello := tuiRead(t, peer).(localipc.Hello)
	tuiSend(t, peer, localipc.HelloAck{Major: hello.Major, Minor: hello.Minor, Mode: localipc.ModePersistent, InstanceID: instance, Capabilities: hello.Capabilities})
}

func starsTestModel(t *testing.T) (*coreModel, net.Conn) {
	t.Helper()
	ctx := tuiTestContext(t)
	c, peer := starsTestClient(t, ctx, tuiInstance)
	m := tuiTestModel(t, ctx, tuiConfig(t, c, CoreTarget{}, nil))
	if m.Init() != nil {
		t.Fatal("blank Agent started a task")
	}
	return m, peer
}

func starsTestRow(tree, workspace, status string) localipc.WorkflowSessionSummary {
	key := tree + tree
	r := localipc.WorkflowSessionSummary{TreeID: tree, Workspace: workspace, WorkspaceKey: key,
		WorkspaceProject: localipc.WorkspaceProject{ProjectID: key, ProjectRoot: workspace},
		HeadSeq:          5, UpdatedAt: "2026-01-01T00:00:00Z", Status: status, Title: "校对 " + workspace, WorkflowName: "审查"}
	if status == "archived" {
		r.Status, r.ArchivedAt = "completed", r.UpdatedAt
	}
	return r
}

func starsTestPage(t *testing.T, peer net.Conn, view, after, next string, rows ...localipc.WorkflowSessionSummary) {
	t.Helper()
	req := tuiRequest(t, peer, localipc.ListWorkflowSessions)
	if req.Params != (localipc.ListWorkflowSessionsParams{View: view, AfterID: after, Limit: localipc.WorkspaceIndexLimit}) {
		t.Fatalf("query %+v", req)
	}
	if rows == nil {
		rows = []localipc.WorkflowSessionSummary{}
	}
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.WorkflowSessionsPage{WorkflowSessions: rows, NextAfterID: next}})
}

func TestCoreStarsRoleTabNavigationAndMotion(t *testing.T) {
	w := openChainWire(t, localipc.ModePersistent)
	m := w.m
	m.motion.enabled, m.motion.plain = true, false
	tuiPress(m, '3')
	if !m.waiting() || !m.motion.scheduled {
		t.Fatal("role directory read did not start visible feedback")
	}
	start := m.waitMark()
	for range 2 {
		m.Update(m.motion.ticket)
	}
	if start == m.waitMark() || !strings.Contains(m.View().Content, m.waitMark()) {
		t.Fatal("role directory feedback did not advance")
	}
	tuiPress(m, '2')
	if m.starProfiles.panel != nil || m.stars.chains.panel != w.panel || m.waiting() {
		t.Fatal("switching back while reading lost the chain page or left it busy")
	}
	tuiPress(m, '3')
	tuiPress(m, '1')
	if m.starProfiles.panel != nil || m.stars.chains.panel != nil || !m.stars.open {
		t.Fatal("role directory did not return to tasks")
	}
	tuiPress(m, '3')
	tuiPress(m, tea.KeyF4)
	if m.starProfiles.panel != nil || m.stars.open || m.input.Value() != "普通 Agent 草稿" {
		t.Fatal("F4 from the role directory did not restore the chat draft")
	}
}

func TestCoreStarsCrossProjectPagesAndChat(t *testing.T) {
	m, peer := starsTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 10})
	root := tuiRoot(tuiGrandA, tuiRun1, "completed", strings.Repeat("内容\n", 50), 1, 4)
	m.replaceRoot(root)
	m.refresh(true)
	m.viewport.offset = 2
	m.input.SetValue("保留草稿")
	draft, anchor, gen := m.draftKey, m.viewport.offset, m.gen
	done := runConnectCmd(t, tuiPress(m, tea.KeyF4))
	a, b, c := starsTestRow(tuiTreeA, m.cfg.Workspace, "running"), starsTestRow(tuiTreeB, "/乙", "needs_decision"), starsTestRow(tuiChild, "/丙", "waiting")
	a.Title = "当前项目"
	a.PinnedAt = a.UpdatedAt
	c.PinnedAt = c.UpdatedAt
	starsTestPage(t, peer, "active", "", a.TreeID, a)
	starsTestPage(t, peer, "active", a.TreeID, "", b, c)
	m.Update(<-done)
	if m.stars.current().TreeID != b.TreeID {
		t.Fatal("pending row lost to page-one pin")
	}
	tuiViewContains(t, m, "待办 2", "待决策", "待回应")
	tuiPress(m, 'n')
	if m.stars.current().TreeID != c.TreeID {
		t.Fatal("N did not advance")
	}
	tuiPress(m, 'w')
	if m.stars.current().TreeID != a.TreeID || len(m.stars.shown) != 1 {
		t.Fatal("project filter")
	}
	m.stars.rows[0].ProjectRoot, m.stars.rows[2].ProjectRoot = "/主项目", "/主项目"
	m.filterStars()
	if len(m.stars.shown) != 2 {
		t.Fatal("project filter dropped sibling worktree")
	}
	tuiPress(m, 'w')
	tuiPress(m, '/')
	m.Update(tea.PasteMsg{Content: "乙"})
	m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	if len(m.stars.shown) != 0 {
		t.Fatal("search shortcut escaped its editor")
	}
	tuiPress(m, tea.KeyBackspace)
	tuiPress(m, tea.KeyEnter)
	if len(m.stars.shown) != 1 || m.stars.current().TreeID != b.TreeID {
		t.Fatal("search missed the second page")
	}
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, 'f')
	if len(m.stars.shown) != 2 {
		t.Fatal("todo filter")
	}
	done = runConnectCmd(t, tuiPress(m, tea.KeyTab))
	h1, h2 := starsTestRow(tuiTreeA, "/甲", "completed"), starsTestRow(tuiTreeB, "/乙", "terminated")
	starsTestPage(t, peer, "ended", "", h1.TreeID, h1)
	m.Update(<-done)
	done = runConnectCmd(t, tuiPress(m, 'm'))
	starsTestPage(t, peer, "ended", h1.TreeID, "", h2)
	m.Update(<-done)
	if len(m.stars.shown) != 2 || m.stars.after != "" {
		t.Fatal("history pagination")
	}
	tuiPress(m, tea.KeyDown)
	done = runConnectCmd(t, tuiPress(m, 'r'))
	starsTestPage(t, peer, "ended", "", h1.TreeID, h1)
	starsTestPage(t, peer, "ended", h1.TreeID, "", h2)
	m.Update(<-done)
	if m.stars.current().TreeID != h2.TreeID {
		t.Fatal("refresh lost selection on the second history page")
	}
	done = runConnectCmd(t, tuiPress(m, tea.KeyRight))
	starsTestPage(t, peer, "archived", "", "", starsTestRow(tuiTreeB, "/乙", "archived"))
	late := <-done
	tuiPress(m, tea.KeyF4)
	m.Update(late)
	if m.stars.open || m.stars.rows != nil || m.input.Value() != "保留草稿" || m.gen != gen || m.root.TreeID != root.TreeID ||
		m.draftKey != draft || m.viewport.offset != anchor || m.cfg.Workspace != a.Workspace {
		t.Fatal("late list replaced Agent state")
	}
	tuiViewContains(t, m, "F4 群星", "待办 2", "运行 1")
}

func TestCoreStarsRedactsListSearchAndWriteTarget(t *testing.T) {
	m, peer := starsTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 20})
	row := starsTestRow(tuiTreeB, "/password=projectCanary/baseCanary", "completed")
	row.Title, row.WorkflowName = "校对 password=titleCanary", "Bearer workflowCanary"
	starsTestList(t, m, peer, tuiPress(m, tea.KeyF4), "active")
	starsTestList(t, m, peer, tuiPress(m, tea.KeyTab), "ended", row)
	check := func(where string) {
		t.Helper()
		view := ansi.Strip(m.View().Content)
		if strings.Contains(view, "Canary") || !strings.Contains(view, "疑似凭据") {
			t.Errorf("%s did not mask complete fields", where)
		}
	}
	check("list")
	tuiPress(m, '/')
	m.Update(tea.PasteMsg{Content: "Bearer " + strings.Repeat("x", 60) + "searchCanary"})
	m.Update(tea.WindowSizeMsg{Width: 24, Height: 12})
	check("scrolled search editor")
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 20})
	tuiPress(m, tea.KeyEnter)
	check("applied filter")
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, 'a')
	check("archive confirmation")
	tuiPress(m, tea.KeyRight)
	done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	req := tuiRequest(t, peer, localipc.SetRootArchived)
	if req.Params.(localipc.SetRootArchivedParams).Workspace != row.Workspace {
		t.Fatal("display redaction changed the target workspace")
	}
	tuiSend(t, peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeRunUnresolved})
	m.Update(<-done)
	tuiPress(m, 'u')
	tuiViewContains(t, m, row.TreeID, req.RequestID)
	check("original receipt")
}

func TestCoreStarsWorkflowTurnCannotSendOrHandoff(t *testing.T) {
	root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 4)
	root.TreeKind = localipc.TreeKindWorkflow
	w := tuiOpenFeatureView(t, root, 80, 20)
	m := w.m
	event := tuiEvent(t, tuiTreeA, 5, "run.started", coreEventData{RunID: tuiRun2, Selection: root.Selection})
	w.event(event)
	if m.root.TreeKind != localipc.TreeKindWorkflow || m.root.RunID != tuiRun2 ||
		olderCoreTurn(m.root, localipc.RootViewSnapshot{}, tuiRun1, "completed").TreeKind != localipc.TreeKindWorkflow {
		t.Fatal("workflow identity lost across turns")
	}
	w.event(tuiEvent(t, tuiTreeA, 6, "run.finished", coreEventData{RunID: tuiRun2, State: "completed"}))
	m.input.SetValue("不能发送")
	if cmd := tuiPress(m, tea.KeyEnter); cmd != nil || m.work != nil || m.input.Value() != "不能发送" || m.handoffBoundary() {
		t.Fatal("ordinary turn on workflow")
	}
	if cmd := tuiPress(m, tea.KeyF7); cmd != nil || m.handoffInfo != nil {
		t.Fatal("workflow handoff")
	}
	if cmd := tuiSelectionSlash(m, "/stars"); cmd != nil || !m.stars.open || m.input.Value() != "" {
		t.Fatal("slash escaped to chat")
	}
	tuiViewContains(t, m, "未授予 workflows")
	tuiPress(m, tea.KeyF4)
	if m.stars.open || m.root.TreeKind != localipc.TreeKindWorkflow {
		t.Fatal("lost workflow after return")
	}
}

func starsTestGraph() localipc.WorkflowPage {
	n := driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: "n", Revision: tuiTreeA + tuiTreeA}
	s := driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: "s", Revision: tuiTreeB + tuiTreeB}
	g := workflow.ExecutionGraph{
		Nodes:    []workflow.Node{{NodeID: "n", Kind: workflow.Planet, ProfileRef: &n, Required: new(true), MaxRetries: new(0)}, {NodeID: "s", Kind: workflow.Star, ProfileRef: &s}},
		Profiles: []workflow.ExecutionProfile{{Ref: n, Kind: workflow.Planet, Role: "general", Mode: driver.Agent, Worktree: "inherit"}, {Ref: s, Kind: workflow.Star, Role: "general", Mode: driver.Agent, Worktree: "inherit"}},
		Edges:    []workflow.Edge{{EdgeID: "e", Kind: workflow.Delegate, From: "s", To: "n"}}, TerminalIDs: []string{"n"}, Limits: workflow.Limits{MaxTotalAttempts: 4},
	}
	return localipc.WorkflowPage{TreeID: tuiTreeB, HeadSeq: 6, StateSeq: 4, Items: []localipc.WorkflowItem{
		{Key: "edge/e", Edge: &localipc.WorkflowEdge{EdgeID: "e", Traversed: true}}, {Key: "graph", Graph: &g},
		{Key: "node/n", Node: &localipc.WorkflowNode{NodeID: "n", Status: workflow.NodeRunning, AttemptNo: 1}},
		{Key: "node/s", Node: &localipc.WorkflowNode{NodeID: "s", Status: workflow.NodeRunning, AttemptNo: 1}},
		{Key: "state", State: &localipc.WorkflowState{RunID: tuiRun1, TotalAttempts: 2, RemainingAttempts: 2}},
	}}
}

func starsTestSnapshot(t *testing.T, peer net.Conn, p localipc.WorkflowViewParams, page localipc.WorkflowPage) {
	t.Helper()
	r := tuiRequest(t, peer, localipc.WorkflowView)
	if r.Params != p {
		t.Fatalf("page params %+v", r.Params)
	}
	tuiSend(t, peer, localipc.Result{RequestID: r.RequestID, Value: localipc.WorkflowViewResult{WorkflowView: page}})
}

func starsTestSubscribe(t *testing.T, peer net.Conn, after int64) string {
	t.Helper()
	r := tuiRequest(t, peer, localipc.WorkflowSubscribe)
	if r.Params != (localipc.WorkflowSubscribeParams{TreeID: tuiTreeB, Workspace: "/乙", AfterStateSeq: after}) {
		t.Fatal("wrong graph cursor", r)
	}
	tuiSend(t, peer, localipc.Result{RequestID: r.RequestID, Value: localipc.WorkflowSubscribeResult{WorkflowSubscription: localipc.WorkflowSubscription{TreeID: tuiTreeB, AfterStateSeq: after, SubscriptionID: r.RequestID}}})
	return r.RequestID
}

func TestCoreStarsGraphGapAndReconnect(t *testing.T) {
	m, peer := starsTestModel(t)
	done := runConnectCmd(t, tuiSelectionSlash(m, "/stars"))
	row := starsTestRow(tuiTreeB, "/乙", "running")
	starsTestPage(t, peer, "active", "", "", row)
	m.Update(<-done)
	step := tuiPress(m, tea.KeyEnter)
	w := m.stars.watch
	first := localipc.WorkflowViewParams{Workspace: row.Workspace, TreeID: row.TreeID}
	page := starsTestGraph()
	left, right := page, page
	left.Items, left.NextAfterKey, right.Items = page.Items[:3], "node/n", page.Items[3:]
	starsTestSnapshot(t, peer, first, left)
	if _, _, _, ok := m.starsTask(); ok {
		t.Fatal("partial graph became actionable")
	}
	starsTestSnapshot(t, peer, localipc.WorkflowViewParams{Workspace: row.Workspace, TreeID: row.TreeID, HeadSeq: 6, AfterKey: "node/n"}, right)
	step = tuiStep(t, m, step)
	sub := starsTestSubscribe(t, peer, 4)
	tuiViewContains(t, m, "行星 n ← s", "恒星 s")
	m.stars.pending = []*starsWrite{{row: row}}
	if _, _, _, ok := m.starsTask(); ok {
		t.Fatal("pending management write left graph actionable")
	}
	tuiViewContains(t, m, "行星 n ← s")
	m.stars.pending = nil
	m.motion.enabled = true
	page.Items[2].Node.Status = workflow.NodeFailed
	tuiSend(t, peer, localipc.WorkflowDeltaFrame{SubscriptionID: sub, WorkflowDelta: localipc.WorkflowDelta{
		TreeID: tuiTreeB, PrevStateSeq: 4, StateSeq: 7, Changes: []localipc.WorkflowItem{page.Items[2]},
	}})
	step = m.receiveStarsWatch(step().(starsWatchMsg))
	if m.motion.starFrames == 0 || !w.changed["n"] || w.changed["s"] {
		t.Fatal("highlight must follow the changed node only")
	}
	m.motion.enabled = false
	m.motion.reset()
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "尝试 1", "分派 · s → n")
	tuiPress(m, tea.KeyTab)
	tuiSend(t, peer, localipc.WorkflowDeltaFrame{SubscriptionID: sub, WorkflowDelta: localipc.WorkflowDelta{
		TreeID: tuiTreeB, PrevStateSeq: 8, StateSeq: 9, Changes: []localipc.WorkflowItem{page.Items[4]},
	}})
	page.HeadSeq, page.StateSeq = 12, 10
	page.Items[4].State.RunID = tuiRun2
	starsTestSnapshot(t, peer, first, page)
	step = tuiStep(t, m, step)
	starsTestSubscribe(t, peer, 10)
	if got, v, n, ok := m.starsTask(); !ok || got.Workspace != row.Workspace || v.StateSeq != 10 || v.Items["state"].State.RunID != tuiRun2 || n.NodeID != "s" || !w.detail {
		t.Fatal("resync moved node focus, lost identity or kept a stale graph")
	}
	conn, next := tuiPipe(t, m.ctx)
	m.cfg.Redial = func(context.Context) (net.Conn, error) { return conn, nil }
	_ = peer.Close()
	reconnect := tuiStep(t, m, step)
	if _, _, _, ok := m.starsTask(); ok {
		t.Fatal("disconnected snapshot remained actionable")
	}
	starsTestHandshake(t, next, tuiRestarted)
	step = tuiStep(t, m, reconnect)
	starsTestSnapshot(t, next, first, page)
	tuiStep(t, m, step)
	starsTestSubscribe(t, next, 10)
	if _, v, n, ok := m.starsTask(); !ok || v.InstanceID != tuiRestarted || n.NodeID != "s" || m.stars.watch == w {
		t.Fatal("did not rebind graph")
	}
	old := m.stars.watch
	tuiPress(m, tea.KeyF4)
	m.Update(starsWatchMsg{watch: old, snapshot: old.snapshot})
	if old.ctx.Err() == nil || m.stars.watch != nil || m.stars.open {
		t.Fatal("stale graph stole focus")
	}
	req := tuiRequest(t, next, "unsubscribe")
	tuiSend(t, next, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
}

func TestCoreStarsRevokedClientDropsGraph(t *testing.T) {
	m, peer := starsTestModel(t)
	row := starsTestRow(tuiTreeB, "/乙", "running")
	starsTestList(t, m, peer, tuiPress(m, tea.KeyF4), "active", row)
	step := tuiPress(m, tea.KeyEnter)
	starsTestSnapshot(t, peer, localipc.WorkflowViewParams{Workspace: row.Workspace, TreeID: row.TreeID}, starsTestGraph())
	tuiStep(t, m, step)
	starsTestSubscribe(t, peer, 4)
	old := m.stars.watch
	m.client, _ = tuiScriptClient(t, m.ctx, nil)
	if m.syncStarsClient() != nil || old.ctx.Err() == nil || m.stars.watch != nil {
		t.Fatal("revoked client kept the old watch or made a new request")
	}
	m.Update(starsWatchMsg{watch: old, snapshot: old.snapshot})
	tuiViewContains(t, m, "未授予 workflows")
	if strings.Contains(m.View().Content, row.Title) || m.stars.badge != "" {
		t.Fatal("old snapshot visible without workflows")
	}
	req := tuiRequest(t, peer, "unsubscribe")
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
}

func TestCoreStarsNarrowPlainAndRepeatedKeys(t *testing.T) {
	for _, key := range []string{"NO_COLOR", "SSH_CONNECTION", "STARSCODE_REDUCED_MOTION"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv("TERM", "xterm-256color")
			t.Setenv(key, "1")
			m, peer := starsTestModel(t)
			m.configureTerminal()
			m.Update(tea.WindowSizeMsg{Width: 18, Height: 7})
			done := runConnectCmd(t, tuiPress(m, tea.KeyF4))
			r := starsTestRow(tuiTreeB, "/乙", "waiting")
			r.Title = "窄屏\u202e任务"
			starsTestPage(t, peer, "active", "", "", r)
			m.Update(<-done)
			m.Update(tea.KeyPressMsg{Code: tea.KeyF4, IsRepeat: true})
			m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true})
			if !m.stars.open || m.stars.watch != nil || m.motion.scheduled {
				t.Fatal("repeated key changed view or reduced motion ticked")
			}
			for _, k := range []rune{'?', tea.KeyPgDown, tea.KeyEscape, '/'} {
				tuiPress(m, k)
				raw := m.View().Content
				if strings.ContainsRune(raw, '\u202e') || key == "NO_COLOR" && strings.ContainsRune(raw, '\x1b') {
					t.Fatal("terminal control escaped")
				}
				if strings.Count(raw, "\n") >= m.height {
					t.Fatal("overflow", raw)
				}
				for _, line := range strings.Split(raw, "\n") {
					if ansi.StringWidth(line) > m.width {
						t.Fatal("line overflow", line)
					}
				}
			}
		})
	}
}
