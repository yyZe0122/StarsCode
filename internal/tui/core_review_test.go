package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestWorkbenchFlowExecutionHistory(t *testing.T) {
	root := tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 15)
	root.TreeState = append(root.TreeState, localipc.TreeNode{TaskID: tuiChild, ParentTaskID: tuiTreeA, State: "completed"})
	w := tuiOpenFeatureView(t, root, 105, 26)
	m := w.m
	tuiPress(m, tea.KeyF5)
	tuiPress(m, tea.KeyDown)
	first, tail := strings.Repeat("界", 3000), "尾部🙂"
	failure := providerapi.OfficialFailure("codex", "process_exit")
	failure.ExitCode = new(int32(17))
	history := localipc.TaskHistoryPage{TreeID: tuiTreeA, TaskID: tuiChild, HeadSeq: 15, NextBeforeSeq: 1, NextAfterSeq: 15,
		Records: []localipc.TaskHistoryRecord{
			{Type: "task.admitted", Seq: 3, At: tuiTurnTime, RunID: tuiRun1, AdmissionSeq: 3, Input: &localipc.HistoryInput{Kind: "delegation", State: "withheld"}},
			{Type: "task_end", Seq: 5, At: tuiTurnTime, RunID: tuiRun1, AdmissionSeq: 3, State: "failed", Failure: failure},
			{Type: "task.admitted", Seq: 8, At: tuiTurnTime, RunID: tuiRun1, AdmissionSeq: 8, Input: &localipc.HistoryInput{Kind: "delegation", State: "truncated", Bytes: len(first + tail)}},
		}}
	params := localipc.TaskHistoryParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, TaskID: tuiChild, HeadSeq: 15}
	w.turnRead(tuiPress(m, 'h'), localipc.TaskHistory, params)(localipc.TaskHistoryResult{TaskHistory: history})
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, "执行 #3", "process_exit", "退出码 17")
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyDown)
	params.AdmissionSeq, params.AfterSeq = new(int64(8)), new(int64(7))
	history.Records, history.NextBeforeSeq, history.AdmissionSeq = history.Records[2:], 8, params.AdmissionSeq
	w.turnRead(tuiPress(m, tea.KeyTab), localipc.TaskHistory, params)(localipc.TaskHistoryResult{TaskHistory: history})
	tuiViewContains(t, m, "执行 #8", "归档已截断")
	if strings.Contains(m.View().Content, "process_exit") {
		t.Fatal("previous execution leaked into the selected retry")
	}
	input := func(key rune, offset int, text string, eof bool) {
		t.Helper()
		q := localipc.HistoryInputReadParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, TaskID: tuiChild, RunID: tuiRun1, HeadSeq: 15, AdmissionSeq: 8, Offset: offset}
		w.turnRead(tuiPress(m, key), localipc.HistoryInputRead, q)(localipc.HistoryInputReadResult{Text: text, NextOffset: offset + len(text), EOF: eof})
	}
	input(tea.KeyEnter, 0, first, false)
	tuiViewContains(t, m, "归档已截断", "] 下页")
	input(']', len(first), "尾", true)
	tuiViewContains(t, m, "内容不完整")
	input('r', len(first), tail, true)
	tuiViewContains(t, m, tail, "[ 上页")
	if tuiPress(m, ']') != nil {
		t.Fatal("tried to continue past the archived input")
	}
	workbenchNarrow(t, m)
	w.turnRead(tuiPress(m, tea.KeyEscape), localipc.TaskHistory, params)(localipc.TaskHistoryResult{TaskHistory: history})
	if m.review.admission != 8 || m.tasks.focus != tuiChild {
		t.Fatal("Esc lost the selected subtask execution")
	}
}

func TestWorkbenchFlowNotebookExpires(t *testing.T) {
	w := tuiOpenFeatureView(t, tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 9), 96, 24)
	m := w.m
	tuiPress(m, tea.KeyF5)
	params := localipc.ReadTaskNotebookParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, HeadSeq: 9, Section: "requirements"}
	item := localipc.TaskNotebookItem{Kind: "input", Author: "user", Seq: 1, Version: 1, Text: "prior requirement"}
	page := localipc.TaskNotebookPage{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, HeadSeq: 9, Version: 9, Section: "requirements", NextOffset: 1, Items: []localipc.TaskNotebookItem{item}}
	w.turnRead(tuiPress(m, 'b'), localipc.ReadTaskNotebook, params)(localipc.ReadTaskNotebookResult{TaskNotebook: page})
	tuiViewContains(t, m, item.Text)
	w.event(tuiTaskEvent(t, 10, "task.admitted", coreEventData{TaskID: tuiChild, ParentTaskID: tuiTreeA}))
	if tuiPress(m, ']') != nil || len(m.review.page.items) != 0 || strings.Contains(m.View().Content, item.Text) {
		t.Fatal("notebook retained an expired page or cursor")
	}
	params.HeadSeq, page.HeadSeq, page.Version = 10, 10, 10
	w.turnRead(tuiPress(m, 'r'), localipc.ReadTaskNotebook, params)(localipc.ReadTaskNotebookResult{TaskNotebook: page})
	tuiPress(m, tea.KeyEnter)
	tuiViewContains(t, m, item.Text)
	done := runConnectCmd(t, tuiPress(m, 'r'))
	req := tuiRequest(t, w.peer, localipc.ReadTaskNotebook)
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.ReadTaskNotebookResult{TaskNotebook: page}})
	late := <-done
	m.binding.selection.Model = "fixture/other"
	m.Update(late)
	if strings.Contains(m.View().Content, item.Text) || m.review.page.items != nil || m.review.lines != nil || tuiPress(m, tea.KeyEnter) != nil {
		t.Fatal("late notebook reply survived a recipient switch")
	}
	tuiPress(m, tea.KeyEscape)
	if m.review != nil || m.panelMode != coreTasksPanel {
		t.Fatal("expired review escaped the task tree")
	}
}

func TestWorkbenchFlowTurnRules(t *testing.T) {
	w := tuiOpenFeatureView(t, tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 9), 115, 27)
	m := w.m
	tuiPress(m, tea.KeyF5)
	raw, err := json.Marshal(driver.RuleSummary{
		Sources:   []driver.RuleSource{{Level: driver.ProjectRules, File: "project.md", MergedRunes: 8, KeptRunes: 4}},
		Overrides: []driver.RuleOverride{{Name: "review", From: driver.GlobalRules, To: driver.ProjectRules}},
		Truncated: true, Bytes: 4, SHA256: strings.Repeat("a", 64), Delivery: driver.RuleDelivery{Method: driver.NativeSystemPrompt, State: driver.RulesPrepared},
	})
	if err != nil {
		t.Fatal(err)
	}
	read := func(key rune, after int64, row localipc.TurnRuleRecord) {
		t.Helper()
		done := runConnectCmd(t, tuiPress(m, key))
		r := tuiRequest(t, w.peer, localipc.TurnRules)
		// The public frame decoder leaves turn_rules params deferred.
		data, err := json.Marshal(r.Params)
		var q localipc.TurnRulesParams
		if err != nil || json.Unmarshal(data, &q) != nil || q != (localipc.TurnRulesParams{TreeID: tuiTreeA, RunID: tuiRun1, AfterSeq: after}) {
			t.Fatal("wrong rule cursor", q)
		}
		tuiSend(t, w.peer, localipc.Result{RequestID: r.RequestID, Value: localipc.TurnRulesResult{row}})
		m.Update(<-done)
	}
	read('r', 0, localipc.TurnRuleRecord{TaskID: tuiTreeA, StartSeq: 1, State: driver.RulesApplied, Rules: raw})
	tuiViewContains(t, m, "轮次起始 #1", "已应用", "已截断", "project.md", "覆盖 review")
	read(']', 1, localipc.TurnRuleRecord{TaskID: tuiChild, StartSeq: 4, State: driver.RulesPrepared, Rules: raw})
	tuiViewContains(t, m, "尝试起始 #4", "暂无应用回执")
	read(']', 4, localipc.TurnRuleRecord{TaskID: tuiChild, StartSeq: 10, State: driver.RulesApplied, Rules: raw})
	tuiViewContains(t, m, "已读完原范围")
	if strings.Contains(m.View().Content, "project.md") || tuiPress(m, ']') != nil {
		t.Fatal("rules crossed the pinned head")
	}
}

func workbenchGit(t *testing.T) *tuiFeatureWire {
	t.Helper()
	ctx := tuiTestContext(t)
	conn, peer := tuiPipe(t, ctx)
	ready := make(chan *coreclient.Client, 1)
	go func() {
		client, err := coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: []string{localipc.GroupCore, localipc.GroupInspection}}, nil)
		if err != nil {
			t.Error(err)
		}
		ready <- client
	}()
	starsTestHandshake(t, peer, tuiInstance)
	c := <-ready
	if c == nil {
		t.Fatal("inspection handshake failed")
	}
	m := tuiTestModel(t, ctx, tuiConfig(t, c, CoreTarget{}, nil))
	m.Init()
	m.input.SetValue("draft")
	tuiPress(m, tea.KeyF5)
	return &tuiFeatureWire{t: t, m: m, peer: peer}
}

func TestWorkbenchFlowQuoteWorkspaceLine(t *testing.T) {
	const id = tuiTreeA + tuiTreeA
	const patch = "@@ -11,2 +13,2 @@\n shared\n-old\n+new\n"
	for _, tc := range []struct {
		group, kind, text string
		line              int
		want              string
	}{
		{"已暂存", "text", patch, 1, "旧 11 · 新 13\n>  shared"},
		{"未暂存", "text", patch, 2, "旧 12\n> -old"},
		{"未暂存", "text", patch, 3, "新 14\n> +new"},
		{"未暂存", "binary", "", 1, ""},
		{"已暂存", "too_large", "", 1, ""},
		{"未暂存", "text", "@@ -1,2 +1,2 @@\n partial\n", 1, ""},
		{"未暂存", "text", "@@ -1 +1 @@\n \x1b[31munsafe\u202e\n", 1, ""},
	} {
		t.Run(tc.group+"/"+tc.kind, func(t *testing.T) {
			w := workbenchGit(t)
			m := w.m
			page := localipc.WorkspaceDiffPage{Staged: []localipc.DiffEntry{}, Unstaged: []localipc.DiffEntry{}, Untracked: []string{"notes.md"}}
			entry := localipc.DiffEntry{EntryID: id, Status: "M", Path: "src/main.go"}
			if tc.group == "已暂存" {
				page.Staged = append(page.Staged, entry)
			} else {
				page.Unstaged = append(page.Unstaged, entry)
			}
			read := func(key rune, entryID string) {
				t.Helper()
				params := localipc.WorkspaceDiffParams{Workspace: m.cfg.Workspace, EntryID: entryID}
				if next := w.turnRead(tuiPress(m, key), localipc.WorkspaceDiff, params)(localipc.WorkspaceDiffResult{WorkspaceDiff: page}); next != nil || m.work != nil {
					t.Fatal("reading a patch or appending a quote issued another command")
				}
			}
			read('d', "")
			tuiPress(m, tea.KeyDown)
			tuiPress(m, 'q')
			if m.review.quote != nil {
				t.Fatal("untracked path was quotable")
			}
			tuiPress(m, tea.KeyUp)
			page.Preview = &localipc.DiffPreview{EntryID: id, Kind: tc.kind, Text: tc.text}
			read(tea.KeyEnter, id)
			tuiPress(m, 'q')
			if m.review.quote != nil {
				t.Fatal("diff header was quotable")
			}
			for range tc.line {
				tuiPress(m, tea.KeyDown)
			}
			workbenchNarrow(t, m)
			tuiPress(m, 'q')
			if tc.want == "" {
				if m.review.quote != nil || m.input.Value() != "draft" || m.review.problem != "" {
					t.Fatal("unavailable, incomplete or unsafe line was accepted")
				}
				return
			}
			want := "draft\nGit · 仓库 . · " + tc.group + " · src/main.go · " + tc.want
			tuiViewContains(t, m, "只追加，不发送")
			m.Update(tea.PasteMsg{Content: "ignored"})
			read(tea.KeyEnter, id)
			if m.input.Value() != want {
				t.Fatalf("wrong quote: %q", m.input.Value())
			}
			tuiPress(m, 'q')
			if tc.line == 3 {
				done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
				req := tuiRequest(t, w.peer, localipc.WorkspaceDiff)
				tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.WorkspaceDiffResult{WorkspaceDiff: page}})
				late := <-done
				other := t.TempDir()
				m.switchWorkspace(other, CoreTarget{})
				m.input.SetValue("other draft")
				m.Update(late)
				if m.cfg.Workspace != other || m.review != nil || m.input.Value() != "other draft" || m.work != nil {
					t.Fatal("late quote crossed workspace switch")
				}
				return
			}
			// Same entry, same selected line, another hunk line changed.
			page.Preview.Text = strings.Replace(patch, "+new", "+changed", 1)
			read(tea.KeyEnter, id)
			tuiViewContains(t, m, "未引用")
			if m.input.Value() != want || m.review.quote != nil {
				t.Fatal("revalidation missed a changed patch")
			}
		})
	}
}

func TestWorkbenchFlowCheckpointCannotQuote(t *testing.T) {
	w := tuiOpenFeatureView(t, tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 9), 100, 24)
	m := w.m
	m.input.SetValue("keep")
	tuiPress(m, tea.KeyF5)
	if tuiPress(m, 'd') != nil {
		t.Fatal("requested workspace diff without inspection capability")
	}
	turn := tuiTurn(tuiRun1, 1, 9)
	turn.Input = nil
	w.turnRead(tuiPress(m, tea.KeyTab), localipc.RootTurns, localipc.RootTurnsParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, HeadSeq: 9})(
		localipc.RootTurnsResult{RootTurns: localipc.RootTurnsPage{TreeID: tuiTreeA, HeadSeq: 9, Turns: []localipc.ConversationTurn{turn}}})
	const id = tuiTreeA + tuiTreeA
	page := localipc.CheckpointPage{Kind: "git", Entries: []localipc.CheckpointEntry{{EntryID: id, Path: "main.go", Status: "M"}}}
	for _, entry := range []string{"", id} {
		params := localipc.CheckpointParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 9, EntryID: entry}
		if entry != "" {
			page.Preview = &localipc.DiffPreview{EntryID: id, Kind: "text", Text: "@@ -1 +1 @@\n-context\n+result\n"}
		}
		w.turnRead(tuiPress(m, tea.KeyEnter), localipc.TurnDiff, params)(localipc.CheckpointResult{Checkpoint: localipc.CheckpointReply{Method: localipc.TurnDiff, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 9, Diff: &page}})
	}
	tuiViewContains(t, m, "轮次 #1", "+result")
	if tuiPress(m, 'q') != nil || m.review.quote != nil || m.input.Value() != "keep" {
		t.Fatal("quoted a checkpoint as a workspace line")
	}
}
