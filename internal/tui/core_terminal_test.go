package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func toolsTerminal(t *testing.T) *tuiSelectionWire {
	t.Helper()
	ctx := tuiTestContext(t)
	conn, peer := tuiPipe(t, ctx)
	ready := make(chan *coreclient.Client, 1)
	go func() {
		client, err := coreclient.Open(ctx, conn, coreclient.Handshake{
			Capabilities: []string{localipc.GroupCore}, OptionalCapabilities: []string{localipc.GroupProfiles, localipc.GroupInspection},
		}, nil)
		if err != nil {
			t.Error(err)
		}
		ready <- client
	}()
	mediaHello(t, peer, localipc.GroupCore, localipc.GroupProfiles, localipc.GroupInspection)
	cfg := tuiConfig(t, <-ready, CoreTarget{}, nil)
	cfg.Workspace, cfg.ConfigDir = t.TempDir(), t.TempDir()
	m := tuiTestModel(t, ctx, cfg)
	m.Init()
	return &tuiSelectionWire{coreModel: m, peer: peer}
}

func TestWorkbenchToolsWorktreeReviewAndLock(t *testing.T) {
	w := toolsTerminal(t)
	m := w.coreModel
	base := localipc.RootWorktreeBranch{Ref: "refs/heads/main", OID: strings.Repeat("a", 40)}
	side := localipc.RootWorktreeBranch{Ref: "refs/heads/starscode/side", OID: strings.Repeat("b", 40)}
	refs := localipc.RootWorktreeListing{ProjectRoot: m.cfg.Workspace, ProjectID: tuiTreeA + tuiTreeA, ProjectToken: tuiChild + tuiChild,
		HeadRef: base.Ref, HeadOID: base.OID, DefaultRef: base.Ref, Branches: []localipc.RootWorktreeBranch{base, side}}
	tree := localipc.WorkspaceSummary{Workspace: filepath.Join(t.TempDir(), "root-"+tuiChild), UpdatedAt: tuiTurnTime,
		WorkspaceKey: tuiTreeB + tuiTreeB, TreeCount: 1, WorkspaceProject: localipc.WorkspaceProject{
			ProjectID: refs.ProjectID, ProjectRoot: refs.ProjectRoot, WorktreeID: tuiChild, WorktreeState: "active",
			Branch: "starscode/side", BaseRef: base.Ref, BaseOID: base.OID,
		}}
	if err := os.Mkdir(tree.Workspace, 0700); err != nil {
		t.Fatal(err)
	}
	index := localipc.ListWorkspacesResult{Workspaces: []localipc.WorkspaceSummary{tree}}
	branches := localipc.RootWorktreeBranchesResult{Listing: refs}
	load := func(cmd tea.Cmd) {
		t.Helper()
		done := runConnectCmd(t, cmd)
		connectReply(t, w, localipc.ListWorkspaces, index)
		connectReply(t, w, localipc.RootWorktreeBranches, branches)
		m.Update(<-done)
	}
	load(toolsPalette(t, m, "工作树"))
	p := m.terminal.panel
	tuiPress(m, 'c')
	tuiPress(m, tea.KeyEnter)
	m.Update(tea.PasteMsg{Content: "new-branch"})
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, base.OID, "new-branch")
	done := runConnectCmd(t, toolsConfirm(t, m))
	changed := refs
	changed.HeadOID = strings.Repeat("d", 40)
	changed.Branches = []localipc.RootWorktreeBranch{{Ref: base.Ref, OID: changed.HeadOID}, side}
	connectReply(t, w, localipc.RootWorktreeBranches, localipc.RootWorktreeBranchesResult{Listing: changed})
	if _, cmd := m.Update(<-done); cmd != nil || p.confirm != nil || len(m.terminal.pending) != 0 {
		t.Fatal("branch moved after review but create still proceeded")
	}
	tuiViewContains(t, m, "已变化")
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyDown)
	scan := func(cmd tea.Cmd, scenario string) tea.Cmd {
		t.Helper()
		done := runConnectCmd(t, cmd)
		connectReply(t, w, localipc.RootWorktreeBranches, branches)
		current := tree
		if scenario == "registration" {
			current.WorkspaceKey = tuiHuman + tuiHuman
		}
		connectReply(t, w, localipc.ListWorkspaces, localipc.ListWorkspacesResult{Workspaces: []localipc.WorkspaceSummary{current}})
		if scenario != "registration" {
			session := localipc.SessionSummary{WorkspaceProject: tree.WorkspaceProject, TreeID: tuiTreeA, TreeKind: localipc.TreeKindAgent,
				UpdatedAt: tuiTurnTime, Title: "test", Agent: "native", State: "completed", HeadSeq: 3}
			if scenario == "busy" {
				session.State = "waiting"
			}
			req := connectReply(t, w, localipc.ListSessions, localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{session}})
			if req.Params.(localipc.ListSessionsParams).Workspace != tree.Workspace {
				t.Fatal("checked sessions in the wrong checkout")
			}
		}
		if scenario != "registration" && scenario != "busy" {
			git := localipc.GitSummary{HeadState: "branch", Branch: tree.Branch, ShortSHA: side.OID[:7], IncompleteReasons: []string{}}
			connectReply(t, w, localipc.WorkspaceGitSummary, localipc.WorkspaceGitSummaryResult{WorkspaceGitSummary: localipc.WorkspaceGitSummaryPage{
				GitSummary: git, Subrepos: []localipc.GitSubrepo{},
			}})
			diff := localipc.WorkspaceDiffPage{Staged: []localipc.DiffEntry{}, Unstaged: []localipc.DiffEntry{}, Untracked: []string{}}
			if scenario == "dirty" {
				diff.Untracked = []string{"unsaved.txt"}
			}
			connectReply(t, w, localipc.WorkspaceDiff, localipc.WorkspaceDiffResult{WorkspaceDiff: diff})
			if scenario != "dirty" {
				connectReply(t, w, localipc.RootWorktreeDiff, localipc.RootWorktreeDiffResult{Diff: localipc.RootWorktreeDiffPage{
					WorktreeID: tree.WorktreeID, BaseOID: base.OID, Entries: []localipc.DiffEntry{},
				}})
			}
		}
		_, next := m.Update(<-done)
		return next
	}
	for _, scenario := range []string{"registration", "busy", "dirty", "pending"} {
		if scenario == "pending" {
			m.agentControl.pending = []*agentWrite{{agentScope: agentScope{tree.Workspace, tuiTreeA}}}
		}
		if scan(tuiPress(m, 'd'), scenario) != nil || p.confirm != nil || p.note == "" || len(m.terminal.pending) != 0 {
			t.Fatalf("%s checkout allowed removal", scenario)
		}
	}
	m.agentControl.pending = nil
	scan(tuiPress(m, 'd'), "clean")
	tuiViewContains(t, m, "被忽略的文件", "保留 Git 分支和会话历史")
	if scan(toolsConfirm(t, m), "dirty") != nil || len(m.terminal.pending) != 0 {
		t.Fatal("ignored an untracked file added during review")
	}
	scan(tuiPress(m, 'd'), "clean")
	write := scan(toolsConfirm(t, m), "clean")
	if len(m.terminal.pending) != 1 || m.terminalWorkspaceBlock(tree.Workspace) == "" {
		t.Fatal("missing pre-dispatch worktree lock")
	}
	done = runConnectCmd(t, write)
	req := tuiRequest(t, w.peer, localipc.RootWorktreeClean)
	if req.Params != (localipc.RootWorktreeCleanParams{WorktreeID: tree.WorktreeID}) || tuiPress(m, 'r') != nil {
		t.Fatal("wrong cleanup target or concurrent second request")
	}
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeStorageError})
	if _, next := m.Update(<-done); next != nil || len(m.terminal.pending) != 1 {
		t.Fatal("unverified cleanup retried or unlocked")
	}
	load(tuiPress(m, tea.KeyEscape))
	tuiPress(m, tea.KeyEscape)
	other := t.TempDir()
	m.switchWorkspace(other, CoreTarget{})
	m.switchWorkspace(tree.Workspace, CoreTarget{})
	if m.cfg.Workspace != other || m.treeWriteBlock(refs.ProjectRoot, localipc.RootWorktreeClean) == "" {
		t.Fatal("changing projects bypassed the cleanup lock")
	}
	toolsPalette(t, m, "worktree")
	done = runConnectCmd(t, tuiPress(m, 'r'))
	lookup := connectReply(t, w, localipc.GetCommandReceipt, localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "unknown"}})
	if lookup.Params != (localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: req.RequestID, Method: req.Method}) {
		t.Fatal("lookup lost the original cleanup identity")
	}
	m.Update(<-done)
	tuiPress(m, 'm')
	tuiPress(m, tea.KeyEscape)
	if len(m.terminal.pending) != 1 || m.terminalWorkspaceBlock(tree.Workspace) == "" {
		t.Fatal("unknown receipt or cancelled verification released the lock")
	}
	tuiPress(m, 'm')
	if toolsConfirm(t, m) != nil || len(m.terminal.pending) != 0 || m.terminal.cleaned[tree.Workspace].WorktreeState != "cleaned" {
		t.Fatal("manual verification did not leave only read-only history")
	}
}

func TestWorkbenchToolsTurnAndModelUsage(t *testing.T) {
	w := tuiOpenSelectionWire(t, CoreTarget{TreeID: tuiTreeA}, t.TempDir(), true, localipc.GroupProfiles)
	m := w.coreModel
	m.cfg.Workspace = t.TempDir()
	root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 3)
	tuiReplyRoot(t, m, w.peer, m.Init(), root)
	tuiSubscribe(t, w.peer, tuiTreeA, 3, 3)
	done := runConnectCmd(t, toolsPalette(t, m, "用量"))
	sel := localipc.TurnUsageSelection{Driver: "native", ProviderID: "fixture", ModelRef: "fixture/one", Role: "general"}
	call := localipc.ModelUsageKey{ProviderID: sel.ProviderID, ModelRef: sel.ModelRef, ModelID: "one", Purpose: "chat"}
	summary := localipc.TurnUsageSummary{Calls: 1, UsageReportedCalls: 1, OutputTokens: new(int64), OutputTokensCalls: 1}
	row := localipc.TurnUsageRow{TaskID: tuiTreeA, AdmissionSeq: 1, StartSeq: 1, Scope: "primary", Selection: &sel, Call: &call, FirstCallSeq: 2, Summary: summary}
	req := connectReply(t, w, localipc.TurnUsage, localipc.TurnUsageResult{TurnUsage: localipc.TurnUsagePage{
		TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 3, StartSeq: 1, State: "completed", Selection: sel, Summary: summary, Rows: []localipc.TurnUsageRow{row},
	}})
	if req.Params != (localipc.TurnUsageParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 3}) {
		t.Fatal("usage not pinned to this turn")
	}
	m.Update(<-done)
	tuiPress(m, tea.KeyHome)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "输出 0 tokens", "总量 未知", "缓存读 未知", "命中 未知")
	tuiPress(m, tea.KeyEscape)
	done = runConnectCmd(t, tuiPress(m, tea.KeyTab))
	model := localipc.ModelUsageSummary{ModelUsageKey: call, Calls: 2, UsageReportedCalls: 1, CacheSampleCalls: 1,
		CacheSampleReadTokens: 0, CacheSampleDenominatorTokens: 5, CacheReadTokens: new(int64), UncachedInputTokens: new(int64(5)),
		CostsMicros: map[string]string{"USD": "0"}}
	connectReply(t, w, localipc.ModelUsage, localipc.ModelUsagePage{ModelUsage: []localipc.ModelUsageSummary{model}})
	m.Update(<-done)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "仅本页", "上报 1/2", "缓存读 0", "缓存写 未知", "0.00% (0/5)", "USD 0", "美元）未知")
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyEscape)
	if m.hasPanel() || m.root.TreeID != tuiTreeA {
		t.Fatal("Esc did not return to the original chat")
	}
}

func TestWorkbenchToolsQuotaManualOnly(t *testing.T) {
	w := toolsTerminal(t)
	m := w.coreModel
	check := &tuiSelectionWire{coreModel: m, peer: mediaPipe(t, m)}
	cfg := connectFixtureView("editable", "a")
	cfg.Main = "desk/one"
	detail := cfg
	detail.Provider = &providerconfig.ProviderView{ID: "desk", Driver: "codex", Enabled: true, UsageAccess: true, AuthMode: "isolated"}
	catalog := localipc.CatalogPage{View: "saved", Basis: "saved", Main: cfg.Main, Items: []localipc.CatalogItem{
		{ProviderID: "blocked", Driver: "codex", Model: "blocked/one", Enabled: true},
		{ProviderID: "desk", Driver: "codex", Model: cfg.Main, Enabled: true, UsageAccess: true},
	}}
	list := func(cmd tea.Cmd) {
		t.Helper()
		done := runConnectCmd(t, cmd)
		connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: cfg})
		connectReply(t, w, localipc.ConfigCatalog, localipc.ConfigCatalogResult{Catalog: catalog})
		req := connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: detail})
		connectReply(t, w, localipc.ConfigGet, localipc.ConfigGetResult{Config: cfg})
		if _, next := m.Update(<-done); next != nil || req.Params != (localipc.ConfigGetParams{ProviderID: "desk"}) || len(m.terminal.panel.quota.providers) != 1 {
			t.Fatal("listing initiated a probe or included an unauthorized account")
		}
	}
	list(toolsPalette(t, m, "official quotas"))
	list(tuiPress(m, 'r'))
	if tuiPress(m, tea.KeyEnter) != nil {
		t.Fatal("quota lookup before confirmation")
	}
	tuiViewContains(t, m, "实例隔离登录", "联网", cfg.SavedRevision)
	done := runConnectCmd(t, toolsConfirm(t, m))
	mediaHello(t, check.peer, localipc.GroupCore, localipc.GroupProfiles, localipc.GroupInspection)
	connectReply(t, check, localipc.ConfigGet, localipc.ConfigGetResult{Config: detail})
	report := localipc.OfficialQuotaReport{
		InspectionSource: localipc.InspectionSource{ProviderID: "desk", SavedRevision: cfg.SavedRevision, CheckedAt: tuiTurnTime},
		Product:          "codex", State: "ok", Groups: []localipc.QuotaGroup{{GroupName: "Test", Buckets: []localipc.QuotaBucket{
			{BucketID: "first", Label: "Recent", Window: "primary", RemainingPercent: new(0.0)},
			{BucketID: "other", Label: "Expired", Window: "secondary", RemainingPercent: new(84.0), ResetsAt: new("2001-01-01T00:00:00Z")},
		}}},
	}
	req := connectReply(t, check, localipc.OfficialQuotaRead, localipc.OfficialQuotaReadResult{OfficialQuotaRead: report})
	q := req.Params.(localipc.OfficialQuotaReadParams)
	if !q.Refresh || q.ExpectedRevision != cfg.SavedRevision || q.ProviderID != "desk" {
		t.Fatal("quota lookup changed the reviewed recipient or revision")
	}
	connectReply(t, check, localipc.ConfigGet, localipc.ConfigGetResult{Config: detail})
	if _, next := m.Update(<-done); next != nil || strings.Contains(m.View().Content, "84%") {
		t.Fatal("refreshed again or showed an expired reading")
	}
	tuiViewContains(t, m, "剩余 0%", "已过重置时间")
}

func TestWorkbenchToolsLogsChangeFilter(t *testing.T) {
	m := toolsDraftWindow(t, t.TempDir(), t.TempDir()).coreModel
	m.input.SetValue("untouched")
	query := func(cmd tea.Cmd, w *tuiSelectionWire, filter localipc.LogsFilter, head diagnostics.Sequence) {
		t.Helper()
		done := runConnectCmd(t, cmd)
		mediaHello(t, w.peer, localipc.GroupDiagnostics)
		page := localipc.LogsPage{HeadSeq: head, Entries: []diagnostics.Entry{}}
		req := connectReply(t, w, localipc.LogsQuery, localipc.LogsQueryResult{LogsPage: page})
		if req.Params != (localipc.LogsQueryParams{LogsFilter: filter, Limit: localipc.LogsDefaultLimit}) {
			t.Fatal("new filter inherited a page cursor")
		}
		m.Update(<-done)
	}
	w := &tuiSelectionWire{coreModel: m, peer: mediaPipe(t, m)}
	query(toolsPalette(t, m, "诊断 logs"), w, localipc.LogsFilter{}, 0)
	stream := mediaPipe(t, m)
	done := runConnectCmd(t, tuiPress(m, 'f'))
	mediaHello(t, stream, localipc.GroupDiagnostics)
	sub := tuiRequest(t, stream, localipc.LogsSubscribe)
	tuiSend(t, stream, localipc.Result{RequestID: sub.RequestID, Value: localipc.LogsSubscribeResult{
		LogsSubscription: localipc.LogsSubscription{SubscriptionID: sub.RequestID},
	}})
	_, next := m.Update(<-done)
	record, err := diagnostics.NewRecord(diagnostics.Warn, diagnostics.TreeCommit, diagnostics.OK, diagnostics.Fields{TreeID: tuiTreeA, InstanceID: tuiInstance})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := record.Entry(1, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	done = runConnectCmd(t, next)
	tuiSend(t, stream, localipc.LogEntry{SubscriptionID: sub.RequestID, Entry: entry})
	late := (<-done).(terminalLogMsg)
	if late.err != nil || late.item.Entry.TreeID != tuiTreeA {
		t.Fatal("failed to receive the original stream item")
	}
	tuiPress(m, '/')
	m.Update(tea.PasteMsg{Content: tuiTreeB})
	w.peer = mediaPipe(t, m)
	query(tuiPress(m, tea.KeyEnter), w, localipc.LogsFilter{TreeID: tuiTreeB}, 2)
	p := m.terminal.panel
	if _, next := m.Update(late); next != nil || late.follow.ctx.Err() == nil || p.logs.follow != nil ||
		p.logs.cursor.Seq != 2 || p.logs.filter.TreeID != tuiTreeB || len(p.logs.rows) != 0 {
		t.Fatal("old subscription contaminated the replacement filter")
	}
	tuiViewContains(t, m, tuiTreeB, "本页无匹配记录")
	m.motion.plain = true
	m.Update(tea.WindowSizeMsg{Width: 23, Height: 8})
	toolsPlainView(t, m)
	tuiPress(m, tea.KeyEscape)
	if m.terminalActive() || m.input.Value() != "untouched" {
		t.Fatal("diagnostics intercepted the chat draft or trapped Esc")
	}
}
