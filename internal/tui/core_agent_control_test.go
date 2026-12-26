package tui

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Resolve via the panel key and the actual receipt decoder. The outer request
// belongs to the current connection, but the lookup must name the original one.
func (w *tuiFeatureWire) workbenchReceipt(original localipc.Request, reply localipc.Frame) {
	t, m := w.t, w.m
	t.Helper()
	done := runConnectCmd(t, tuiPress(m, 'r'))
	req := tuiRequest(t, w.peer, localipc.GetCommandReceipt)
	key := localipc.GetCommandReceiptParams{OriginInstance: original.InstanceID, Method: original.Method, RequestID: original.RequestID}
	if req.Params != key || req.RequestID == key.RequestID || req.InstanceID != m.client.Negotiated().InstanceID {
		t.Fatalf("wrong lookup: %+v, want %+v", req, key)
	}
	receipt := localipc.CommandReceipt{State: "unknown"}
	if reply != nil {
		frame, err := localipc.EncodeFrame(reply)
		if err != nil {
			t.Fatal(err)
		}
		receipt = localipc.CommandReceipt{State: "done", Reply: string(frame[4:])}
	}
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: receipt}})
	if _, cmd := m.Update(<-done); cmd != nil || m.work != nil {
		t.Fatal("receipt lookup started additional work")
	}
}

func (w *tuiFeatureWire) workbenchUnknown(cmd tea.Cmd, method string, want any) localipc.Request {
	t, m := w.t, w.m
	t.Helper()
	if cmd == nil || m.work == nil || len(m.agentControl.pending) != 1 {
		t.Fatalf("missing lock for %s: %s", method, m.View().Content)
	}
	req := tuiRequest(t, w.peer, method)
	if !reflect.DeepEqual(req.Params, want) {
		t.Fatalf("%s params: %+v, want %+v", method, req.Params, want)
	}
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeRunUnresolved, Detail: "private-diagnostic"})
	if tuiStep(t, m, cmd) != nil || m.work != nil || len(m.agentControl.pending) != 1 || strings.Contains(m.View().Content, "private-diagnostic") {
		t.Fatalf("unknown %s retried, unlocked or leaked a diagnostic", method)
	}
	return req
}

func TestWorkbenchFlowDisconnectedStart(t *testing.T) {
	w := workbenchBlank(t)
	m, path := w.m, w.m.cfg.Workspace
	m.input.SetValue("original question")
	tuiViewContains(t, m, "可能计费")
	cmd := tuiPress(m, tea.KeyEnter)
	req := tuiRequest(t, w.peer, "start_turn")
	if !reflect.DeepEqual(req.Params, localipc.StartTurnParams{Workspace: path, Input: "original question"}) || !m.agentStartBlocked() || m.input.Value() != "" {
		t.Fatal("start lost the target or did not lock before dispatch")
	}
	m.input.SetValue("new draft")
	_ = w.peer.Close()
	if tuiStep(t, m, cmd) != nil || !m.agentStartBlocked() {
		t.Fatal("disconnect retried or released a start")
	}
	m.client, w.peer = starsTestClient(t, m.ctx, tuiRestarted)
	m.switchWorkspace(t.TempDir(), CoreTarget{})
	if m.agentStartBlocked() || m.input.Value() != "" {
		t.Fatal("another project inherited a locked start")
	}
	m.switchWorkspace(path, CoreTarget{})
	if tuiPress(m, tea.KeyEnter) != nil || m.work != nil || m.input.Value() != "new draft" {
		t.Fatal("workspace switch reissued the original start or lost the edit")
	}
	tuiPress(m, tea.KeyF9)
	tuiViewContains(t, m, req.InstanceID, req.Method, req.RequestID)
	started := localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiRun1}
	w.workbenchReceipt(req, nil)
	w.workbenchReceipt(req, localipc.Result{RequestID: tuiRun2, Value: started})
	if !m.agentStartBlocked() || strings.Contains(m.View().Content, "original question") {
		t.Fatal("unrelated receipt unlocked the start or disclosed the question")
	}
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: started})
	if m.agentStartBlocked() || m.input.Value() != "new draft" || m.root.TreeID != "" {
		t.Fatal("verified start consumed later edits or redirected the view")
	}
	tuiViewContains(t, m, tuiTreeA, tuiRun1)
}

func TestWorkbenchFlowLateStartAndManualVerification(t *testing.T) {
	w := workbenchBlank(t)
	m, path := w.m, w.m.cfg.Workspace
	m.input.SetValue("first")
	cmd := tuiPress(m, tea.KeyEnter)
	first := tuiRequest(t, w.peer, "start_turn")
	tuiPress(m, tea.KeyF9)
	tuiPress(m, 'v')
	if m.agentControl.panel.manual {
		t.Fatal("offered manual verification during dispatch")
	}
	tuiPress(m, tea.KeyEscape)
	tuiSend(t, w.peer, localipc.Result{RequestID: first.RequestID, Value: localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiRun1}})
	if tuiStep(t, m, cmd) != nil || !m.agentStartBlocked() || m.root.TreeID != "" {
		t.Fatal("late success unlocked the original start or opened the tree")
	}
	m.switchWorkspace(t.TempDir(), CoreTarget{})
	m.input.SetValue("second")
	cmd = tuiPress(m, tea.KeyEnter)
	second := tuiRequest(t, w.peer, "start_turn")
	tuiSend(t, w.peer, localipc.Error{RequestID: second.RequestID, Code: localipc.CodeRunUnresolved})
	tuiStep(t, m, cmd)
	tuiPress(m, tea.KeyF9)
	tuiPress(m, tea.KeyTab)
	tuiViewContains(t, m, second.RequestID)
	tuiPress(m, 'n')
	if workbenchConfirm(t, m) != nil || m.work != nil || m.agentStartBlocked() || m.input.Value() != "second" {
		t.Fatal("manual verification failed to retain the unsent draft exactly once")
	}
	tuiPress(m, tea.KeyEscape)
	m.switchWorkspace(path, CoreTarget{})
	if !m.agentStartBlocked() || len(m.agentControl.pending) != 1 {
		t.Fatal("verification unlocked another project's request")
	}
	tuiPress(m, tea.KeyF9)
	tuiViewContains(t, m, first.RequestID)
}

func TestWorkbenchFlowEditedDraftAfterReceipt(t *testing.T) {
	for _, text := range []string{"review", "review the next patch"} {
		t.Run(text, func(t *testing.T) {
			w := workbenchBlank(t)
			m := w.m
			m.input.SetValue("review")
			req := w.workbenchUnknown(tuiPress(m, tea.KeyEnter), "start_turn", localipc.StartTurnParams{Workspace: m.cfg.Workspace, Input: "review"})
			if m.input.Value() != "review" {
				t.Fatal("unknown request did not keep its original draft visible")
			}
			m.input.SetValue(text)
			tuiPress(m, tea.KeyF9)
			w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiRun1}})
			want := text
			if text == "review" {
				want = ""
			}
			if m.agentStartBlocked() || m.input.Value() != want {
				t.Fatalf("after receipt got %q, want %q", m.input.Value(), want)
			}
		})
	}
}

func workbenchQueue(mode string, items ...localipc.SteerItem) localipc.TurnSteersResult {
	return localipc.TurnSteersResult{HeadSeq: 9, StartSeq: 1, BindingSeq: 1, RunID: tuiRun1, Mode: mode, Items: append([]localipc.SteerItem{}, items...)}
}

func (w *tuiFeatureWire) workbenchSteers(cmd tea.Cmd, item string, page localipc.TurnSteersResult) tea.Cmd {
	w.t.Helper()
	p := localipc.GetTurnSteersParams{Workspace: w.m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, SteerID: item}
	return w.turnRead(cmd, localipc.GetTurnSteers, p)(page)
}

func TestWorkbenchFlowGuideAndQueue(t *testing.T) {
	for _, mode := range []string{"live", "queue"} {
		t.Run(mode, func(t *testing.T) {
			w := tuiOpenFeatureView(t, tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 9), 110, 32)
			m := w.m
			m.input.SetValue("ordinary draft")
			if tuiPress(m, tea.KeyEnter) != nil || m.work != nil {
				t.Fatal("busy Enter sent a draft")
			}
			page := workbenchQueue(mode)
			w.workbenchSteers(tuiPress(m, tea.KeyF9), "", page)
			tuiPress(m, 'e')
			m.Update(tea.PasteMsg{Content: "/new"})
			tuiPress(m, tea.KeyEnter)
			label := map[string]string{"live": "引导本轮", "queue": "排队续轮"}[mode]
			tuiViewContains(t, m, label, "额外计费", "/new")
			workbenchNarrow(t, m)
			tuiPress(m, tea.KeyEscape)
			if !m.agentControl.panel.editing || m.input.Value() != "ordinary draft" {
				t.Fatal("Esc did not return to the independent guidance editor")
			}
			tuiPress(m, tea.KeyEnter)
			stale := page
			stale.BindingSeq++
			if w.workbenchSteers(workbenchConfirm(t, m), "", stale) != nil || m.work != nil || m.agentControl.panel.review != nil {
				t.Fatal("guidance sent after the reviewed binding changed")
			}
			tuiPress(m, 'e')
			tuiPress(m, tea.KeyEnter)
			m.Update(tea.PasteMsg{Content: "not part of the review"})
			cmd := w.workbenchSteers(workbenchConfirm(t, m), "", page)
			req := w.workbenchUnknown(cmd, localipc.SteerTurn, localipc.SteerTurnParams{
				Workspace: m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, StartSeq: 1, BindingSeq: 1, Input: "/new"})
			w.workbenchSteers(tuiPress(m, 'q'), "", page)
			tuiPress(m, 'e')
			tuiPress(m, 'd')
			if m.agentControl.panel.editing || !m.agentStartBlocked() || m.input.Value() != "ordinary draft" {
				t.Fatal("unknown guidance became editable or returned to the composer")
			}
			tuiPress(m, tea.KeyEscape)
			tuiPress(m, tea.KeyF9)
			w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.SteerTurnResult{SteerID: req.RequestID, QueuedSeq: 10}})
			if m.agentStartBlocked() || m.agentControl.drafts[m.agentScope()] != nil || m.input.Value() != "ordinary draft" {
				t.Fatal("guidance receipt consumed the wrong draft")
			}
		})
	}
}

func TestWorkbenchFlowWithdrawHeld(t *testing.T) {
	w := tuiOpenFeatureView(t, tuiRoot(tuiTreeA, tuiRun1, "completed", "", 1, 9), 100, 24)
	m := w.m
	m.input.SetValue("existing")
	const text = "暂停项"
	item := localipc.SteerItem{SteerID: tuiChild, QueuedSeq: 3, UpdatedSeq: 6, State: "held",
		Input: &localipc.HistoryInput{Kind: "user", State: "recorded", Text: text, Bytes: len(text)}}
	key := tea.KeyF9
	for _, state := range []string{"sending", "applied", "unknown", "withdrawn", "queued", "deferred"} {
		other := item
		other.State = state
		w.workbenchSteers(tuiPress(m, key), "", workbenchQueue("disabled", other))
		key = 'r'
		tuiPress(m, 't')
		if m.agentControl.panel.review != nil {
			t.Fatal("took back non-held guidance", state)
		}
		tuiPress(m, 'w')
		if (m.agentControl.panel.review != nil) != (state == "queued" || state == "deferred") {
			t.Fatal("wrong withdrawal eligibility", state)
		}
		if m.agentControl.panel.review != nil {
			tuiPress(m, tea.KeyEscape)
		}
	}
	page := workbenchQueue("disabled", item)
	w.workbenchSteers(tuiPress(m, 'r'), "", page)
	tuiPress(m, 't')
	changed := item
	changed.UpdatedSeq++
	if w.workbenchSteers(workbenchConfirm(t, m), item.SteerID, workbenchQueue("disabled", changed)) != nil || m.work != nil {
		t.Fatal("withdrawal submitted against a changed item")
	}
	tuiPress(m, 't')
	cmd := w.workbenchSteers(workbenchConfirm(t, m), item.SteerID, page)
	req := w.workbenchUnknown(cmd, localipc.WithdrawSteer, localipc.WithdrawSteerParams{
		Workspace: m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, SteerID: item.SteerID})
	if m.input.Value() != "existing" || !m.agentStartBlocked() {
		t.Fatal("unconfirmed withdrawal restored text or allowed a start")
	}
	tuiPress(m, tea.KeyEscape)
	m.switchWorkspace(m.cfg.Workspace, CoreTarget{})
	tuiPress(m, tea.KeyF9)
	tuiPress(m, 'v')
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	if m.input.Value() != "" || m.drafts[tuiTreeA] != "existing\n"+text {
		t.Fatal("withdrawal did not append once to the original tree")
	}
}

func TestWorkbenchFlowInteractionReceiptAfterExpiry(t *testing.T) {
	for _, kind := range []string{localipc.QuestionKind, localipc.ApprovalKind} {
		t.Run(kind, func(t *testing.T) {
			p := localipc.Pending{Kind: kind, TaskID: tuiGrandA, ID: "9"}
			w := tuiOpenFeatureView(t, tuiInteractionRoot(p), 100, 32)
			m := w.m
			detail := tuiInteractionDetail(p)
			m.Update(tuiInteractionReply(t, w.peer, w.splitCheck(), detail.InteractionParams, detail))
			var want any = localipc.QuestionParams{TreeID: tuiTreeA, TaskID: p.TaskID, QuestionID: p.ID, Answer: "reply"}
			if kind == localipc.ApprovalKind {
				tuiPress(m, tea.KeyDown)
				want = localipc.ApprovalParams{TreeID: tuiTreeA, TaskID: p.TaskID, ApprovalID: p.ID, Decision: "deny"}
			} else {
				m.Update(tea.PasteMsg{Content: "reply"})
			}
			req := w.workbenchUnknown(tuiPress(m, tea.KeyEnter), "answer_"+kind, want)
			if tuiPress(m, tea.KeyEnter) != nil || m.work != nil {
				t.Fatal("unknown response resubmitted")
			}
			tuiInteractionEvent(t, w.peer, w.sub, 10, "interaction.answered", p)
			tuiStep(t, m, w.next)
			if len(m.root.Pending) != 0 || len(m.agentControl.pending) != 1 {
				t.Fatal("another endpoint answering released the original request")
			}
			tuiPress(m, tea.KeyF9)
			w.workbenchReceipt(req, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeInteractionNotPending})
			if len(m.agentControl.pending) != 0 {
				t.Fatal("original rejection did not settle the answer")
			}
			tuiViewContains(t, m, "其他端处理")
		})
	}
}

func TestWorkbenchFlowCancelAdmissionAndRun(t *testing.T) {
	w := tuiOpenFeatureView(t, tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 2), 100, 28)
	m := w.m
	admit := coreEventData{ParentTaskID: tuiTreeA, TaskID: tuiChild}
	w.event(tuiTaskEvent(t, 3, "task.admitted", admit))
	tuiPress(m, tea.KeyF5)
	tuiPress(m, tea.KeyDown)
	tuiPress(m, 'c')
	tuiViewContains(t, m, "执行 #3")
	w.event(tuiTaskEvent(t, 4, "task.state", coreEventData{TaskID: tuiChild, AdmissionSeq: 3, State: "failed"}))
	w.event(tuiTaskEvent(t, 5, "task.admitted", admit))
	if workbenchConfirm(t, m) != nil || m.work != nil {
		t.Fatal("stale review cancelled a later admission")
	}
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, 'c')
	req := w.workbenchUnknown(workbenchConfirm(t, m), localipc.CancelTask, localipc.CancelTaskParams{
		Workspace: m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, TaskID: tuiChild, AdmissionSeq: 5})
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyEscape)
	if m.confirm != m.turnView() || tuiPress(m, tea.KeyEnter) != nil || m.work != nil || m.cancelSent {
		t.Fatal("unknown subtree cancellation allowed a competing run cancellation")
	}
	tuiPress(m, tea.KeyF9)
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	if m.root.TreeState[m.tasks.index[tuiChild]].State != "admitted" || m.cancelSent {
		t.Fatal("acceptance was treated as termination or as cancelling the whole turn")
	}
	tuiViewContains(t, m, "等待实际终态")
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyEscape)
	req = w.workbenchUnknown(tuiPress(m, tea.KeyEnter), "cancel_run", localipc.RunParams{TreeID: tuiTreeA, RunID: tuiRun1})
	tuiPress(m, tea.KeyF5)
	tuiPress(m, 'c')
	if m.work != nil || m.agentControlActive() && m.agentControl.panel.review != nil {
		t.Fatal("offered a subtree cancel while run cancellation was unresolved")
	}
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, tea.KeyF9)
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	if !m.cancelSent || m.root.State != "running" || len(m.agentControl.pending) != 0 {
		t.Fatal("run cancellation did not wait for a terminal event")
	}
}

func TestWorkbenchFlowLostLeaseRequiresProof(t *testing.T) {
	w := workbenchBlank(t)
	m, path := w.m, w.m.cfg.Workspace
	row := workbenchSession(path, tuiTreeA, "unresolved")
	page := localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{row}}
	list := localipc.ListSessionsParams{Workspace: path, Limit: 50}
	w.workbenchDirectory(page)
	done := runConnectCmd(t, tuiPress(m, tea.KeyEnter))
	req := tuiRequest(t, w.peer, localipc.RootView)
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeRunUnresolved})
	index := tuiRequest(t, w.peer, localipc.ListSessions)
	if index.Params != list {
		t.Fatal("lost lease rechecked a different session index")
	}
	tuiSend(t, w.peer, localipc.Result{RequestID: index.RequestID, Value: page})
	m.Update(<-done)
	tuiPress(m, tea.KeyF9)
	done = runConnectCmd(t, tuiPress(m, 'l'))
	index = tuiRequest(t, w.peer, localipc.ListSessions)
	tuiSend(t, w.peer, localipc.Result{RequestID: index.RequestID, Value: page})
	queue := tuiRequest(t, w.peer, localipc.GetTurnSteers)
	if index.Params != list || queue.Params != (localipc.GetTurnSteersParams{Workspace: path, TreeID: tuiTreeA}) {
		t.Fatal("lost lease checked the wrong target")
	}
	tuiSend(t, w.peer, localipc.Result{RequestID: queue.RequestID, Value: workbenchQueue("disabled")})
	m.Update(<-done)
	tuiViewContains(t, m, "外部影响", tuiRun1)
	tuiPress(m, tea.KeyRight)
	if tuiPress(m, tea.KeyEnter) != nil || m.work != nil {
		t.Fatal("resolved a lease without verifying the process")
	}
	tuiPress(m, tea.KeySpace)
	tuiPress(m, 'c')
	if m.agentControl.panel.checked {
		t.Fatal("changing the verdict retained the prior confirmation")
	}
	tuiPress(m, tea.KeySpace)
	req = w.workbenchUnknown(workbenchConfirm(t, m), localipc.ResolveRootRun, localipc.ResolveRootRunParams{
		Workspace: path, TreeID: tuiTreeA, BaseHeadSeq: 9, State: "cancelled", Confirmed: true})
	tuiPress(m, 'q')
	if tuiPress(m, 'l') != nil || m.agentControl.panel.review != nil {
		t.Fatal("unknown verdict was offered again")
	}
	tuiPress(m, 'v')
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	if m.phase != coreBlocked || len(m.agentControl.pending) != 0 || m.sessionBook.pages[sessionScope{workspace: m.cfg.Workspace}].Sessions != nil {
		t.Fatal("verdict reopened or retained the unresolved session index")
	}
}

func TestWorkbenchFlowUnverifiedRunCannotResolve(t *testing.T) {
	w := tuiOpenFeatureView(t, tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 9), 100, 24)
	m := w.m
	m.Update(coreStreamMsg{gen: m.gen, stream: m.stream, err: localipc.Error{Code: localipc.CodeRunUnresolved}})
	tuiPress(m, tea.KeyF9)
	if tuiPress(m, 'l') != nil || m.agentControl.panel.review != nil || m.work != nil {
		t.Fatal("a stream error was accepted as proof of lost lease")
	}
}
