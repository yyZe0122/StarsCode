package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func tuiContinuity() *localipc.HandoffContinuity {
	allowed := localipc.Capability{State: "allowed", Reason: "supported"}
	return &localipc.HandoffContinuity{
		Resume:            localipc.Capability{State: "blocked", Reason: localipc.CodeResumeUnavailable},
		ProgressProof:     localipc.Capability{State: "blocked", Reason: "progress_proof_unsupported"},
		StructuredHistory: localipc.Capability{State: "blocked", Reason: "structured_history_unsupported"},
		ContextRecall:     localipc.Capability{State: "blocked", Reason: "context_recall_unsupported"},
		TextContext:       allowed, DeliveryReceipt: allowed,
	}
}

func tuiContinuityCatalog(v *localipc.HandoffContinuity, driverID, model string) localipc.ConfigCatalogResult {
	allowed := localipc.Capability{State: "allowed", Reason: "supported"}
	provider, _, _ := strings.Cut(model, "/")
	return localipc.ConfigCatalogResult{Catalog: localipc.CatalogPage{View: "running", Basis: "running", Main: model,
		Items: []localipc.CatalogItem{{ProviderID: provider, Driver: driverID, Model: model, Enabled: true,
			Capabilities: localipc.CatalogCapabilities{Root: allowed, Plan: allowed, Explore: allowed, Child: allowed, HostTasks: allowed, Web: allowed, Worktree: allowed,
				Resume: v.Resume, Handoff: v.HandoffCapability(allowed), Continuity: v}}}}}
}

func TestCoreTUIContinuityCatalogConditionsAndStaleReply(t *testing.T) {
	root := tuiHandoffRoot()
	w := openTUIHandoffWire(t, root, localipc.GroupProfiles, localipc.HandoffCapabilities)
	m := w.coreModel
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.cfg.ConfigDir = tuiPickerConfig(t)
	conditional := func(reason string) localipc.Capability {
		return localipc.Capability{State: "conditional", Reason: reason, Conditions: []string{reason}}
	}
	v := tuiContinuity()
	v.Resume, v.ContextRecall = conditional("acp_resume_required"), conditional("recall_registration_required")
	v.TextContext, v.DeliveryReceipt = v.Resume, v.Resume
	catalog := tuiContinuityCatalog(v, "acp", "bridge/model")
	item := &catalog.Catalog.Items[0]
	item.Model, item.Manual = "", true
	read := func() tea.Msg {
		return w.handoffReply(t, tuiSelectionCtrl(m, 'l'), localipc.ConfigCatalog, localipc.ConfigCatalogParams{View: "running"}, localipc.Result{Value: catalog})
	}
	msg := read()
	tuiPress(m, tea.KeyEsc)
	m.Update(msg)
	if m.continuity != nil {
		t.Fatal("a closed picker published its catalog")
	}
	m.Update(read())
	tuiSelectionRow(t, m, coreModelRow{driverID: "acp", instanceID: "bridge"})
	tuiViewContains(t, m, "目录上限", "有条件", "需程序支持恢复", "需登记工具", "接收结构化历史", "确认投递")
	if w.starts.Load() != 0 {
		t.Fatal("catalog lookup sent a message")
	}
	tuiPress(m, tea.KeyEsc)
	catalog.Catalog.Items = append(catalog.Catalog.Items, *item)
	m.Update(read())
	if m.continuity != nil {
		t.Fatal("ambiguous catalog reused earlier capabilities")
	}
	tuiPress(m, tea.KeyEsc)
	legacy := openTUIHandoffWire(t, root, localipc.GroupProfiles)
	if cmd := tuiSelectionCtrl(legacy.coreModel, 'l'); cmd != nil {
		t.Fatal("unnegotiated connection requested the new catalog")
	}
	tuiViewContains(t, legacy.coreModel, "交接能力未协商")
}

func TestCoreTUIResumeUnavailableRequiresSameTargetAndConfirmation(t *testing.T) {
	for _, tc := range []string{"static", "unsent", "cancel", "wrong action", "wrong target", "wrong reason", "no proof"} {
		t.Run(tc, func(t *testing.T) {
			root := tuiBoundRoot(tuiHandoffRoot(), "acp", "bridge/model")
			if tc == "static" {
				root = tuiBoundRoot(tuiHandoffRoot(), "native", "router/vendor/model")
			}
			w := openTUIHandoffWire(t, root, localipc.GroupProfiles, localipc.HandoffCapabilities)
			m := w.coreModel
			s := root.Selection
			const input = "保留原问题"
			m.input.SetValue(input)
			var preview tea.Cmd
			before := int32(1)
			if tc == "static" {
				m.cfg.ConfigDir = tuiPickerConfig(t)
				catalog := tuiContinuityCatalog(tuiContinuity(), s.Driver, s.Model)
				m.Update(w.handoffReply(t, tuiSelectionCtrl(m, 'l'), localipc.ConfigCatalog, localipc.ConfigCatalogParams{View: "running"}, localipc.Result{Value: catalog}))
				tuiSelectionRow(t, m, coreModelRow{driverID: s.Driver, ref: s.Model})
				tuiViewContains(t, m, "目录上限", "不可恢复原会话")
				tuiPress(m, tea.KeyEnter)
				before = 0
				preview = tuiPress(m, tea.KeyEnter)
			} else {
				write := tuiPress(m, tea.KeyEnter)
				start := w.startRequest(t, localipc.StartTurnParams{SessionID: &root.TreeID, Input: input})
				tuiSend(t, w.peer, localipc.Error{RequestID: start.RequestID, Code: localipc.CodeResumeUnavailable})
				preview = tuiStep(t, m, write)
				tuiViewContains(t, m, "新问题未发送", "草稿已保留")
			}
			if m.input.Value() != input || w.starts.Load() != before {
				t.Fatal("preview lost the question or wrote a new turn")
			}
			req := localipc.PrepareHandoffParams{Workspace: m.cfg.Workspace, TreeID: root.TreeID, Driver: s.Driver, Model: s.Model}
			v := tuiHandoffResult(root, s.Driver, s.Model, "approved text")
			v.Continuity = tuiContinuity()
			v.Plan = &localipc.HandoffPlan{Action: "replace", Reason: localipc.CodeResumeUnavailable, Sent: []string{}, Skipped: []string{},
				Import: &localipc.HandoffImportPlan{Refs: []string{}, Mode: "local", Reason: "empty"}}
			switch tc {
			case "wrong action":
				v.Plan.Action, v.Plan.Reason, v.Plan.Import = "open", "", nil
			case "wrong target":
				v.Target.Model = "bridge/other"
			case "wrong reason":
				// Legal for this target, but not evidence of a failed ordinary resume.
				v.Plan.Reason = localipc.CodeContextWithdrawn
			case "no proof":
				v.Plan = nil
			}
			m.Update(w.handoffReply(t, preview, localipc.PrepareHandoff, req, localipc.Result{Value: v}))
			if tc != "static" && tc != "unsent" && tc != "cancel" {
				if tuiConfirmHandoff(m) != nil || w.starts.Load() != before || m.input.Value() != input {
					t.Fatal("an inconsistent preview authorized delivery")
				}
				return
			}
			tuiViewContains(t, m, "› 取消", "继续切换并发送", "同一模型也将新开后端线程", "不可恢复原会话", "可接收文字上下文、确认投递")
			tuiViewContains(t, m, "接手方本轮不能查回省略的资料。需要的内容请在发送前选入。", "确认后，当前 StarsCode 对话保留。")
			if strings.Count(m.View().Content, "新开后端线程") != 1 {
				t.Fatal("repeated the new thread warning")
			}
			if tc == "cancel" {
				if tuiPress(m, tea.KeyEnter) != nil || m.handoff != nil || m.input.Value() != input || w.starts.Load() != before {
					t.Fatal("default action did not preserve the unsent draft")
				}
				return
			}
			write := tuiConfirmHandoff(m)
			start := tuiRequest(t, w.peer, "start_turn")
			p := start.Params.(localipc.StartTurnParams)
			if p.Input != input || *p.Driver != s.Driver || *p.Model != s.Model || *p.SessionID != root.TreeID || p.Handoff.Action != "replace" ||
				!p.Handoff.ConfirmNew || !p.Handoff.Confirmed || p.Handoff.Context.Fresh || p.Handoff.Body != v.Body || w.starts.Load() != before+1 {
				t.Fatal("replacement did not use the exact confirmed target and scope")
			}
			tuiSend(t, w.peer, localipc.Error{RequestID: start.RequestID, Code: "session_connection_changed"})
			tuiStep(t, m, write)
			if m.handoff != nil || m.input.Value() != input || m.binding.selection != s {
				t.Fatal("rejection changed the binding or reopened the confirmation")
			}
		})
	}
}

func TestCoreTUIResumeOtherFailuresCannotReplace(t *testing.T) {
	for _, code := range []string{"resume_unsupported", "official_permission_unavailable", "session_connection_changed", "run_unresolved", "legacy", "edited"} {
		t.Run(code, func(t *testing.T) {
			caps := []string{localipc.HandoffCapabilities}
			if code == "legacy" {
				caps = nil
			}
			root := tuiBoundRoot(tuiHandoffRoot(), "acp", "bridge/model")
			w := openTUIHandoffWire(t, root, caps...)
			m := w.coreModel
			m.input.SetValue("question")
			write := tuiPress(m, tea.KeyEnter)
			req := tuiRequest(t, w.peer, "start_turn")
			reject := code
			if code == "legacy" || code == "edited" {
				reject = localipc.CodeResumeUnavailable
			}
			if code == "edited" {
				m.input.SetValue("new draft")
			}
			tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: reject})
			tuiStep(t, m, write)
			if m.handoff != nil || w.starts.Load() != 1 || !strings.Contains(m.input.Value(), "question") || m.binding.selection != root.Selection ||
				code == "edited" && !strings.Contains(m.input.Value(), "new draft") {
				t.Fatal("unverified replacement, lost draft or unexpected write")
			}
		})
	}
}

func TestCoreTUIUnknownHandoffKeepsOriginalReceiptAcrossViews(t *testing.T) {
	root := tuiHandoffRoot()
	w := openTUIHandoffWire(t, root, localipc.GroupCore)
	m := w.coreModel
	tuiStageHandoff(t, m, "codex", "desk/one", "original")
	v := tuiHandoffResult(root, "codex", "desk/one", "history")
	v.Plan = &localipc.HandoffPlan{Action: "open", Sent: []string{}, Skipped: []string{}}
	m.Update(w.prepare(t, v, nil, nil))
	write := tuiConfirmHandoff(m)
	original := tuiRequest(t, w.peer, "start_turn")
	tuiSend(t, w.peer, localipc.Error{RequestID: original.RequestID, Code: "run_unresolved"})
	tuiStep(t, m, write)
	if m.phase != coreBlocked || m.input.Value() != "original" || m.pendingHandoffs[root.TreeID] == nil {
		t.Fatal("unknown receipt did not retain the request")
	}
	key := localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: original.RequestID, Method: "start_turn"}
	check := func(receipt localipc.CommandReceipt) tea.Cmd {
		t.Helper()
		cmd := tuiPress(m, tea.KeyF7)
		if cmd == nil {
			t.Fatal("F7 did not initiate a receipt check")
		}
		req := tuiRequest(t, w.peer, localipc.GetCommandReceipt)
		if req.Params != key {
			t.Fatalf("wrong lookup key: %+v", req)
		}
		tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: receipt}})
		return cmd
	}
	tuiStep(t, m, check(localipc.CommandReceipt{State: "pending"}))
	if m.phase != coreBlocked || w.starts.Load() != 1 {
		t.Fatal("pending check unlocked the turn")
	}
	binding := m.binding
	switchBack := func() {
		m.resetView(CoreTarget{TreeID: tuiTreeB})
		m.resetView(CoreTarget{TreeID: root.TreeID})
		m.finishLoad(coreWorkResult{root: root, binding: binding}, nil)
		w.stream = m.follow()
		w.sub = tuiSubscribe(t, w.peer, root.TreeID, root.HeadSeq, root.HeadSeq)
	}
	switchBack()
	if m.input.Value() != "original" || tuiPress(m, tea.KeyEnter) != nil || m.handoff != nil {
		t.Fatal("switching views forgot the unresolved attempt")
	}
	tuiStageHandoff(t, m, "claude", "other/model", "next draft")
	if tuiPress(m, tea.KeyEnter) != nil || m.handoff != nil || w.starts.Load() != 1 {
		t.Fatal("a new selection bypassed the delivery freeze")
	}
	settled := func(frame localipc.Frame) tea.Cmd {
		t.Helper()
		raw, err := localipc.EncodeFrame(frame)
		if err != nil {
			t.Fatal(err)
		}
		return check(localipc.CommandReceipt{State: "done", Reply: string(raw[4:])})
	}
	v.Target.BackendRef = "new-thread"
	for _, mismatch := range []bool{true, false} {
		cmd := settled(localipc.Result{RequestID: original.RequestID, Value: localipc.StartTurnResult{TreeID: root.TreeID, RunID: tuiChild}})
		info := tuiRequest(t, w.peer, localipc.GetTurnHandoff)
		if info.Params != (localipc.RunParams{TreeID: root.TreeID, RunID: tuiChild}) {
			t.Fatalf("wrong turn: %+v", info)
		}
		record := localipc.TurnHandoffRecord{HandoffMetadata: v.HandoffMetadata, State: localipc.HandoffPending, Effective: v.Source}
		if mismatch {
			record.Target.Role = "other"
		}
		tuiSend(t, w.peer, localipc.Result{RequestID: info.RequestID, Value: localipc.TurnHandoffResult{Handoff: &record}})
		w.stream = tuiStep(t, m, cmd)
		if (m.pendingHandoffs[root.TreeID] != nil) != mismatch || w.starts.Load() != 1 || m.binding.selection != root.Selection ||
			m.input.Value() != "next draft" || m.selections[m.draftKey].model.ref != "other/model" {
			t.Fatal("receipt check replaced the binding, discarded edits, or trusted a contradiction")
		}
		if mismatch {
			switchBack()
			for _, conflict := range []localipc.Frame{
				localipc.Result{RequestID: original.RequestID, Value: localipc.StartTurnResult{TreeID: root.TreeID, RunID: tuiRun1}},
				localipc.Error{RequestID: original.RequestID, Code: "invalid_handoff"},
			} {
				tuiStep(t, m, settled(conflict))
				if m.pendingHandoffs[root.TreeID] == nil || tuiPress(m, tea.KeyEnter) != nil || m.handoff != nil || w.starts.Load() != 1 {
					t.Fatal("a later command receipt released or redirected the original attempt")
				}
			}
		}
	}
	w.sub = tuiSubscribe(t, w.peer, root.TreeID, root.HeadSeq, root.HeadSeq)
	if m.root.RunID != tuiChild || m.phase != coreReady {
		t.Fatal("failed to follow the accepted turn")
	}
}
