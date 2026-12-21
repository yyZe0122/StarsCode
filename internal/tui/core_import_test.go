package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func startTUIImport(t *testing.T, fresh bool) (*tuiHandoffWire, localipc.TurnHandoffRecord) {
	t.Helper()
	w := openSharedWire(t)
	m := w.coreModel
	tuiStageHandoff(t, m, "codex", "desk/one", "new question")
	req := tuiSharedQuestion(w)
	v := tuiHandoffResult(m.root, req.Driver, req.Model, "approved source")
	preview := tuiPress(m, tea.KeyEnter)
	reason := "resume_point_missing"
	if fresh {
		v.Plan = &localipc.HandoffPlan{Action: "resume", Sent: []string{"1:1:1"}, Skipped: []string{"2:2:1"}}
		m.Update(w.handoffReply(t, preview, localipc.PrepareHandoff, req, localipc.Result{Value: v}))
		write := tuiConfirmHandoff(m)
		start := tuiRequest(t, w.peer, "start_turn")
		reason = "handoff_resume_unverified"
		tuiSend(t, w.peer, localipc.Error{RequestID: start.RequestID, Code: reason})
		preview = tuiStep(t, m, write)
		req.Context.Fresh, req.Context.Exclude = true, []string{"2:2:1"}
		v.ConfirmationSHA256 = strings.Repeat("b", 64)
	}
	v.Plan = &localipc.HandoffPlan{Action: "replace", Reason: reason, Sent: []string{}, Skipped: []string{"2:2:1"},
		Import: &localipc.HandoffImportPlan{Refs: []string{"1:1:1"}, Mode: "model", Model: "private/summary"}}
	m.Update(w.handoffReply(t, preview, localipc.PrepareHandoff, req, localipc.Result{Value: v}))
	tuiViewContains(t, m, "继续切换并发送", "› 取消", "private/summary", "可能另行计费")
	write := tuiConfirmHandoff(m)
	start := tuiRequest(t, w.peer, "start_turn")
	p := start.Params.(localipc.StartTurnParams)
	if p.Input != "new question" || p.Handoff.Context.Fresh != fresh || p.Handoff.Action != "replace" || !p.Handoff.ConfirmNew || !p.Handoff.Confirmed || p.Handoff.Body != v.Body {
		t.Fatal("incorrect replacement confirmation")
	}
	v.Target.BackendRef = "replacement"
	w.applyEvent(t, tuiEvent(t, tuiTreeA, 4, "run.started", map[string]any{"run_id": tuiChild, "selection": v.Target, "handoff": v.HandoffMetadata}))
	tuiSend(t, w.peer, localipc.Result{RequestID: start.RequestID, Value: localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiChild}})
	tuiStep(t, m, write)
	return w, localipc.TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, State: localipc.HandoffPending, Effective: v.Source, Import: &localipc.HandoffImport{Mode: "model", Model: "private/summary"}}
}

func (w *tuiHandoffWire) importReply(t *testing.T, r *localipc.TurnHandoffRecord) tea.Msg {
	t.Helper()
	batch, ok := w.stream().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatal("expected a stream wait and automatic receipt lookup")
	}
	w.stream = batch[0]
	return w.handoffReply(t, batch[1], localipc.GetTurnHandoff, w.turnView().RunParams, localipc.Result{Value: localipc.TurnHandoffResult{Handoff: r}})
}

func TestCoreTUIImportReportsActualResultWithoutPanel(t *testing.T) {
	for _, tc := range []struct {
		reason, label string
		attempted     bool
	}{
		{"", "模型压缩 · private/summary", true}, {"failed", "压缩模型调用失败", true}, {"invalid", "模型摘要不可用", true},
		{"unavailable", "压缩模型或调用预算不可用", false}, {"overflow", "压缩输入或摘要超出窗口", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			w, r := startTUIImport(t, false)
			m := w.coreModel
			mode := "local"
			if tc.reason == "" {
				mode = "model"
			}
			r.Import.Result = &localipc.HandoffImportResult{Mode: mode, Attempted: tc.attempted, Reason: tc.reason, Bytes: 24, SHA256: strings.Repeat("c", 64)}
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 5, "handoff.compacted", map[string]any{}))
			m.Update(w.importReply(t, &r))
			if m.handoffInfo != nil || m.binding.selection != r.Source.Selection {
				t.Fatal("compaction opened F7 or switched before delivery")
			}
			tuiViewContains(t, m, "等待交接回执", "压缩完成", "成品 24 字节", tc.label)
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 6, "handoff.applied", map[string]any{"run_id": tuiChild, "start_seq": 4, "backend_ref": r.Target.BackendRef, "sha256": r.Import.Result.SHA256}))
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 7, "run.finished", map[string]any{"run_id": tuiChild, "state": "failed"}))
			tuiViewContains(t, m, "交接已生效", tc.label)
			if m.binding.selection != r.Target || m.input.Value() != "" || w.starts.Load() != 1 {
				t.Fatal("late failure undid delivery")
			}
			r.State, r.Effective = localipc.HandoffApplied, localipc.HandoffBinding{Seq: 6, Selection: r.Target}
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyF7), localipc.GetTurnHandoff, m.turnView().RunParams, localipc.Result{Value: localipc.TurnHandoffResult{Handoff: &r}}))
			tuiViewContains(t, m, "成品 SHA-256 "+r.Import.Result.SHA256, "确认材料", r.SHA256)
		})
	}
}

func TestCoreTUIImportUnsentRecovery(t *testing.T) {
	for _, tc := range []struct {
		reason string
		fresh  bool
	}{
		{"", true}, {"", false}, {"handoff_context_overflow", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			w, r := startTUIImport(t, tc.fresh)
			m := w.coreModel
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 5, "run.finished", map[string]any{"run_id": tuiChild, "state": "cancelled"}))
			r.State, r.Reason = localipc.HandoffUnconfirmed, tc.reason
			m.Update(w.importReply(t, &r))
			if m.input.Value() != "new question" || m.selections[m.draftKey].model == nil || m.work != nil || m.handoff != nil || m.handoffInfo != nil {
				t.Fatal("did not restore only the original draft and selection")
			}
			tuiViewContains(t, m, "目标未收到", "压缩模型可能已调用并计费")
			count := w.starts.Load()
			req := tuiSharedQuestion(w)
			req.Context.Fresh, req.Context.Exclude = tc.fresh, []string{"2:2:1"}
			v := tuiHandoffResult(m.root, req.Driver, req.Model, "new source")
			v.Plan = &localipc.HandoffPlan{Action: "replace", Reason: "resume_point_missing", Sent: []string{}, Skipped: req.Context.Exclude,
				Import: &localipc.HandoffImportPlan{Mode: "local", Refs: []string{"1:1:1"}}}
			if tc.fresh {
				v.Plan.Reason = "handoff_resume_unverified"
			}
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyEnter), localipc.PrepareHandoff, req, localipc.Result{Value: v}))
			tuiViewContains(t, m, "› 取消", "继续切换并发送", "排除编号 2:2:1")
			tuiPress(m, tea.KeyEnter)
			if w.starts.Load() != count || m.input.Value() != "new question" {
				t.Fatal("retry sent without renewed consent")
			}
		})
	}
}

func TestCoreTUIImportChangedProductStaysLocked(t *testing.T) {
	for _, missing := range []bool{false, true} {
		w, r := startTUIImport(t, false)
		m := w.coreModel
		w.applyEvent(t, tuiEvent(t, tuiTreeA, 5, "handoff.compacted", map[string]any{}))
		r.Import.Result = &localipc.HandoffImportResult{Mode: "model", Attempted: true, Bytes: 30, SHA256: strings.Repeat("c", 64)}
		m.Update(w.importReply(t, &r))
		w.applyEvent(t, tuiEvent(t, tuiTreeA, 6, "run.finished", map[string]any{"run_id": tuiChild, "state": "failed"}))
		r.State = localipc.HandoffUnconfirmed
		if missing {
			r.Import.Result = nil
		} else {
			r.Import.Result.SHA256, r.Reason = strings.Repeat("d", 64), "handoff_context_overflow"
		}
		m.Update(w.importReply(t, &r))
		tuiViewContains(t, m, "交接投递未确认")
		if m.input.Value() != "" || w.starts.Load() != 1 {
			t.Fatal("inconsistent product allowed another attempt")
		}
	}
}

func TestCoreTUIImportUnknownStaysLocked(t *testing.T) {
	for _, name := range []string{"absent", "product", "unknown", "digest", "model", "source", "target", "stale-head", "no-route", "late"} {
		t.Run(name, func(t *testing.T) {
			w, r := startTUIImport(t, false)
			m := w.coreModel
			w.applyEvent(t, tuiEvent(t, tuiTreeA, 5, "run.finished", map[string]any{"run_id": tuiChild, "state": "failed"}))
			r.State = localipc.HandoffUnconfirmed
			record := &r
			switch name {
			case "absent":
				record = nil
			case "product":
				r.Import.Result = &localipc.HandoffImportResult{Mode: "model", Attempted: true, Bytes: 30, SHA256: strings.Repeat("c", 64)}
			case "unknown":
				r.Reason = "handoff_delivery_unconfirmed"
			case "digest":
				r.ConfirmationSHA256 = strings.Repeat("e", 64)
			case "model":
				r.Import.Model = "other/model"
			case "source":
				r.Source.Selection.BackendRef = "other"
				r.Effective = r.Source
			case "target":
				r.Target.BackendRef = "other"
			case "no-route":
				r.Import = nil
			}
			msg := w.importReply(t, record)
			switch name {
			case "stale-head":
				w.applyEvent(t, tuiEvent(t, tuiTreeA, 6, "context.changed", map[string]any{}))
			case "late":
				w.applyEvent(t, tuiEvent(t, tuiTreeA, 6, "run.started", map[string]any{"run_id": tuiRun1, "selection": r.Source.Selection}))
			}
			m.Update(msg)
			if m.input.Value() != "" || m.work != nil || m.handoff != nil || m.handoffInfo != nil || strings.Contains(m.View().Content, "目标未收到") {
				t.Fatal("unproven non-delivery unlocked draft")
			}
			if name != "late" {
				m.input.SetValue("different question")
				if tuiPress(m, tea.KeyEnter) == nil || m.handoffInfo == nil || m.work != nil || w.starts.Load() != 1 {
					t.Fatal("unknown receipt allowed another start")
				}
			}
		})
	}
}
