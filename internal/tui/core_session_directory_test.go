package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func workbenchBlank(t *testing.T) *tuiFeatureWire {
	t.Helper()
	ctx := tuiTestContext(t)
	c, peer := tuiScriptClient(t, ctx, nil)
	cfg := tuiConfig(t, c, CoreTarget{}, nil)
	cfg.Workspace = t.TempDir()
	m := tuiTestModel(t, ctx, cfg)
	if m.Init() != nil {
		t.Fatal("blank draft started work")
	}
	return &tuiFeatureWire{t: t, m: m, peer: peer}
}

func workbenchNarrow(t *testing.T, m *coreModel) {
	t.Helper()
	before := tea.WindowSizeMsg{Width: m.width, Height: m.height}
	m.motion.plain = true
	m.Update(tea.WindowSizeMsg{Width: 26, Height: 8})
	view := m.View().Content
	if strings.TrimSpace(view) == "" || strings.ContainsAny(view, "\x1b\u202e") || strings.Count(view, "\n") >= m.height || m.motion.scheduled {
		t.Fatalf("invalid plain panel %q", view)
	}
	for line := range strings.SplitSeq(view, "\n") {
		if ansi.StringWidth(line) > m.width {
			t.Fatalf("panel exceeds %d cells: %q", m.width, line)
		}
	}
	m.Update(before)
}

func workbenchConfirm(t *testing.T, m *coreModel) tea.Cmd {
	t.Helper()
	if tuiPress(m, tea.KeyEnter) != nil || m.work != nil {
		t.Fatal("unarmed Enter submitted work")
	}
	tuiPress(m, tea.KeyRight)
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}); cmd != nil || m.work != nil {
		t.Fatal("held Enter confirmed work")
	}
	return tuiPress(m, tea.KeyEnter)
}

func workbenchSession(workspace, tree, state string) localipc.SessionSummary {
	return localipc.SessionSummary{TreeID: tree, TreeKind: localipc.TreeKindAgent, Title: "任务", HeadSeq: 9,
		Agent: "native", State: state, UpdatedAt: tuiTurnTime,
		WorkspaceProject: localipc.WorkspaceProject{ProjectID: tuiTreeA + tuiTreeA, ProjectRoot: workspace}}
}

func (w *tuiFeatureWire) workbenchDirectory(page localipc.ListSessionsResult) {
	w.t.Helper()
	m := w.m
	w.turnRead(tuiToggleSessions(m), localipc.ListRoots, localipc.ListRootsParams{Workspace: m.cfg.Workspace})(localipc.ListRootsResult{Roots: []localipc.RootSummary{}})
	w.turnRead(tuiPress(m, tea.KeyTab), localipc.ListSessions, localipc.ListSessionsParams{Workspace: m.cfg.Workspace, Limit: 50})(page)
	if m.directory == nil || len(m.directory.rows) != len(page.Sessions) {
		w.t.Fatalf("failed to open directory: %s", m.View().Content)
	}
}

func TestWorkbenchFlowWorkspaceDrafts(t *testing.T) {
	w := workbenchBlank(t)
	m := w.m
	a, b := m.cfg.Workspace, t.TempDir()
	m.input.SetValue("blank A")
	tuiPress(m, tea.KeyTab)
	blank := m.selections[""]
	row := workbenchSession(a, tuiTreeA, "completed")
	root := tuiRoot(tuiTreeA, tuiRun1, row.State, "", 1, row.HeadSeq)
	open := func(cmd tea.Cmd) {
		t.Helper()
		w.turnRead(cmd, localipc.RootView, localipc.RootViewParams{Workspace: a, TreeID: tuiTreeA})(localipc.RootViewResult{RootView: root})
		tuiSubscribe(t, w.peer, tuiTreeA, 9, 9)
	}
	w.workbenchDirectory(localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{row}})
	open(tuiPress(m, tea.KeyEnter))
	if m.input.Value() != "" || m.selections[m.draftKey].mode != nil || m.draftKey != tuiTreeA {
		t.Fatal("newly opened tree inherited blank selection or text")
	}
	oldStream := m.stream
	m.input.SetValue("tree A")
	tuiPress(m, tea.KeyTab)
	tuiPress(m, tea.KeyTab)
	tree := m.selections[tuiTreeA]
	w.workbenchDirectory(localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{row}})
	other := localipc.WorkspaceSummary{Workspace: b, WorkspaceKey: tuiTreeB + tuiTreeB, TreeCount: 1, UpdatedAt: tuiTurnTime}
	other.ProjectRoot, other.ProjectID = b, other.WorkspaceKey
	w.turnRead(tuiPress(m, 'w'), localipc.ListWorkspaces, localipc.ListWorkspacesParams{Limit: 50})(localipc.ListWorkspacesResult{Workspaces: []localipc.WorkspaceSummary{other}})
	if m.directory.selected().workspace != b {
		tuiPress(m, tea.KeyDown)
	}
	if m.directory.selected().workspace != b || m.input.Value() != "tree A" || m.stream != oldStream || m.cfg.Workspace != a {
		t.Fatal("browsing projects changed the live session")
	}
	tuiPress(m, 'n')
	check := func(path, id, text string, selection coreTurnSelection) {
		t.Helper()
		if m.cfg.Workspace != path || m.draftKey != id || m.input.Value() != text || m.selections[id] != selection || m.work != nil {
			t.Fatalf("wrong draft at %s/%s: %q", m.cfg.Workspace, m.draftKey, m.input.Value())
		}
	}
	check(b, "", "", coreTurnSelection{})
	if oldStream.ctx.Err() == nil || m.stream != nil || blank.mode == nil || tree.mode == nil || *blank.mode == *tree.mode {
		t.Fatal("old subscription or incorrect staged modes")
	}
	m.input.SetValue("blank B")
	m.switchWorkspace(a, CoreTarget{})
	check(a, "", "blank A", blank)
	open(m.switchWorkspace(a, CoreTarget{TreeID: tuiTreeA}))
	check(a, tuiTreeA, "tree A", tree)
	m.switchWorkspace(b, CoreTarget{})
	check(b, "", "blank B", coreTurnSelection{})
}

func TestWorkbenchFlowDirectoryPagesAndAttention(t *testing.T) {
	w := workbenchBlank(t)
	m := w.m
	a, b := m.cfg.Workspace, t.TempDir()
	first := workbenchSession(a, tuiTreeA, "waiting")
	first.Title = "第一项"
	second := workbenchSession(a, tuiTreeB, "failed")
	second.Title, second.PinnedAt = "查找目标", tuiTurnTime
	w.workbenchDirectory(localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{first}, Truncated: true, NextAfterID: tuiTreeA})
	tuiPress(m, '/')
	m.Update(tea.PasteMsg{Content: "目标"})
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "0 项", "M 更多", "已加载")
	w.turnRead(tuiPress(m, 'm'), localipc.ListSessions, localipc.ListSessionsParams{Workspace: a, AfterID: tuiTreeA, Limit: 50})(
		localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{second}, Truncated: true, NextAfterID: tuiTreeB})
	if len(m.directory.rows) != 1 || m.directory.selected().TreeID != tuiTreeB {
		t.Fatal("title search did not survive paging")
	}
	tuiPress(m, tea.KeyEscape)
	if m.directory.selected().TreeID != tuiTreeB || m.sessionBook.pages[sessionScope{workspace: a}].Sessions[0].TreeID != tuiTreeA {
		t.Fatal("pinning changed the index order")
	}
	done := runConnectCmd(t, tuiPress(m, 'm'))
	more := tuiRequest(t, w.peer, localipc.ListSessions)
	if more.Params != (localipc.ListSessionsParams{Workspace: a, AfterID: tuiTreeB, Limit: 50}) {
		t.Fatal("pinning changed the page cursor", more.Params)
	}
	tuiSend(t, w.peer, localipc.Result{RequestID: more.RequestID, Value: localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{workbenchSession(a, tuiChild, "failed")}}})
	late := <-done
	projects := []localipc.WorkspaceSummary{
		{Workspace: a, WorkspaceKey: first.ProjectID, WorkspaceProject: first.WorkspaceProject, TreeCount: 3, UpdatedAt: tuiTurnTime},
		{Workspace: b, WorkspaceKey: tuiTreeB + tuiTreeB, WorkspaceProject: localipc.WorkspaceProject{ProjectRoot: b, ProjectID: tuiTreeB + tuiTreeB}, TreeCount: 1, UpdatedAt: tuiTurnTime},
	}
	w.turnRead(tuiPress(m, 'w'), localipc.ListWorkspaces, localipc.ListWorkspacesParams{Limit: 50})(localipc.ListWorkspacesResult{Workspaces: projects})
	if m.directory.selected().workspace != b {
		tuiPress(m, tea.KeyDown)
	}
	other := workbenchSession(b, tuiGrandA, "cancelled")
	other.WorkspaceProject = projects[1].WorkspaceProject
	w.turnRead(tuiPress(m, tea.KeyEnter), localipc.ListSessions, localipc.ListSessionsParams{Workspace: b, Limit: 50})(localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{other}})
	m.Update(late)
	if m.directory.selected().TreeID != other.TreeID || m.cfg.Workspace != a || len(m.sessionBook.pages[sessionScope{workspace: a}].Sessions) != 2 {
		t.Fatal("late page crossed project switch")
	}
	tuiPress(m, 't')
	tuiViewContains(t, m, "仅已加载", "部分")
	if len(m.directory.rows) != 1 || m.directory.selected().TreeID != first.TreeID {
		t.Fatal("wrong pending scope")
	}
	tuiPress(m, 'f')
	if len(m.directory.rows) != 1 || m.directory.selected().TreeID != second.TreeID {
		t.Fatal("cancelled or expired item counted as failure")
	}
	workbenchNarrow(t, m)
	tuiPress(m, tea.KeyEscape)
	if m.directory.page != sessionActive || m.directory.workspace != b {
		t.Fatal("Esc lost the browsed project")
	}
	// A refreshed project list revokes access to the other project's rows.
	w.turnRead(tuiPress(m, 'w'), localipc.ListWorkspaces, localipc.ListWorkspacesParams{Limit: 50})(localipc.ListWorkspacesResult{Workspaces: projects[1:]})
	tuiPress(m, 'f')
	if len(m.directory.rows) != 0 {
		t.Fatal("revoked project remained in the inbox")
	}
}

func TestWorkbenchFlowLocateAttention(t *testing.T) {
	pending := localipc.Pending{Kind: localipc.QuestionKind, TaskID: tuiGrandA, ID: "9"}
	root := tuiInteractionRoot(pending)
	root.TreeState[3].State = "failed"
	w := tuiOpenFeatureView(t, root, 100, 28)
	m, stream := w.m, w.m.stream
	detail := tuiInteractionDetail(pending)
	m.Update(tuiInteractionReply(t, w.peer, w.splitCheck(), detail.InteractionParams, detail))
	m.Update(tea.PasteMsg{Content: "unfinished"})
	card := m.currentInteraction()
	locate := func(key rune) {
		t.Helper()
		tuiPress(m, tea.KeyEscape)
		row := workbenchSession(m.cfg.Workspace, tuiTreeA, "waiting")
		w.workbenchDirectory(localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{row}})
		tuiPress(m, key)
		params := localipc.RootViewParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA}
		w.turnRead(tuiPress(m, tea.KeyEnter), localipc.RootView, params)(localipc.RootViewResult{RootView: root})
	}
	locate('f')
	if m.panelMode != coreTasksPanel || m.tasks.focus != tuiGrandB {
		t.Fatal("failure did not focus the failed child")
	}
	locate('t')
	if m.panelMode != coreInteractionPanel || m.currentInteraction() != card || m.stream != stream {
		t.Fatal("pending item replaced its live card or subscription")
	}
	tuiViewContains(t, m, "unfinished")
}

func TestWorkbenchFlowSessionManagement(t *testing.T) {
	w := workbenchBlank(t)
	m, path := w.m, w.m.cfg.Workspace
	row := workbenchSession(path, tuiTreeA, "completed")
	root := tuiRoot(row.TreeID, tuiRun1, row.State, "", 1, row.HeadSeq)
	w.workbenchDirectory(localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{row}})
	if tuiPress(m, 'd') != nil || m.directory.confirm != nil {
		t.Fatal("offered deletion of an active session")
	}
	change := func(key rune, method string, want any) tea.Cmd {
		t.Helper()
		w.turnRead(tuiPress(m, key), localipc.RootView, localipc.RootViewParams{Workspace: path, TreeID: row.TreeID})(localipc.RootViewResult{RootView: root})
		if m.directory.confirm == nil {
			t.Fatal("missing session review", method)
		}
		m.Update(tea.PasteMsg{Content: "unexpected paste"})
		cmd := workbenchConfirm(t, m)
		if len(m.sessionBook.pending) != 1 || tuiPress(m, 'a') != nil {
			t.Fatal("missing lock or duplicate session command")
		}
		row.HeadSeq++
		root.HeadSeq++
		return w.turnRead(cmd, method, want)(localipc.Empty{})
	}
	reload := func(cmd tea.Cmd, archived bool, rows ...localipc.SessionSummary) {
		t.Helper()
		w.turnRead(cmd, localipc.ListSessions, localipc.ListSessionsParams{Workspace: path, Archived: archived, Limit: 50})(localipc.ListSessionsResult{Sessions: rows})
	}
	tuiPress(m, tea.KeyF2)
	tuiSelectionCtrl(m, 'u')
	m.Update(tea.PasteMsg{Content: "新标题"})
	cmd := change(tea.KeyEnter, localipc.RenameRoot, localipc.RenameRootParams{Workspace: path, TreeID: row.TreeID, BaseHeadSeq: 9, Title: "新标题"})
	row.Title = "新标题"
	reload(cmd, false, row)
	cmd = change('p', localipc.SetRootPinned, localipc.SetRootPinnedParams{Workspace: path, TreeID: row.TreeID, BaseHeadSeq: 10, Pinned: true})
	row.PinnedAt, root.PinnedAt = tuiTurnTime, tuiTurnTime
	reload(cmd, false, row)
	reload(change('a', localipc.SetRootArchived, localipc.SetRootArchivedParams{Workspace: path, TreeID: row.TreeID, BaseHeadSeq: 11, Archived: true}), false)
	row.ArchivedAt, root.ArchivedAt, row.PinnedAt, root.PinnedAt = tuiTurnTime, tuiTurnTime, "", ""
	reload(tuiPress(m, tea.KeyTab), true, row)
	reload(change('a', localipc.SetRootArchived, localipc.SetRootArchivedParams{Workspace: path, TreeID: row.TreeID, BaseHeadSeq: 12}), true)
	if len(m.sessionBook.pending) != 0 || len(m.directory.rows) != 0 {
		t.Fatal("restore did not retire the original archived row")
	}
}

func TestWorkbenchFlowArchivedDeletion(t *testing.T) {
	root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 9)
	root.ArchivedAt = tuiTurnTime
	w := tuiOpenFeatureView(t, root, 110, 24)
	m, path := w.m, w.m.cfg.Workspace
	m.input.SetValue("keep until confirmed")
	if tuiPress(m, tea.KeyEnter) != nil || m.work != nil || m.input.Value() == "" {
		t.Fatal("archived session accepted a new turn")
	}
	row := workbenchSession(path, tuiTreeA, "completed")
	row.ArchivedAt = root.ArchivedAt
	w.workbenchDirectory(localipc.ListSessionsResult{})
	w.turnRead(tuiPress(m, tea.KeyTab), localipc.ListSessions, localipc.ListSessionsParams{Workspace: path, Archived: true, Limit: 50})(localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{row}})
	review := func(view localipc.RootViewSnapshot) {
		t.Helper()
		w.turnRead(tuiPress(m, 'd'), localipc.RootView, localipc.RootViewParams{Workspace: path, TreeID: tuiTreeA})(localipc.RootViewResult{RootView: view})
	}
	newer := root
	newer.HeadSeq++
	review(newer)
	if m.directory.confirm != nil || len(m.sessionBook.pending) != 0 {
		t.Fatal("stale deletion accepted")
	}
	review(root)
	tuiViewContains(t, m, "永久删除", "无法撤销")
	done := runConnectCmd(t, workbenchConfirm(t, m))
	req := tuiRequest(t, w.peer, localipc.DeleteRoot)
	target := localipc.DeleteRootParams{Workspace: path, TreeID: tuiTreeA, BaseHeadSeq: 9}
	if req.Params != target {
		t.Fatal("wrong deletion target", req.Params)
	}
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeRunUnresolved})
	m.Update(<-done)
	if !m.sessionBook.locked(tuiTreeA) || m.input.Value() != "keep until confirmed" || tuiPress(m, 'a') != nil {
		t.Fatal("unknown deletion unlocked or removed the draft")
	}
	tuiPress(m, 'u')
	w.workbenchReceipt(req, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeDeleteIncomplete})
	if m.sessionBook.locked(tuiTreeA) || len(m.sessionBook.cleanup) != 1 || m.root.TreeID != "" || m.drafts[tuiTreeA] != "" || m.input.Value() != "" {
		t.Fatal("incomplete deletion did not separate removal from cleanup")
	}
	tuiViewContains(t, m, "清理未完成")
	w.workbenchDirectory(localipc.ListSessionsResult{})
	tuiPress(m, 'c')
	tuiPress(m, tea.KeyEnter)
	done = runConnectCmd(t, workbenchConfirm(t, m))
	cleanup := tuiRequest(t, w.peer, localipc.DeleteRoot)
	if cleanup.Params != target || cleanup.RequestID == req.RequestID {
		t.Fatal("cleanup recycled the deletion attempt or changed target")
	}
	tuiSend(t, w.peer, localipc.Result{RequestID: cleanup.RequestID, Value: localipc.Empty{}})
	m.Update(<-done)
	if len(m.sessionBook.cleanup)+len(m.sessionBook.pending) != 0 {
		t.Fatal("confirmed cleanup still pending")
	}
}
