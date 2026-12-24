package tui

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func openSharedWire(t *testing.T) *tuiHandoffWire {
	t.Helper()
	return openSharedRoot(t, tuiHandoffRoot())
}

func openSharedRoot(t *testing.T, root localipc.RootViewSnapshot) *tuiHandoffWire {
	t.Helper()
	w := openTUIHandoffWire(t, root, localipc.GroupCore, localipc.GroupCore, localipc.RootHistory, localipc.TaskHistory, localipc.GroupCore)
	var history tea.Cmd
	w.stream, history = tuiHistoryCommands(t, w.stream)
	p := localipc.RootHistoryParams{Workspace: w.cfg.Workspace, TreeID: tuiTreeA, HeadSeq: 3}
	req, done := tuiHistoryRead(t, w.peer, history, p)
	w.Update(tuiSendHistory(t, w.peer, req, done, tuiHistoryPage(p, 1, 3, false, tuiHistoryRecord(1, tuiRun2, "run.started", "", ""))))
	w.Update(tea.WindowSizeMsg{Width: 112, Height: 36})
	return w
}

func TestCoreTUISharedPreviewModeAndPaging(t *testing.T) {
	for _, mode := range []string{"plan", "agent"} {
		t.Run(mode, func(t *testing.T) {
			w := openSharedRoot(t, tuiBoundRoot(tuiHandoffRoot(), "codex", "desk/one"))
			m := w.coreModel
			tuiStageHandoff(t, m, "native", "fixture/two", "continue")
			req := tuiSharedQuestion(w)
			req.Driver, req.Model = "native", "fixture/two"
			v := tuiHandoffResult(m.root, req.Driver, req.Model, "draft")
			// The request omitted mode. The prior target supplies the requested mode,
			// which can differ from both the source and the effective mode.
			v.Target.PermissionTier = "plan"
			v.Target.RequestedMode, v.Target.Mode, v.Target.BackendRef = mode, "plan", tuiTreeA
			v.Plan = &localipc.HandoffPlan{Action: "resume", Sent: []string{"1:1:1"}, Skipped: []string{}}
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.PrepareHandoff, req, localipc.Result{Value: v}))
			q := localipc.ReadSharedContextParams{TreeID: tuiTreeA, Workspace: m.cfg.Workspace, HeadSeq: 3,
				Target: &localipc.SharedContextTarget{Driver: req.Driver, Model: req.Model, Action: "resume", Mode: mode}}
			page := tuiSharedPage()
			next := page.SharedContext.Items[1:]
			page.SharedContext.Items, page.SharedContext.NextCursor = page.SharedContext.Items[:1], "next"
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyF8), localipc.ReadSharedContext, q, localipc.Result{Value: page}))
			q.Cursor = "next"
			page.SharedContext.Items, page.SharedContext.NextCursor = next, ""
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyRight), localipc.ReadSharedContext, q, localipc.Result{Value: page}))
			tuiViewContains(t, m, "dir/a.go", "工具证据", "主任务 · 轮次起始 #1", "任务 ID "+tuiTreeA)
		})
	}
}

func tuiSharedQuestion(w *tuiHandoffWire) localipc.PrepareHandoffParams {
	input := w.input.Value()
	return localipc.PrepareHandoffParams{TreeID: tuiTreeA, Workspace: w.cfg.Workspace, Driver: "codex", Model: "desk/one", Context: &localipc.HandoffContext{
		InputBytes: len(input), InputSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(input)))}}
}

func tuiSharedPage() localipc.ReadSharedContextResult {
	return localipc.ReadSharedContextResult{SharedContext: localipc.SharedContextPage{HeadSeq: 3, Items: []localipc.SharedContextItem{
		{Ref: "1:1:1", RunID: tuiRun2, TaskID: tuiTreeA, AdmissionSeq: 1, Kind: "input", State: "eligible", Excerpt: "initial"},
		{Ref: "2:2:1", RunID: tuiRun2, TaskID: tuiTreeA, AdmissionSeq: 1, Kind: "tool", State: "eligible", Path: "dir/a.go", Excerpt: "ok"},
	}}}
}

func TestCoreTUISharedSelectionAndReplace(t *testing.T) {
	w := openSharedWire(t)
	m := w.coreModel
	const input = " 新问题 "
	tuiStageHandoff(t, m, "codex", "desk/one", input)
	req := tuiSharedQuestion(w)
	v := tuiHandoffResult(m.root, req.Driver, req.Model, "draft")
	v.Plan = &localipc.HandoffPlan{Action: "replace", Reason: "resume_unsupported", Sent: []string{}, Skipped: []string{}, OmittedCount: 1,
		Import: &localipc.HandoffImportPlan{Refs: []string{"1:1:1"}, Mode: "model", Model: "other/compact"}}
	first := w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.PrepareHandoff, req, localipc.Result{Value: v})
	m.Update(first)
	tuiViewContains(t, m, "交接暂停", "切回时，接手方无法核实原线程末轮", "继续切换并发送", "导入范围 1 片", "导入编号 1:1:1", "省略 1 片", "F8", "other/compact", "可能另行计费", "确认材料")
	tuiPress(m, tea.KeyRight)
	q := localipc.ReadSharedContextParams{TreeID: tuiTreeA, Workspace: m.cfg.Workspace, HeadSeq: 3,
		Target: &localipc.SharedContextTarget{Driver: req.Driver, Model: req.Model, Action: "replace", Mode: "agent"}}
	page := tuiSharedPage()
	marker := &page.SharedContext.Items[1]
	marker.State, marker.Excerpt, marker.Path = "excluded", "", ""
	m.Update(w.handoffReply(t, tuiPress(m, tea.KeyF8), localipc.ReadSharedContext, q, localipc.Result{Value: page}))
	tuiViewContains(t, m, "用户要求", "拟压缩导入", "initial", "签收后对此目标持续排除")
	tuiPress(m, 'x')
	tuiPress(m, tea.KeyDown)
	tuiPress(m, 'i')
	tuiViewContains(t, m, "本次选入", "内容已隐藏")
	req.Context.Include, req.Context.Exclude = []string{"2:2:1"}, []string{"1:1:1"}
	v.Body = "ok"
	v.SHA256, v.Bytes = fmt.Sprintf("%x", sha256.Sum256([]byte(v.Body))), len(v.Body)
	v.Plan.Import.Refs, v.Plan.Skipped = req.Context.Include, req.Context.Exclude
	next := w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.PrepareHandoff, req, localipc.Result{Value: v})
	m.Update(first)
	if m.handoff.prepared != nil || m.handoff.confirm {
		t.Fatal("stale preparation restored authorization")
	}
	m.Update(next)
	tuiViewContains(t, m, "› 取消", "排除编号 1:1:1")
	tuiPress(m, 'e')
	tuiSelectionCtrl(m, 'u')
	m.Update(tea.PasteMsg{Content: "rewrite"})
	req.Body = new("rewrite")
	v = tuiHandoffResult(m.root, req.Driver, req.Model, *req.Body)
	v.Plan = &localipc.HandoffPlan{Action: "replace", Reason: "resume_unsupported", Sent: []string{}, Skipped: []string{"1:1:1", "2:2:1"},
		Import: &localipc.HandoffImportPlan{Refs: []string{}, Mode: "local", Reason: "empty"}}
	m.Update(w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.PrepareHandoff, req, localipc.Result{Value: v}))
	write := tuiConfirmHandoff(m)
	start := w.startRequest(t, localipc.StartTurnParams{SessionID: &req.TreeID, Driver: &req.Driver, Model: &req.Model, Input: input, Handoff: &localipc.HandoffConfirmation{
		Context: req.Context, Action: "replace", ConfirmNew: true, Confirmed: true, BaseSeq: 3, Body: v.Body, ConfirmationSHA256: v.ConfirmationSHA256}})
	tuiSend(t, w.peer, localipc.Error{RequestID: start.RequestID, Code: "run_busy"})
	tuiStep(t, m, write)
	if m.input.Value() != input || w.starts.Load() != 1 {
		t.Fatal("racing write lost the new question or started twice")
	}
}

func TestCoreTUISharedFiltersEditsAndStaleHead(t *testing.T) {
	w := openSharedWire(t)
	m := w.coreModel
	m.input.SetValue("keep draft")
	q := localipc.ReadSharedContextParams{TreeID: tuiTreeA, Workspace: m.cfg.Workspace, HeadSeq: 3}
	page := tuiSharedPage()
	read := func(key rune) tea.Msg {
		return w.handoffReply(t, tuiPress(m, key), localipc.ReadSharedContext, q, localipc.Result{Value: page})
	}
	m.Update(read(tea.KeyF8))
	tuiPress(m, 'r')
	q.RunID = tuiRun2
	m.Update(read(tea.KeyEnter))
	tuiPress(m, 'f')
	m.Update(tea.PasteMsg{Content: "dir/a.go"})
	q.Path = "dir/a.go"
	page.SharedContext.Items = page.SharedContext.Items[1:]
	m.Update(read(tea.KeyEnter))
	tuiPress(m, 'k')
	m.Update(tea.PasteMsg{Content: "ok"})
	q.Keyword = "ok"
	page.SharedContext.NextCursor = "further"
	m.Update(read(tea.KeyEnter))
	q.Cursor = "further"
	page.SharedContext.NextCursor = ""
	late := read(tea.KeyRight)
	w.applyEvent(t, tuiEvent(t, tuiTreeA, 4, "context.changed", map[string]any{}))
	m.Update(late)
	if m.shared != nil || strings.Contains(m.panelText(), "dir/a.go") {
		t.Fatal("withdrawn excerpt redisplayed")
	}
	q = localipc.ReadSharedContextParams{TreeID: tuiTreeA, Workspace: m.cfg.Workspace, HeadSeq: 4}
	page.SharedContext.HeadSeq = 4
	m.Update(read(tea.KeyF8))
	tuiPress(m, 'w')
	tuiPress(m, tea.KeyEscape)
	if m.work != nil || m.shared == nil {
		t.Fatal("Esc did not abandon withdrawal")
	}
	tuiPress(m, 'e')
	m.Update(tea.PasteMsg{Content: strings.Repeat("z", 4097)})
	if cmd := tuiPress(m, tea.KeyEnter); cmd != nil {
		t.Fatal("oversize correction escaped")
	}
	tuiSelectionCtrl(m, 'u')
	m.Update(tea.PasteMsg{Content: "correction"})
	write := tuiPress(m, tea.KeyEnter)
	want := localipc.UpdateSharedContextParams{TreeID: tuiTreeA, Workspace: m.cfg.Workspace, BaseHeadSeq: 4, Op: "correct", Text: "correction", Ref: "2:2:1"}
	m.Update(w.handoffReply(t, write, localipc.UpdateSharedContext, want, localipc.Result{Value: localipc.Empty{}}))
	if m.shared != nil || m.input.Value() != "keep draft" || w.starts.Load() != 0 {
		t.Fatal("update touched the draft or sent a turn")
	}
}

func TestCoreTUISharedExcludedMarker(t *testing.T) {
	w := openSharedWire(t)
	m := w.coreModel
	q := localipc.ReadSharedContextParams{TreeID: tuiTreeA, Workspace: m.cfg.Workspace, HeadSeq: 3}
	page := tuiSharedPage()
	page.SharedContext.Items = page.SharedContext.Items[1:]
	item := &page.SharedContext.Items[0]
	item.State, item.Path, item.Excerpt = "excluded", "", ""
	m.Update(w.handoffReply(t, tuiPress(m, tea.KeyF8), localipc.ReadSharedContext, q, localipc.Result{Value: page}))
	tuiViewContains(t, m, "2:2:1", "已排除", "内容已隐藏", "s 恢复")
	// A stale local projection must not reveal an excluded item's previous content.
	m.shared.page.Items[0].Path, m.shared.page.Items[0].Excerpt = "hidden.go", "private text"
	tuiPress(m, 's')
	if body := m.panelText(); strings.Contains(body, "hidden.go") || strings.Contains(body, "private text") {
		t.Fatal("restore confirmation revealed excluded data")
	}
	want := localipc.UpdateSharedContextParams{TreeID: tuiTreeA, Workspace: m.cfg.Workspace, BaseHeadSeq: 3, Op: "restore", Ref: item.Ref}
	m.Update(w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.UpdateSharedContext, want, localipc.Result{Value: localipc.Empty{}}))
	if m.shared != nil || w.starts.Load() != 0 {
		t.Fatal("restore reopened old data or started a turn")
	}
}

func TestCoreTUISharedDeliveryReasonAndFreshPreview(t *testing.T) {
	for _, reason := range []string{"handoff_resume_unverified", "handoff_delivery_unconfirmed", ""} {
		t.Run(reason, func(t *testing.T) {
			w := openSharedWire(t)
			m := w.coreModel
			tuiStageHandoff(t, m, "codex", "desk/one", "next")
			req := tuiSharedQuestion(w)
			v := tuiHandoffResult(m.root, req.Driver, req.Model, "edited")
			v.Plan = &localipc.HandoffPlan{Action: "resume", Sent: []string{"1:1:1"}, Skipped: []string{"2:2:1"}}
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.PrepareHandoff, req, localipc.Result{Value: v}))
			write := tuiConfirmHandoff(m)
			start := tuiRequest(t, w.peer, "start_turn")
			h := start.Params.(localipc.StartTurnParams).Handoff
			if h.Action != "resume" || h.ConfirmNew {
				t.Fatal("unexpected new thread confirmation")
			}
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 4, "run.started", map[string]any{"run_id": tuiChild, "selection": v.Target, "handoff": v.HandoffMetadata}))
			tuiSend(t, w.peer, localipc.Result{RequestID: start.RequestID, Value: localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiChild}})
			tuiStep(t, m, write)
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 5, "run.finished", map[string]any{"run_id": tuiChild, "state": "failed"}))
			r := localipc.TurnHandoffResult{Handoff: &localipc.TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, Effective: v.Source, State: "unconfirmed", Reason: reason}}
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyF7), localipc.GetTurnHandoff, m.turnView().RunParams, localipc.Result{Value: r}))
			next := tuiPress(m, 'n')
			if reason != "handoff_resume_unverified" {
				if next != nil || m.input.Value() != "" || strings.Contains(m.panelText(), "未投递") {
					t.Fatal("unknown delivery treated as unsent")
				}
				tuiPress(m, tea.KeyEscape)
				m.input.SetValue("other")
				if tuiPress(m, tea.KeyEnter) == nil || m.handoffInfo == nil || m.work != nil {
					t.Fatal("unknown delivery enabled another start")
				}
				return
			}
			if m.input.Value() != "next" {
				t.Fatal("original question was lost")
			}
			req.Context.Fresh = true
			req.Context.Exclude = []string{"2:2:1"}
			v.BaseSeq = 5
			v.Plan.Action, v.Plan.Reason = "replace", reason
			v.Plan.Import, v.Plan.Sent = &localipc.HandoffImportPlan{Refs: v.Plan.Sent, Mode: "local"}, []string{}
			m.Update(w.handoffReply(t, next, localipc.PrepareHandoff, req, localipc.Result{Value: v}))
			tuiViewContains(t, m, "交接暂停", "继续切换并发送", "› 取消")
			tuiPress(m, tea.KeyEnter)
			if w.starts.Load() != 1 || m.input.Value() != "next" {
				t.Fatal("retry bypassed new thread confirmation")
			}
		})
	}
}

func TestCoreTUIHandoffNotSentRequiresOriginalAttempt(t *testing.T) {
	for _, name := range []string{"open", "resume", "newer draft", "cancelled", "missing", "error", "digest", "target", "conflict", "late", "no attempt"} {
		t.Run(name, func(t *testing.T) {
			w := openSharedWire(t)
			m := w.coreModel
			tuiStageHandoff(t, m, "codex", "desk/one", "original")
			req := tuiSharedQuestion(w)
			v := tuiHandoffResult(m.root, req.Driver, req.Model, "reviewed")
			v.Plan = &localipc.HandoffPlan{Action: "open", Sent: []string{"1:1:1"}, Skipped: []string{"2:2:1"}}
			if name == "resume" {
				v.Plan.Action, v.Target.BackendRef = "resume", "assigned"
			}
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.PrepareHandoff, req, localipc.Result{Value: v}))
			write := tuiConfirmHandoff(m)
			start := tuiRequest(t, w.peer, "start_turn")
			target := v.Target
			target.BackendRef = "assigned"
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 4, "run.started", map[string]any{"run_id": tuiChild, "selection": target, "handoff": v.HandoffMetadata}))
			tuiSend(t, w.peer, localipc.Result{RequestID: start.RequestID, Value: localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiChild}})
			tuiStep(t, m, write)
			state := "failed"
			if name == "cancelled" {
				state = "cancelled"
			}
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 5, "run.finished", map[string]any{"run_id": tuiChild, "state": state}))
			r := &localipc.TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, Effective: v.Source, State: localipc.HandoffUnconfirmed, Reason: localipc.HandoffNotSent}
			r.Target = target
			read := func() {
				t.Helper()
				var reply localipc.Frame = localipc.Result{Value: localipc.TurnHandoffResult{Handoff: r}}
				if name == "error" {
					reply = localipc.Error{Code: "not_found"}
				}
				msg := w.handoffReply(t, tuiPress(m, tea.KeyF7), localipc.GetTurnHandoff, m.turnView().RunParams, reply)
				if name == "late" {
					w.applyEvent(t, tuiEvent(t, tuiTreeA, 6, "context.changed", map[string]any{}))
				}
				if name == "no attempt" {
					m.attempt = nil
				}
				m.Update(msg)
			}
			switch name {
			case "newer draft":
				m.input.SetValue("newer")
				read()
				if m.input.Value() != "newer" || tuiPress(m, 'n') != nil {
					t.Fatal("the original request replaced a newer draft")
				}
				tuiPress(m, tea.KeyEscape)
				m.input.Reset()
			case "missing":
				r = nil
			case "digest":
				r.ConfirmationSHA256 = strings.Repeat("d", 64)
			case "target":
				r.Target.BackendRef = "different"
			case "conflict":
				r.Reason = "handoff_delivery_unconfirmed"
				read()
				tuiPress(m, tea.KeyEscape)
				r.Reason = localipc.HandoffNotSent
			}
			read()
			cmd := tuiPress(m, 'n')
			if name != "open" && name != "resume" && name != "newer draft" {
				if cmd != nil || m.input.Value() != "" || m.handoff != nil {
					t.Fatal("unverified attempt offered another preview")
				}
				tuiPress(m, tea.KeyEscape)
				m.input.SetValue("different")
				if tuiPress(m, tea.KeyEnter) == nil || m.handoffInfo == nil || m.work != nil {
					t.Fatal("unverified attempt permitted another start")
				}
				return
			}
			if m.input.Value() != "original" || m.binding.selection != v.Source.Selection {
				t.Fatal("the original question or binding was lost")
			}
			req.Context.Exclude = v.Plan.Skipped
			v.BaseSeq, v.ConfirmationSHA256 = 5, strings.Repeat("c", 64)
			m.Update(w.handoffReply(t, cmd, localipc.PrepareHandoff, req, localipc.Result{Value: v}))
			if !m.handoffReady(m.handoff) || m.handoff.confirm || w.starts.Load() != 1 {
				t.Fatal("retry bypassed review or requested a new thread")
			}
			tuiPress(m, tea.KeyEnter)
			if m.input.Value() != "original" || w.starts.Load() != 1 {
				t.Fatal("cancelling the preview lost the draft or submitted it")
			}
		})
	}
}

func TestCoreTUIWithdrawnCurrentBinding(t *testing.T) {
	w := openSharedWire(t)
	m := w.coreModel
	m.input.SetValue("keep")
	send := tuiPress(m, tea.KeyEnter)
	start := tuiRequest(t, w.peer, "start_turn")
	tuiSend(t, w.peer, localipc.Error{RequestID: start.RequestID, Code: "context_withdrawn"})
	next := tuiStep(t, m, send)
	req := tuiSharedQuestion(w)
	req.Driver, req.Model = m.root.Selection.Driver, m.root.Selection.Model
	v := tuiHandoffResult(m.root, req.Driver, req.Model, "safe")
	v.Plan = &localipc.HandoffPlan{Action: "replace", Reason: "context_withdrawn", Sent: []string{}, Skipped: []string{},
		Import: &localipc.HandoffImportPlan{Refs: []string{}, Mode: "local", Reason: "empty"}}
	m.Update(w.handoffReply(t, next, localipc.PrepareHandoff, req, localipc.Result{Value: v}))
	tuiViewContains(t, m, "外部副本", "继续切换并发送", "本地精简", "没有可压缩资料")
	tuiPress(m, tea.KeyEscape)
	if w.starts.Load() != 1 || m.input.Value() != "keep" {
		t.Fatal("auto-started replacement or lost input")
	}
}

func TestCoreTUIUnverifiedHistoryRequiresConfirmation(t *testing.T) {
	const reason = "handoff_history_unverified"
	w := openSharedRoot(t, tuiBoundRoot(tuiHandoffRoot(), "codex", "desk/one"))
	m := w.coreModel
	m.input.SetValue("new question")
	send := tuiPress(m, tea.KeyEnter)
	start := tuiRequest(t, w.peer, "start_turn")
	tuiSend(t, w.peer, localipc.Error{RequestID: start.RequestID, Code: reason})
	next := tuiStep(t, m, send)
	req := tuiSharedQuestion(w)
	v := tuiHandoffResult(m.root, req.Driver, req.Model, "safe")
	v.Plan = &localipc.HandoffPlan{Action: "replace", Reason: reason, Sent: []string{}, Skipped: []string{},
		Import: &localipc.HandoffImportPlan{Refs: []string{}, Mode: "local", Reason: "empty"}}
	m.Update(w.handoffReply(t, next, localipc.PrepareHandoff, req, localipc.Result{Value: v}))
	tuiViewContains(t, m, "Codex 已签收交接", "请勿重发原问题", "继续切换并发送", "› 取消")
	tuiPress(m, tea.KeyEnter)
	if w.starts.Load() != 1 || m.input.Value() != "new question" {
		t.Fatal("a delivered handoff was retried or the next question was lost")
	}
}

func TestCoreTUIUnverifiedResumeRepreparesWithoutResending(t *testing.T) {
	w := openSharedWire(t)
	m := w.coreModel
	tuiStageHandoff(t, m, "codex", "desk/one", " still here ")
	req := tuiSharedQuestion(w)
	v := tuiHandoffResult(m.root, req.Driver, req.Model, "edited")
	v.Plan = &localipc.HandoffPlan{Action: "resume", Sent: []string{"1:1:1"}, Skipped: []string{"2:2:1"}}
	m.Update(w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.PrepareHandoff, req, localipc.Result{Value: v}))
	write := tuiConfirmHandoff(m)
	start := tuiRequest(t, w.peer, "start_turn")
	tuiSend(t, w.peer, localipc.Error{RequestID: start.RequestID, Code: "handoff_resume_unverified"})
	next := tuiStep(t, m, write)
	req.Context.Fresh, req.Context.Exclude = true, []string{"2:2:1"}
	v.Plan.Action, v.Plan.Reason = "replace", "handoff_resume_unverified"
	v.Plan.Import, v.Plan.Sent = &localipc.HandoffImportPlan{Refs: v.Plan.Sent, Mode: "local"}, []string{}
	m.Update(w.handoffReply(t, next, localipc.PrepareHandoff, req, localipc.Result{Value: v}))
	tuiViewContains(t, m, "无法核实原线程", "继续切换并发送", "› 取消")
	tuiPress(m, tea.KeyEnter)
	if w.starts.Load() != 1 || m.input.Value() != " still here " {
		t.Fatal("unverified resume retried the write or lost the original question")
	}
}
