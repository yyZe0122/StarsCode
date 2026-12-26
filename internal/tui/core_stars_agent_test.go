package tui

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestAgentWorkflowCoreOnlyAndOrdinaryKeys(t *testing.T) {
	for _, which := range []string{"ordinary", "without workflows", "ephemeral without workflows"} {
		t.Run(which, func(t *testing.T) {
			m, peer := starsTestModel(t)
			p := localipc.Pending{TaskID: tuiTreeA, Kind: localipc.ApprovalKind, ID: "8"}
			root := tuiInteractionRoot(p)
			switch which {
			case "without workflows":
				m.client, peer = tuiInteractionClient(t, m.ctx)
				root.TreeKind = localipc.TreeKindWorkflow
			case "ephemeral without workflows":
				conn, server := tuiPipe(t, m.ctx)
				peer = server
				ready := make(chan *coreclient.Client, 1)
				go func() {
					c, err := coreclient.Open(m.ctx, conn, tuiHandshake, nil)
					if err != nil {
						t.Error(err)
					}
					ready <- c
				}()
				hello := tuiRead(t, peer).(localipc.Hello)
				tuiSend(t, peer, localipc.HelloAck{Major: hello.Major, Minor: hello.Minor, Mode: localipc.ModeEphemeral, Capabilities: hello.Capabilities, InstanceID: tuiInstance})
				m.client, m.cfg.Persistent = <-ready, false
				root.TreeKind = localipc.TreeKindWorkflow
			}
			m.input.SetValue("普通草稿")
			m.replaceRoot(root)
			m.follow()
			tuiSubscribe(t, peer, tuiTreeA, root.HeadSeq, root.HeadSeq)
			d := tuiInteractionDetail(p)
			m.Update(tuiInteractionReply(t, peer, tuiPress(m, tea.KeyF6), d.InteractionParams, d))
			tuiPress(m, tea.KeyUp)
			submit := tuiPress(m, tea.KeyEnter)
			req := tuiRequest(t, peer, "answer_approval")
			tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
			tuiStep(t, m, submit)
			tuiPress(m, tea.KeyEscape)
			tuiPress(m, tea.KeyEscape)
			if m.confirm != m.turnView() || m.stars.open || m.input.Value() != "普通草稿" {
				t.Fatal("ordinary cancellation confirmation changed")
			}
			submit = tuiPress(m, tea.KeyEnter)
			req = tuiRequest(t, peer, "cancel_run")
			tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
			tuiStep(t, m, submit)
			if !m.cancelSent || m.stars.open || len(m.stars.controls.pending) != 0 {
				t.Fatal("ordinary write was redirected")
			}
		})
	}
}

func agentWorkflow(t *testing.T) (*coreModel, net.Conn) {
	t.Helper()
	m, peer := starsTestModel(t)
	m.cfg.Workspace = "/乙"
	root := tuiRoot(tuiTreeB, tuiRun1, "running", "", 1, 8)
	root.TreeKind = localipc.TreeKindWorkflow
	root.TreeState[0].State = "waiting"
	root.Pending = []localipc.Pending{{TaskID: tuiTreeB, Kind: localipc.ApprovalKind, ID: "8"}}
	m.replaceRoot(root)
	if m.hasPanel() || m.checkInteraction() != nil || m.stars.open {
		t.Fatal("workflow pending item took focus in Agent")
	}
	m.input.SetValue("保留普通草稿")
	return m, peer
}

func agentGraphReply(t *testing.T, peer net.Conn, run string) {
	t.Helper()
	page := starsTestGraph()
	page.HeadSeq, page.StateSeq = 10, 6
	n, s := page.Items[2].Node, page.Items[3].Node
	s.TaskID, s.RunID, s.AdmissionSeq, s.Valid = tuiTreeB, run, 1, true
	n.TaskID, n.RunID, n.AdmissionSeq = tuiChild, run, 3
	page.Items[4].State.RunID = run
	starsTestSnapshot(t, peer, localipc.WorkflowViewParams{Workspace: "/乙", TreeID: tuiTreeB}, page)
}

func agentControlCheck(t *testing.T, method string) (*coreModel, net.Conn, tea.Cmd) {
	t.Helper()
	m, peer := agentWorkflow(t)
	key := tea.KeyF6
	if method == "cancel_run" {
		key = tea.KeyEscape
	}
	step := tuiPress(m, key)
	w := m.stars.watch
	if w == nil || m.work != nil || m.confirm.gen != 0 {
		t.Fatal("Agent created a separate write or confirmation")
	}
	agentGraphReply(t, peer, tuiRun1)
	step = tuiStep(t, m, step)
	starsTestSubscribe(t, peer, 6)
	if method == "answer_approval" {
		batch := step().(tea.BatchMsg)
		done := runConnectCmd(t, batch[1])
		controlDetail(t, peer, w, controlApproval())
		m.Update(<-done)
		tuiViewContains(t, m, "严格验收", "审批 #8")
		tuiPress(m, tea.KeyUp)
		tuiPress(m, tea.KeyEnter)
	} else {
		tuiViewContains(t, m, "取消整轮", "保留实例", tuiRun1, tuiTreeB)
	}
	return m, peer, controlConfirm(t, m)
}

func TestAgentWorkflowQueuedControlCheckExpires(t *testing.T) {
	for _, method := range []string{"answer_approval", "cancel_run"} {
		t.Run(method, func(t *testing.T) {
			m, peer, check := agentControlCheck(t, method)
			p := m.stars.controls.panel
			stream := m.follow()
			sub := tuiSubscribe(t, peer, tuiTreeB, 8, 8)
			event := tuiEvent(t, tuiTreeB, 9, "run.started", coreEventData{RunID: tuiRun2, Selection: m.root.Selection})
			if method == "answer_approval" {
				event = tuiEvent(t, tuiTreeB, 9, "interaction.answered", coreEventData{RunID: tuiRun1, TaskID: tuiTreeB, Kind: localipc.ApprovalKind, ID: "8"})
			}
			tuiSend(t, peer, localipc.Event{SubscriptionID: sub, Event: event})
			tuiStep(t, m, stream)
			if p.page != "expired" || p.read != nil || p.review != nil || p.card != nil {
				t.Fatal("Agent event did not invalidate the queued review")
			}
			if tuiStep(t, m, check) != nil || len(m.stars.controls.pending) != 0 || m.work != nil ||
				m.stars.controls.panel != p || p.page != "expired" || strings.Contains(m.View().Content, "严格验收") {
				t.Fatal("expired check submitted or restored a stale review")
			}
		})
	}
}

func TestAgentWorkflowKeysShareControlReceipt(t *testing.T) {
	for _, method := range []string{"answer_approval", "cancel_run"} {
		t.Run(method, func(t *testing.T) {
			m, peer, cmd := agentControlCheck(t, method)
			w := m.stars.watch
			check := runConnectCmd(t, cmd)
			if method == "answer_approval" {
				controlDetail(t, peer, w, controlApproval())
			} else {
				controlRoot(t, peer, w, nil)
			}
			controlCheckGraph(t, peer, w)
			_, submit := m.Update(<-check)
			done := runConnectCmd(t, submit)
			req := tuiRequest(t, peer, method)
			lock := m.stars.controls.find(tuiTreeB)
			if lock == nil || lock.attempt.Key().RequestID != req.RequestID || lock.run != tuiRun1 {
				t.Fatal("missing shared receipt")
			}
			tuiPress(m, tea.KeyEscape)
			tuiPress(m, tea.KeyF4)
			if m.hasPanel() || m.stars.open || m.input.Value() != "保留普通草稿" {
				t.Fatal("lost Agent state on return")
			}
			tuiPress(m, tea.KeyF6)
			if p := m.stars.controls.panel; p == nil || p.receipt != lock || m.work != nil || lock.job == nil {
				t.Fatal("F6 bypassed an in-flight request")
			}
			tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
			m.Update(<-done)
			if m.stars.controls.find(tuiTreeB) != lock || lock.job != nil {
				t.Fatal("late response unlocked a reopened receipt")
			}
			tuiPress(m, tea.KeyF4)
			coreOnly, _ := tuiInteractionClient(t, m.ctx)
			m.finishWork(&coreWork{kind: coreLoad, gen: m.gen, result: coreWorkResult{client: coreOnly, replay: true}})
			m.replacePending(m.root.Pending)
			if m.hasPanel() || m.checkInteraction() != nil {
				t.Fatal("losing workflows reopened a locked Agent card")
			}
			tuiPress(m, tea.KeyEscape)
			tuiPress(m, tea.KeyEnter)
			if p := m.stars.controls.panel; p == nil || p.receipt != lock || m.confirm.gen != 0 || m.work != nil {
				t.Fatal("losing workflows bypassed the original lock")
			}
			tuiViewContains(t, m, req.RequestID, tuiRun1, method)
		})
	}
}

func TestAgentWorkflowReconnectDropsOldConfirmation(t *testing.T) {
	ctx := tuiTestContext(t)
	client, peer := tuiInteractionClient(t, ctx)
	m := tuiTestModel(t, ctx, tuiConfig(t, client, CoreTarget{TreeID: tuiTreeA}, nil))
	item := localipc.Pending{TaskID: tuiTreeA, Kind: localipc.ApprovalKind, ID: "8"}
	root := tuiInteractionRoot(item)
	root.TreeKind = localipc.TreeKindWorkflow
	_, ask := tuiSplitInteraction(t, tuiReplyRoot(t, m, peer, m.Init(), root))
	tuiSubscribe(t, peer, tuiTreeA, 9, 9)
	d := tuiInteractionDetail(item)
	m.Update(tuiInteractionReply(t, peer, ask, d.InteractionParams, d))
	tuiPress(m, tea.KeyUp)
	previous := m.currentInteraction()
	m.input.SetValue("保留文字")
	granted, _ := starsTestClient(t, ctx, tuiInstance)
	m.finishWork(&coreWork{kind: coreLoad, gen: m.gen, result: coreWorkResult{client: granted, replay: true}})
	if m.hasPanel() || m.stars.open || m.submitInteraction(previous) != nil || m.interactions.cards[0].choice != -1 {
		t.Fatal("old approval survived gaining workflows")
	}
	coreOnly, _ := tuiInteractionClient(t, ctx)
	m.finishWork(&coreWork{kind: coreLoad, gen: m.gen, result: coreWorkResult{client: coreOnly, replay: true}})
	if m.submitInteraction(previous) != nil || tuiPress(m, tea.KeyEnter) != nil || m.work != nil || m.input.Value() != "保留文字" {
		t.Fatal("old confirmation reused after losing workflows")
	}
}

func TestAgentWorkflowJumpExpires(t *testing.T) {
	for _, scenario := range []string{"leave", "help", "new run", "replaced item", "changed while confirming"} {
		t.Run(scenario, func(t *testing.T) {
			m, peer := agentWorkflow(t)
			key, run := tea.KeyF6, tuiRun1
			if scenario == "new run" || scenario == "changed while confirming" {
				key = tea.KeyEscape
			}
			step := tuiPress(m, key)
			if scenario == "new run" {
				run = tuiRun2
			}
			agentGraphReply(t, peer, run)
			reply := step()
			switch scenario {
			case "leave":
				tuiPress(m, tea.KeyF4)
			case "help":
				tuiPress(m, '?')
			case "replaced item":
				m.replacePending([]localipc.Pending{{TaskID: tuiTreeB, Kind: localipc.ApprovalKind, ID: "9"}})
			}
			m.Update(reply)
			p := m.stars.controls.panel
			switch scenario {
			case "help", "leave":
				if p != nil || m.stars.open != (scenario == "help") || m.stars.help != m.stars.open {
					t.Fatal("late graph stole focus")
				}
			case "changed while confirming":
				tuiPress(m, tea.KeyRight)
				event := tuiEvent(t, tuiTreeB, 11, "run.started", coreEventData{RunID: tuiRun2, Selection: m.root.Selection})
				if _, err := m.projectEvent(event); err != nil || m.root.TreeKind != localipc.TreeKindWorkflow || m.root.RunID != tuiRun2 {
					t.Fatal("missing automatic continuation", err)
				}
				if tuiPress(m, tea.KeyEnter) != nil || !strings.Contains(m.View().Content, "已失效") {
					t.Fatal("old confirmation survived automatic continuation")
				}
			default:
				if p == nil || p.page != "expired" || p.read != nil || p.review != nil {
					t.Fatal("shortcut silently followed a different target")
				}
			}
			if m.work != nil || len(m.stars.controls.pending) != 0 || m.input.Value() != "保留普通草稿" {
				t.Fatal("abandoned shortcut wrote data or replaced draft")
			}
		})
	}
}

func TestAgentWorkflowCoreOnlyAnswerSurvivesNewGrant(t *testing.T) {
	m, _ := agentWorkflow(t)
	old, peer := tuiInteractionClient(t, m.ctx)
	t.Cleanup(func() { _ = old.Close() })
	m.client = old
	m.follow()
	tuiSubscribe(t, peer, tuiTreeB, 8, 8)
	d := controlApproval()
	d.Kind, d.Summary, d.Effects = localipc.QuestionKind, "", nil
	d.Question, d.Multiple = "选择", new(false)
	m.replacePending([]localipc.Pending{{TaskID: d.TaskID, Kind: d.Kind, ID: d.ID}})
	m.Update(tuiInteractionReply(t, peer, tuiPress(m, tea.KeyF6), d.InteractionParams, d))
	m.Update(tea.PasteMsg{Content: "原答案"})
	submit := tuiPress(m, tea.KeyEnter)
	req := tuiRequest(t, peer, "answer_question")
	other, peer2 := starsTestClient(t, m.ctx, tuiRestarted)
	m.client = other
	step := tuiPress(m, tea.KeyF4)
	agentGraphReply(t, peer2, tuiRun1)
	tuiStep(t, m, step)
	starsTestSubscribe(t, peer2, 6)
	tuiPress(m, 'm')
	if m.stars.controls.panel != nil {
		t.Fatal("in-flight answer did not block the same tree")
	}
	tuiSend(t, peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeRunUnresolved})
	tuiStep(t, m, submit)
	tuiPress(m, 'm')
	want := localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, Method: req.Method, RequestID: req.RequestID}
	w := m.stars.controls.find(tuiTreeB)
	if w == nil || w.receiptQuery() != want || m.stars.controls.panel.receipt != w || w.pending != d.ID {
		t.Fatal("old answer lost its receipt after gaining workflows")
	}
	for _, valid := range []bool{false, true} {
		check := runConnectCmd(t, tuiPress(m, 'r'))
		query := tuiRequest(t, peer2, localipc.GetCommandReceipt)
		if query.Params != want {
			t.Fatal("wrong original receipt", query.Params)
		}
		var result any = localipc.Empty{}
		if !valid {
			result = localipc.StatusResult{State: "completed"}
		}
		raw, err := localipc.EncodeFrame(localipc.Result{RequestID: req.RequestID, Value: result})
		if err != nil {
			t.Fatal(err)
		}
		tuiSend(t, peer2, localipc.Result{RequestID: query.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}}})
		m.Update(<-check)
		if (m.stars.controls.find(tuiTreeB) == nil) != valid {
			t.Fatal("receipt type was not checked")
		}
	}
}

func TestAgentWorkflowCoreOnlyGroupNotFoundStaysLocked(t *testing.T) {
	ctx := tuiTestContext(t)
	client, peer := tuiInteractionClient(t, ctx)
	m := tuiTestModel(t, ctx, tuiConfig(t, client, CoreTarget{TreeID: tuiTreeA}, nil))
	item := localipc.Pending{TaskID: tuiGrandA, Kind: localipc.QuestionKind, ID: "9"}
	root := tuiInteractionRoot(item)
	root.TreeKind = localipc.TreeKindWorkflow
	_, ask := tuiSplitInteraction(t, tuiReplyRoot(t, m, peer, m.Init(), root))
	tuiSubscribe(t, peer, tuiTreeA, 9, 9)
	d := tuiGroupDetail(item)
	d.Questions = d.Questions[:2]
	m.Update(tuiInteractionReply(t, peer, ask, d.InteractionParams, d))
	tuiPress(m, tea.KeyDown)
	tuiPress(m, tea.KeyEnter)
	tuiPress(m, tea.KeySpace)
	cmd := tuiPress(m, tea.KeyEnter)
	req := tuiRequest(t, peer, "answer_question")
	tuiSend(t, peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeNotFound})
	tuiStep(t, m, cmd)
	if m.hasPanel() || m.stars.open {
		t.Fatal("unknown group outcome took focus")
	}
	tuiPress(m, tea.KeyF6)
	lock := m.stars.controls.find(tuiTreeA)
	if lock == nil || lock.receiptQuery().RequestID != req.RequestID || m.stars.controls.panel.receipt != lock {
		t.Fatal("missing question cleared a group receipt")
	}
}

func TestAgentWorkflowCoreOnlyCancelNeverRetries(t *testing.T) {
	ctx := tuiTestContext(t)
	once, peer := tuiPipe(t, ctx)
	var calls atomic.Int32
	dial := func(context.Context) (net.Conn, error) {
		if calls.Add(1) != 1 {
			return nil, net.ErrClosed
		}
		return once, nil
	}
	client, main := tuiScriptClient(t, ctx, dial)
	m := tuiTestModel(t, ctx, tuiConfig(t, client, CoreTarget{}, dial))
	m.Init()
	root := tuiRoot(tuiTreeA, tuiRun1, "running", "", 1, 8)
	root.TreeKind = localipc.TreeKindWorkflow
	m.replaceRoot(root)
	m.follow()
	tuiSubscribe(t, main, tuiTreeA, 8, 8)
	tuiPress(m, tea.KeyEscape)
	submit := tuiPress(m, tea.KeyEnter)
	tuiReplyHello(t, peer, tuiInstance)
	req := tuiRequest(t, peer, "cancel_run")
	_ = peer.Close()
	tuiStep(t, m, submit)
	tuiPress(m, tea.KeyF6)
	if p := m.stars.controls.panel; p == nil || p.receipt == nil || p.receipt.receiptQuery().RequestID != req.RequestID ||
		calls.Load() != 1 || m.client != client || client.Disconnected() {
		t.Fatal("core-only cancel was retried or lost its receipt")
	}
}
