package tui

import (
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type tuiHandoffHost struct {
	*tuiHost
	other  localipc.RootViewSnapshot
	body   string
	start  func(localipc.StartTurnParams) (localipc.StartTurnResult, error)
	info   func(localipc.RunParams) (localipc.TurnHandoffResult, error)
	cancel func(localipc.RunParams) error
}

func (h *tuiHandoffHost) RootView(p localipc.RootViewParams) (localipc.RootViewResult, error) {
	if p.TreeID == h.other.TreeID {
		return localipc.RootViewResult{RootView: h.other}, nil
	}
	return h.tuiHost.RootView(p)
}

func (h *tuiHandoffHost) PrepareHandoff(p localipc.PrepareHandoffParams) (localipc.PrepareHandoffResult, error) {
	body := h.body
	if p.Body != nil {
		body = *p.Body
	}
	return tuiHandoffResult(h.root, p.Driver, p.Model, body), nil
}

func (h *tuiHandoffHost) GetTurnHandoff(p localipc.RunParams) (localipc.TurnHandoffResult, error) {
	if h.info != nil {
		return h.info(p)
	}
	return localipc.TurnHandoffResult{}, nil
}

func (h *tuiHandoffHost) StartTurn(p localipc.StartTurnParams) (localipc.StartTurnResult, error) {
	h.starts.Add(1)
	return h.start(p)
}

func (h *tuiHandoffHost) CancelRun(p localipc.RunParams) error {
	h.cancels.Add(1)
	return h.cancel(p)
}

func tuiHandoffServer(t *testing.T, instance string, host *tuiHandoffHost) (*localipc.Server, coreclient.Handshake) {
	t.Helper()
	handshake := tuiHandshake
	handshake.Capabilities = append(slices.Clone(handshake.Capabilities), localipc.GroupCore, localipc.GroupCore)
	server, err := localipc.NewServer(instance, localipc.ModePersistent, handshake.Capabilities, host, ipcTestStore(t))
	if err != nil {
		t.Fatal(err)
	}
	return server, handshake
}

func tuiHandoffClient(t *testing.T, ctx context.Context, conn net.Conn, handshake coreclient.Handshake, redial coreclient.Redial) *coreclient.Client {
	t.Helper()
	c, err := coreclient.Open(ctx, conn, handshake, redial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestCoreTUIHandoffLostReceiptRecoversOnlyOnce(t *testing.T) {
	for _, name := range []string{"same instance", "same instance with pinned source", "same instance after tree switch", "changed instance", "redial failed", "second receipt lost", "conflicting binding"} {
		t.Run(name, func(t *testing.T) {
			ctx := tuiTestContext(t)
			a := tuiHandoffRoot()
			pinned := name == "same instance with pinned source"
			b := tuiRoot(tuiTreeB, tuiRun1, "running", "tree B", 1, 5)
			const body = "/exact summary\n汉字"
			want := tuiHandoffResult(a, "codex", "desk/one", body)
			selected := want.Target
			selected.BackendRef = "fixture-thread"
			allowStart := make(chan struct{})
			host := &tuiHandoffHost{
				tuiHost: &tuiHost{root: a}, other: b, body: body,
				info: func(p localipc.RunParams) (localipc.TurnHandoffResult, error) {
					if p != (localipc.RunParams{TreeID: tuiTreeA, RunID: tuiChild}) {
						return localipc.TurnHandoffResult{}, localipc.CommandError("not_found")
					}
					r := localipc.TurnHandoffRecord{HandoffMetadata: want.HandoffMetadata, State: localipc.HandoffPending, Effective: want.Source}
					r.Target = selected
					if name == "conflicting binding" {
						r.Source.Selection.BackendRef = "another-source"
						r.Effective = r.Source
					}
					if pinned {
						r.State, r.Effective = localipc.HandoffApplied, localipc.HandoffBinding{Seq: a.HeadSeq + 2, Selection: selected}
					}
					return localipc.TurnHandoffResult{Handoff: &r}, nil
				},
				start: func(localipc.StartTurnParams) (localipc.StartTurnResult, error) {
					select {
					case <-allowStart:
						return localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiChild}, nil
					case <-ctx.Done():
						return localipc.StartTurnResult{}, ctx.Err()
					}
				},
			}
			server, handshake := tuiHandoffServer(t, tuiInstance, host)
			tuiSeed(t, server, tuiTreeA, a.HeadSeq)
			tuiSeed(t, server, tuiTreeB, b.HeadSeq)
			nextServer := server
			if name == "changed instance" {
				nextServer, _ = tuiHandoffServer(t, tuiRestarted, host)
			}
			oldReqs, nextReqs := make(chan localipc.Request, 16), make(chan localipc.Request, 16)
			var nextConn net.Conn
			if name != "redial failed" {
				drop := ""
				if name == "second receipt lost" {
					drop = localipc.GetCommandReceipt
				}
				nextConn = tuiServePipe(t, ctx, nextServer, nextReqs, drop)
			}
			dialing, release := make(chan struct{}), make(chan struct{})
			var dials atomic.Int32
			redial := func(ctx context.Context) (net.Conn, error) {
				if dials.Add(1) != 1 {
					return nil, errors.New("unexpected extra redial")
				}
				close(dialing)
				select {
				case <-release:
					if nextConn == nil {
						return nil, errors.New("fixture endpoint disappeared")
					}
					return nextConn, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			c := tuiHandoffClient(t, ctx, tuiServePipe(t, ctx, server, oldReqs, "start_turn"), handshake, redial)
			m := tuiTestModel(t, ctx, tuiConfig(t, c, CoreTarget{TreeID: tuiTreeA}, redial))
			stream := tuiStep(t, m, m.Init())
			tuiRecorded(t, ctx, oldReqs, localipc.RootView)
			tuiRecorded(t, ctx, oldReqs, "subscribe")
			if pinned {
				stream = tuiStep(t, m, tuiSelectionSlash(m, "/resume "+a.TreeID+" "+a.RunID))
				tuiRecorded(t, ctx, oldReqs, localipc.RootView)
				tuiRecorded(t, ctx, oldReqs, "subscribe")
				if m.target.RunID != a.RunID {
					t.Fatal("/resume did not pin the handoff source")
				}
			}
			tuiStageHandoff(t, m, "codex", "desk/one", "user input")
			tuiStep(t, m, tuiPress(m, tea.KeyEnter))
			tuiRecorded(t, ctx, oldReqs, localipc.PrepareHandoff)

			write := tuiConfirmHandoff(m)
			initial := tuiRecorded(t, ctx, oldReqs, "start_turn")
			params := initial.Params.(localipc.StartTurnParams)
			if params.Input != "user input" || !reflect.DeepEqual(params.Handoff, &localipc.HandoffConfirmation{
				Confirmed: true, BaseSeq: want.BaseSeq, Body: body, ConfirmationSHA256: want.ConfirmationSHA256,
			}) {
				t.Fatalf("initial request = %+v, confirmation = %+v", params, params.Handoff)
			}
			started := tuiEvent(t, a.TreeID, a.HeadSeq+1, "run.started", map[string]any{
				"run_id": tuiChild, "selection": selected, "handoff": want.HandoffMetadata,
			})
			m.input.SetValue("follow-up")
			for i := 0; i < 3; i++ {
				if cmd := tuiConfirmHandoff(m); cmd != nil {
					t.Fatal("another keypress authorized a second start")
				}
			}
			if name == "same instance after tree switch" {
				m.input.SetValue("/resume " + tuiTreeB)
				stream = tuiStep(t, m, tuiPress(m, tea.KeyEnter))
				tuiRecorded(t, ctx, oldReqs, localipc.RootView)
				tuiRecorded(t, ctx, oldReqs, "subscribe")
				tuiPublish(t, server, tuiDriverEvent(t, tuiTreeB, b.RunID, 6, driver.Event{Type: "delta", Text: " live"}))
				stream = tuiStep(t, m, stream)
				m.input.SetValue("B draft")
			}
			if pinned {
				// Core publishes the start and can deliver output before the write receipt.
				tuiPublish(t, server, started)
				stream = tuiStep(t, m, stream)
				tuiPublish(t, server, tuiEvent(t, a.TreeID, a.HeadSeq+2, "handoff.applied", map[string]any{
					"run_id": tuiChild, "task_id": a.TreeID, "start_seq": a.HeadSeq + 1, "backend_ref": selected.BackendRef, "sha256": want.SHA256,
				}))
				stream = tuiStep(t, m, stream)
				tuiPublish(t, server, tuiDriverEvent(t, a.TreeID, tuiChild, a.HeadSeq+3, driver.Event{Type: "delta", Text: "new turn reply"}))
				stream = tuiStep(t, m, stream)
				if m.root.RunID != a.RunID || m.root.HeadSeq != a.HeadSeq+3 || strings.Contains(m.View().Content, "new turn reply") {
					t.Fatalf("pinned stream did not advance past the skipped start and output: %+v", m.root)
				}
			}
			close(allowStart)
			select {
			case <-dialing:
			case <-ctx.Done():
				t.Fatal("lost receipt did not start dial-only recovery")
			}
			if tuiStep(t, m, stream) != nil || m.phase != coreReconnecting || dials.Load() != 1 {
				t.Fatal("the read side did not wait for receipt recovery")
			}
			if name == "same instance" {
				tuiPublish(t, server, started)
			}
			close(release)
			next := tuiStep(t, m, write)
			if host.starts.Load() != 1 || dials.Load() != 1 {
				t.Fatalf("host executed %d starts, dialed %d times", host.starts.Load(), dials.Load())
			}
			recovered := strings.HasPrefix(name, "same instance")
			if recovered || name == "second receipt lost" || name == "conflicting binding" {
				if check := tuiRecorded(t, ctx, nextReqs, localipc.GetCommandReceipt); check.RequestID == initial.RequestID ||
					check.Params != (localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: initial.RequestID, Method: "start_turn"}) {
					t.Fatalf("recovery did not query only the original receipt: %+v", check)
				}
			}
			if recovered || name == "conflicting binding" {
				if detail := tuiRecorded(t, ctx, nextReqs, localipc.GetTurnHandoff); detail.Params != (localipc.RunParams{TreeID: tuiTreeA, RunID: tuiChild}) {
					t.Fatalf("handoff check used the wrong turn: %+v", detail)
				}
			}
			if !recovered {
				if m.client != c || m.phase != coreBlocked || next != nil || m.input.Value() != "user input\nfollow-up" ||
					tuiPress(m, tea.KeyEnter) != nil {
					t.Fatal("an unknown receipt took over a client, lost input or enabled a write")
				}
				tuiViewContains(t, m, "run_unresolved")
				select {
				case req := <-nextReqs:
					t.Fatalf("unexpected request on the recovery connection: %+v", req)
				default:
				}
				return
			}
			resub := tuiRecorded(t, ctx, nextReqs, "subscribe")
			if name == "same instance" || pinned {
				if resub.Params != (localipc.SubscribeParams{TreeID: tuiTreeA, AfterSeq: a.HeadSeq}) || m.client == c {
					t.Fatalf("recovery did not resume the origin tree at its applied head: %+v", resub)
				}
				next = tuiStep(t, m, next)
				wantHead := a.HeadSeq + 1
				if pinned {
					next = tuiStep(t, m, next) // handoff.applied
					tuiStep(t, m, next)        // output
					wantHead = a.HeadSeq + 3
				}
				if m.root.RunID != tuiChild || m.root.HeadSeq != wantHead || m.input.Value() != "follow-up" {
					t.Fatalf("recovery did not replay the accepted start: %+v", m.root)
				}
				if pinned {
					tuiPress(m, tea.KeyF5)
					tuiViewContains(t, m, "轮次 ID "+tuiChild, "任务树", "主任务 · 轮次起始 #4 · 排队中", a.TreeID, "new turn reply", "交接已生效")
					if strings.Contains(m.panelText(), "暂无任务") {
						t.Fatal("the recovered turn has no root task")
					}
				} else {
					tuiViewContains(t, m, "当前 · native · fixture/two · agent", "等待交接回执")
				}
				return
			}
			if resub.Params != (localipc.SubscribeParams{TreeID: tuiTreeB, AfterSeq: 6}) || m.client == c || m.input.Value() != "B draft" {
				t.Fatalf("recovery did not follow the current tree at its applied head: %+v", resub)
			}
			tuiPublish(t, server, tuiDriverEvent(t, tuiTreeB, b.RunID, 7, driver.Event{Type: "delta", Text: " recovered"}))
			tuiStep(t, m, next)
			tuiViewContains(t, m, "tree B", "live recovered", "B draft")
			if m.root.TreeID != tuiTreeB || m.root.HeadSeq != 7 {
				t.Fatalf("replay was not applied to B: %+v", m.root)
			}
		})
	}
}

func TestCoreTUIHandoffResumeKeepsAppliedBinding(t *testing.T) {
	source := tuiHandoffRoot()
	w := openTUIHandoffWire(t, source, localipc.GroupCore)
	m := w.coreModel
	turn := localipc.RunParams{TreeID: source.TreeID, RunID: tuiRun1}
	prepared := tuiHandoffResult(source, "codex", "desk/one", "summary")
	prepared.Target.BackendRef = "new-thread"
	startSeq, appliedSeq := source.HeadSeq+1, source.HeadSeq+2
	w.applyEvent(t, tuiEvent(t, turn.TreeID, startSeq, "run.started", map[string]any{
		"run_id": turn.RunID, "selection": prepared.Target, "handoff": prepared.HandoffMetadata,
	}))
	tuiViewContains(t, m, "当前 · native · fixture/two · agent · 职责「general」 · 等待交接回执")
	stale := tuiRoot(turn.TreeID, turn.RunID, "running", "", startSeq, startSeq)
	stale.Selection, stale.HandoffState = source.Selection, localipc.HandoffPending
	load := tuiSelectionSlash(m, "/resume "+turn.TreeID+" "+turn.RunID)
	req := tuiRequest(t, w.peer, localipc.RootView)
	if req.Params != (localipc.RootViewParams{Workspace: m.cfg.Workspace, TreeID: turn.TreeID}) {
		t.Fatalf("root_view params = %+v", req.Params)
	}
	w.applyEvent(t, tuiEvent(t, turn.TreeID, appliedSeq, "handoff.applied", map[string]any{
		"run_id": turn.RunID, "task_id": turn.TreeID, "start_seq": startSeq, "backend_ref": prepared.Target.BackendRef, "sha256": prepared.SHA256,
	}))
	const footer = "当前 · codex · desk/one · agent · 职责「general」 · 交接已生效"
	tuiViewContains(t, m, footer)
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.RootViewResult{RootView: stale}})
	tuiStep(t, m, load)
	// Check immediately, before the replacement subscription can deliver any events.
	tuiViewContains(t, m, footer)
	want := localipc.HandoffBinding{Seq: appliedSeq, Selection: prepared.Target}
	if m.target.RunID != turn.RunID || m.root.HandoffState != localipc.HandoffApplied || m.root.Selection != prepared.Target ||
		m.binding.handoffState != localipc.HandoffApplied || m.binding.selection != prepared.Target || m.handoffOutcomes[turn].effective != want {
		t.Fatalf("stale first screen replaced the committed outcome: root=%+v binding=%+v", m.root, m.binding)
	}
	tuiSubscribe(t, w.peer, turn.TreeID, startSeq, appliedSeq)
}

func TestCoreTUIHandoffPinnedDetailsKeepOutcomeAfterNextRun(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		name := "cancel before delivery"
		if delivered {
			name = "cancel after delivery"
		}
		t.Run(name, func(t *testing.T) {
			source := tuiHandoffRoot()
			turn := localipc.RunParams{TreeID: source.TreeID, RunID: tuiRun1}
			prepared := tuiHandoffResult(source, "codex", "desk/one", "summary")
			prepared.Target.BackendRef = "new-thread"
			startSeq := source.HeadSeq + 1
			root := tuiRoot(turn.TreeID, turn.RunID, "running", "", startSeq, startSeq)
			root.Selection, root.HandoffState = source.Selection, localipc.HandoffPending
			wire := tuiOpenSelectionWire(t, CoreTarget{TreeID: turn.TreeID, RunID: turn.RunID}, "", true, localipc.GroupCore)
			w := &tuiHandoffWire{tuiSelectionWire: wire}
			m := w.coreModel
			w.stream = tuiReplyRoot(t, m, w.peer, m.Init(), root)
			w.sub = tuiSubscribe(t, w.peer, turn.TreeID, startSeq, startSeq)
			record := localipc.TurnHandoffRecord{HandoffMetadata: prepared.HandoffMetadata, State: localipc.HandoffPending, Effective: prepared.Source}
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyF7), localipc.GetTurnHandoff, turn,
				localipc.Result{Value: localipc.TurnHandoffResult{Handoff: &record}}))
			panel := m.handoffInfo
			tuiViewContains(t, m, "等待交接回执", "生效绑定 · 序号 #1 · native")

			seq := startSeq + 1
			wantState, wantEffective := localipc.HandoffUnconfirmed, prepared.Source
			if delivered {
				w.applyEvent(t, tuiEvent(t, turn.TreeID, seq, "handoff.applied", map[string]any{
					"run_id": turn.RunID, "task_id": turn.TreeID, "start_seq": startSeq, "backend_ref": prepared.Target.BackendRef, "sha256": prepared.SHA256,
				}))
				wantState, wantEffective = localipc.HandoffApplied, localipc.HandoffBinding{Seq: seq, Selection: prepared.Target}
				tuiViewContains(t, m, "交接已生效", "生效绑定 · 序号 #5 · codex")
				seq++
			}
			w.applyEvent(t, tuiEvent(t, turn.TreeID, seq, "run.finished", map[string]string{"run_id": turn.RunID, "state": "cancelled"}))
			wantLabel := coreHandoffLabel(wantState)
			tuiViewContains(t, m, wantLabel, "生效后端引用 "+wantEffective.Selection.BackendRef)
			w.applyEvent(t, tuiEvent(t, turn.TreeID, seq+1, "run.started", map[string]any{
				"run_id": tuiChild, "selection": wantEffective.Selection,
			}))
			if m.handoffInfo != panel || m.root.RunID != turn.RunID || m.binding.runID != tuiChild ||
				panel.record.State != wantState || panel.record.Effective != wantEffective {
				t.Fatalf("the next run changed the pinned handoff record: %+v, want %s %+v", panel.record, wantState, wantEffective)
			}
			tuiViewContains(t, m, wantLabel, "生效后端引用 "+wantEffective.Selection.BackendRef)
		})
	}
}

func TestCoreTUIHandoffEvictionRefreshesOpenDetails(t *testing.T) {
	for _, newerRun := range []bool{false, true} {
		name := "same run applied after eviction"
		if newerRun {
			name = "newer run started during eviction"
		}
		t.Run(name, func(t *testing.T) {
			source := tuiHandoffRoot()
			turn := localipc.RunParams{TreeID: source.TreeID, RunID: tuiRun1}
			prepared := tuiHandoffResult(source, "codex", "desk/one", "summary")
			prepared.Target.BackendRef = "new-thread"
			startSeq := source.HeadSeq + 1
			root := tuiRoot(turn.TreeID, turn.RunID, "running", "", startSeq, startSeq)
			root.Selection, root.HandoffState = source.Selection, localipc.HandoffPending
			wire := tuiOpenSelectionWire(t, CoreTarget{TreeID: turn.TreeID, RunID: turn.RunID}, "", true, localipc.GroupCore)
			w := &tuiHandoffWire{tuiSelectionWire: wire}
			m := w.coreModel
			stream := tuiReplyRoot(t, m, w.peer, m.Init(), root)
			sub := tuiRequest(t, w.peer, "subscribe")
			tuiSend(t, w.peer, localipc.Result{RequestID: sub.RequestID, Value: localipc.SubscribeResult{Mode: "snapshot", HeadSeq: 80}})
			pending := localipc.TurnHandoffRecord{HandoffMetadata: prepared.HandoffMetadata, State: localipc.HandoffPending, Effective: prepared.Source}
			m.Update(w.handoffReply(t, tuiPress(m, tea.KeyF7), localipc.GetTurnHandoff, turn,
				localipc.Result{Value: localipc.TurnHandoffResult{Handoff: &pending}}))
			tuiViewContains(t, m, "等待交接回执", "生效绑定 · 序号 #1 · native")

			tuiSend(t, w.peer, localipc.Snapshot{SubscriptionID: sub.RequestID, View: localipc.TreeView{TreeID: turn.TreeID, Seq: 80}})
			load := tuiStep(t, m, stream)
			done := make(chan tea.Msg, 1)
			go func() { done <- load() }()
			req := tuiRequest(t, w.peer, localipc.RootView)
			var refreshed localipc.TurnHandoffRecord
			if newerRun {
				latest := tuiBoundRoot(tuiRoot(turn.TreeID, tuiChild, "running", "", 70, 80), "native", "fixture/two")
				tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.RootViewResult{RootView: latest}})
				status := tuiRequest(t, w.peer, "status")
				if status.Params != turn {
					t.Fatalf("pinned run status query = %+v, want %+v", status.Params, turn)
				}
				tuiSend(t, w.peer, localipc.Result{RequestID: status.RequestID, Value: localipc.StatusResult{State: "cancelled"}})
				refreshed = localipc.TurnHandoffRecord{HandoffMetadata: prepared.HandoffMetadata, State: localipc.HandoffUnconfirmed, Effective: prepared.Source}
			} else {
				applied := tuiRoot(turn.TreeID, turn.RunID, "cancelled", "", startSeq, 80)
				applied.Selection, applied.HandoffState = prepared.Target, localipc.HandoffApplied
				tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.RootViewResult{RootView: applied}})
				refreshed = localipc.TurnHandoffRecord{
					HandoffMetadata: prepared.HandoffMetadata,
					State:           localipc.HandoffApplied,
					Effective:       localipc.HandoffBinding{Seq: 5, Selection: prepared.Target},
				}
			}
			_, nextCmd := m.Update(<-done)
			if strings.Contains(m.View().Content, "生效绑定 · 序号 #0") {
				t.Fatalf("eviction rendered bogus seq 0 before detail refresh:\n%s", m.View().Content)
			}
			// Execute all leaf commands (refreshHandoffInfo + subscribe) and serve both wire requests.
			msgs := make(chan tea.Msg, 8)
			var runCmd func(tea.Cmd)
			runCmd = func(fn tea.Cmd) {
				if fn == nil {
					return
				}
				go func() {
					msg := fn()
					if batch, ok := msg.(tea.BatchMsg); ok {
						for _, child := range batch {
							runCmd(child)
						}
						return
					}
					msgs <- msg
				}()
			}
			runCmd(nextCmd)
			handledInfo, handledSub := 0, false
			wantInfo := 1
			if !newerRun {
				wantInfo++
			}
			for handledInfo < wantInfo || !handledSub {
				frame := tuiRead(t, w.peer)
				reqFrame, ok := frame.(localipc.Request)
				if !ok {
					t.Fatalf("expected request frame, got %T", frame)
				}
				switch reqFrame.Method {
				case "unsubscribe":
					tuiSend(t, w.peer, localipc.Result{RequestID: reqFrame.RequestID, Value: localipc.Empty{}})
				case localipc.GetTurnHandoff:
					if reqFrame.Params != turn {
						t.Fatalf("refresh get_turn_handoff params = %+v, want %+v", reqFrame.Params, turn)
					}
					tuiSend(t, w.peer, localipc.Result{RequestID: reqFrame.RequestID, Value: localipc.TurnHandoffResult{Handoff: &refreshed}})
					handledInfo++
				case "subscribe":
					tuiSend(t, w.peer, localipc.Result{RequestID: reqFrame.RequestID, Value: localipc.SubscribeResult{Mode: "replay", HeadSeq: 80}})
					handledSub = true
				default:
					t.Fatalf("unexpected request method after eviction: %s", reqFrame.Method)
				}
			}
			for wantInfo > 0 {
				if msg, ok := (<-msgs).(coreHandoffInfoReply); ok {
					m.Update(msg)
					wantInfo--
				}
			}
			if newerRun {
				tuiViewContains(t, m, "交接投递未确认", "生效绑定 · 序号 #1 · native")
			} else {
				tuiViewContains(t, m, "交接已生效", "生效绑定 · 序号 #5 · codex", "生效后端引用 new-thread")
			}
		})
	}
}

// The offline driver holds the turn before or after acknowledging delivery.
type tuiHandoffDriver struct {
	deliver   chan struct{}
	delivered chan string
}

func (d *tuiHandoffDriver) Describe() driver.Capabilities {
	return driver.Capabilities{SupportsHandoff: true, NativeResume: true}
}

func (d *tuiHandoffDriver) Open(context.Context, driver.TurnSpec) (driver.Handle, error) {
	return d, nil
}
func (d *tuiHandoffDriver) Resume(context.Context, string, driver.TurnSpec) (driver.Handle, error) {
	return nil, errors.New("fixture expected a new backend session")
}
func (d *tuiHandoffDriver) Ref() string                 { return "new-thread" }
func (d *tuiHandoffDriver) Close(context.Context) error { return nil }

func (d *tuiHandoffDriver) RunTurn(ctx context.Context, input string, opts driver.TurnOptions) (string, error) {
	select {
	case <-d.deliver:
		if err := opts.HandoffApplied(opts.Handoff.SHA256()); err != nil {
			return "", err
		}
		d.delivered <- opts.Handoff.UserMessage(input)
	case <-ctx.Done():
		return "", ctx.Err()
	}
	<-ctx.Done()
	return "", ctx.Err()
}

func TestCoreTUIHandoffCommittedDeliveryAndColdDetails(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		name := "cancel before delivery"
		if delivered {
			name = "cancel after delivery"
		}
		t.Run(name, func(t *testing.T) {
			ctx := tuiTestContext(t)
			a := tuiHandoffRoot()
			const summary = "/summary-only sentinel"
			const input = "/chat request"
			p := tuiHandoffResult(a, "codex", "desk/one", summary)
			fake := &tuiHandoffDriver{deliver: make(chan struct{}), delivered: make(chan string, 1)}
			life, stop := context.WithCancel(ctx)
			defer stop()
			done := make(chan error, 1)
			var mu sync.Mutex
			current := a
			record := localipc.TurnHandoffRecord{HandoffMetadata: p.HandoffMetadata, State: localipc.HandoffPending, Effective: p.Source}
			var server *localipc.Server
			// The endpoint publishes the same metadata-only start, delivery and finish rows as Core.
			publish := func(kind string, row any) error {
				current.HeadSeq++
				event := tuiEvent(t, a.TreeID, current.HeadSeq, kind, row)
				return server.Publish(a.TreeID, event, localipc.TreeView{TreeID: a.TreeID, Seq: current.HeadSeq})
			}
			h := &tuiHandoffHost{
				tuiHost: &tuiHost{root: a, query: func() (localipc.RootViewResult, error) {
					mu.Lock()
					defer mu.Unlock()
					return localipc.RootViewResult{RootView: current}, nil
				}},
				body: summary,
				info: func(p localipc.RunParams) (localipc.TurnHandoffResult, error) {
					mu.Lock()
					defer mu.Unlock()
					if p.RunID != tuiChild {
						return localipc.TurnHandoffResult{}, nil
					}
					return localipc.TurnHandoffResult{Handoff: new(record)}, nil
				},
				start: func(params localipc.StartTurnParams) (localipc.StartTurnResult, error) {
					if !reflect.DeepEqual(params.Handoff, &localipc.HandoffConfirmation{
						Confirmed: true, BaseSeq: p.BaseSeq, Body: p.Body, ConfirmationSHA256: p.ConfirmationSHA256,
					}) {
						return localipc.StartTurnResult{}, localipc.CommandError("invalid_handoff")
					}
					payload, err := driver.NewHandoff(params.Handoff.Body)
					if err != nil {
						return localipc.StartTurnResult{}, err
					}
					handle, err := fake.Open(life, driver.TurnSpec{Workspace: params.Workspace})
					if err != nil {
						return localipc.StartTurnResult{}, err
					}
					mu.Lock()
					record.Target.BackendRef = handle.Ref()
					current = tuiRoot(a.TreeID, tuiChild, "running", "", a.HeadSeq+1, a.HeadSeq)
					current.Selection, current.HandoffState = a.Selection, localipc.HandoffPending
					err = publish("run.started", map[string]any{"run_id": tuiChild, "selection": record.Target, "handoff": record.HandoffMetadata})
					mu.Unlock()
					if err != nil {
						return localipc.StartTurnResult{}, err
					}
					go func() {
						_, _ = handle.RunTurn(life, params.Input, driver.TurnOptions{Handoff: &payload, HandoffApplied: func(hash string) error {
							mu.Lock()
							defer mu.Unlock()
							record.State = localipc.HandoffApplied
							record.Effective = localipc.HandoffBinding{Seq: current.HeadSeq + 1, Selection: record.Target}
							current.Selection, current.HandoffState = record.Target, record.State
							return publish("handoff.applied", map[string]any{
								"run_id": tuiChild, "task_id": a.TreeID, "start_seq": current.StartSeq, "backend_ref": handle.Ref(), "sha256": hash,
							})
						}})
						_ = handle.Close(ctx)
						mu.Lock()
						defer mu.Unlock()
						if record.State == localipc.HandoffPending {
							record.State = localipc.HandoffUnconfirmed
						}
						current.State, current.HandoffState = "cancelled", record.State
						// Replace the slice so snapshots already returned to the wire stay immutable.
						current.TreeState = []localipc.TreeNode{{TaskID: a.TreeID, State: "cancelled"}}
						done <- publish("run.finished", map[string]string{"run_id": tuiChild, "state": "cancelled"})
					}()
					return localipc.StartTurnResult{TreeID: a.TreeID, RunID: tuiChild}, nil
				},
				cancel: func(localipc.RunParams) error {
					stop()
					select {
					case err := <-done:
						return err
					case <-ctx.Done():
						return ctx.Err()
					}
				},
			}
			var handshake coreclient.Handshake
			server, handshake = tuiHandoffServer(t, tuiInstance, h)
			tuiSeed(t, server, a.TreeID, a.HeadSeq)
			open := func() *coreModel {
				c := tuiHandoffClient(t, ctx, tuiServePipe(t, ctx, server, nil, ""), handshake, nil)
				return tuiTestModel(t, ctx, tuiConfig(t, c, CoreTarget{TreeID: a.TreeID}, nil))
			}
			m := open()
			stream := tuiStep(t, m, m.Init())
			tuiStep(t, m, tuiPress(m, tea.KeyF7))
			tuiViewContains(t, m, "此轮无交接记录")
			tuiPress(m, tea.KeyEscape)
			tuiStageHandoff(t, m, "codex", "desk/one", input)
			tuiStep(t, m, tuiPress(m, tea.KeyEnter))
			if h.starts.Load() != 0 || m.root.HeadSeq != a.HeadSeq || len(m.root.Pending) != 0 {
				t.Fatal("prepare changed the tree")
			}
			write := tuiConfirmHandoff(m)
			stream = tuiStep(t, m, stream)
			tuiStep(t, m, write)
			tuiViewContains(t, m, "当前 · native · fixture/two · agent", "等待交接回执")
			pending := tuiPress(m, tea.KeyF7)()
			if delivered {
				close(fake.deliver)
				stream = tuiStep(t, m, stream)
				select {
				case got := <-fake.delivered:
					payload, _ := driver.NewHandoff(summary)
					if got != payload.UserMessage(input) {
						t.Fatalf("driver received %q", got)
					}
				case <-ctx.Done():
					t.Fatal("driver did not receive the confirmed summary")
				}
				m.Update(pending)
				if m.handoffInfo.record != nil {
					t.Fatal("accepted pending record after delivery")
				}
				tuiPress(m, tea.KeyF7)
				tuiStep(t, m, tuiPress(m, tea.KeyF7))
				tuiViewContains(t, m, "交接已生效", "生效绑定 · 序号 #5 · codex", "当前 · codex · desk/one · agent")
			} else {
				m.Update(pending)
				tuiViewContains(t, m, "等待交接回执", "生效绑定 · 序号 #1 · native")
			}
			tuiPress(m, tea.KeyEscape)
			tuiPress(m, tea.KeyEscape)
			cancel := tuiPress(m, tea.KeyEnter)
			stream = tuiStep(t, m, stream)
			tuiStep(t, m, cancel)
			binding, state := "native · fixture/two", localipc.HandoffUnconfirmed
			if delivered {
				binding, state = "codex · desk/one", localipc.HandoffApplied
			}
			want := "当前 · " + binding + " · agent · 职责「general」 · " + coreHandoffLabel(state)
			tuiViewContains(t, m, "已取消", want)
			cold := open()
			tuiStep(t, cold, cold.Init())
			tuiViewContains(t, cold, "已取消", want)
			tuiStep(t, cold, tuiPress(cold, tea.KeyF7))
			tuiViewContains(t, cold, coreHandoffLabel(state), p.SHA256, p.ConfirmationSHA256, "生效绑定 · 序号 #")
			if strings.Contains(cold.View().Content, summary) || cold.root.HandoffState != state || h.starts.Load() != 1 || h.cancels.Load() != 1 {
				t.Fatal("cold history exposed the summary or disagreed with the live outcome")
			}
			_ = stream
		})
	}
}
