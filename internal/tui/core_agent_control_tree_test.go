package tui

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type tuiTreeEditHost struct {
	*tuiHost
	writes atomic.Int32
}

func (h *tuiTreeEditHost) ReadSharedContext(context.Context, localipc.ReadSharedContextParams) (localipc.ReadSharedContextResult, error) {
	return tuiSharedPage(), nil
}

func (h *tuiTreeEditHost) UpdateSharedContext(context.Context, localipc.UpdateSharedContextParams) error {
	h.writes.Add(1)
	return nil
}

func (h *tuiTreeEditHost) CheckpointCommand(_ context.Context, method string, p localipc.CheckpointParams) (localipc.CheckpointResult, error) {
	r := localipc.CheckpointReply{Method: method, TreeID: p.TreeID, RunID: p.RunID, HeadSeq: p.HeadSeq, Scope: p.Scope}
	if method == localipc.RewindPreview {
		r.Status, r.Token, r.TurnCount = "ready", strings.Repeat("d", 64), 1
		r.Paths, r.PathCount = []string{"private/source.go"}, 2
	} else {
		h.writes.Add(1)
		r.Status, r.Applied = "code_partial", 1
	}
	return localipc.CheckpointResult{Checkpoint: r}, nil
}

// Drop the live result after the server recorded it. Count frames on both
// transports: the server would otherwise deduplicate a replay of the write.
func TestWorkbenchFlowTreeEditDisconnect(t *testing.T) {
	for _, method := range []string{localipc.UpdateSharedContext, localipc.RewindApply} {
		t.Run(method, func(t *testing.T) {
			ctx := tuiTestContext(t)
			host := &tuiTreeEditHost{tuiHost: &tuiHost{root: tuiHandoffRoot()}}
			server, err := localipc.NewServer(tuiInstance, localipc.ModePersistent, tuiHandshake.Capabilities, host, ipcTestStore(t))
			if err != nil {
				t.Fatal(err)
			}
			tuiSeed(t, server, tuiTreeA, 3)
			old, next := make(chan localipc.Request, 16), make(chan localipc.Request, 16)
			conn := tuiServePipe(t, ctx, server, next, "")
			var dials atomic.Int32
			redial := func(context.Context) (net.Conn, error) {
				if dials.Add(1) != 1 {
					return nil, errors.New("unexpected redial")
				}
				return conn, nil
			}
			c := tuiOpenServer(t, ctx, tuiServePipe(t, ctx, server, old, method), redial)
			m := tuiTestModel(t, ctx, tuiConfig(t, c, CoreTarget{TreeID: tuiTreeA}, redial))
			tuiStep(t, m, m.Init())
			tuiRecorded(t, ctx, old, localipc.RootView)
			tuiRecorded(t, ctx, old, "subscribe")
			m.turnsCapable = true
			if method == localipc.UpdateSharedContext {
				tuiStep(t, m, tuiPress(m, tea.KeyF8))
				tuiRecorded(t, ctx, old, localipc.ReadSharedContext)
				tuiPress(m, tea.KeyDown)
				tuiPress(m, 'e')
				m.Update(tea.PasteMsg{Content: "private-correction"})
			} else {
				tuiStep(t, m, tuiSelectionSlash(m, "/rewind"))
				tuiRecorded(t, ctx, old, localipc.RootTurns)
				tuiStep(t, m, tuiPress(m, tea.KeyEnter))
				tuiRecorded(t, ctx, old, localipc.RewindPreview)
				tuiPress(m, '3')
			}
			write := tuiPress(m, tea.KeyEnter)
			req := tuiRecorded(t, ctx, old, method)
			tuiPendingRequest(t, m, req)
			if !m.agentStartBlocked() || tuiPress(m, tea.KeyEnter) != nil {
				t.Fatal("the original tree was not locked before dispatch")
			}
			reload := tuiStep(t, m, write)
			tuiCheckDisconnectedWire(t, old)
			if method == localipc.RewindApply {
				tuiStep(t, m, reload)
				tuiRecorded(t, ctx, next, localipc.RootView)
			}
			tuiRecorded(t, ctx, next, "subscribe")
			tuiPendingRequest(t, m, req)
			if m.agentSessionLocked(m.cfg.Workspace, tuiTreeB) || m.agentSessionLocked(t.TempDir(), tuiTreeA) ||
				m.openRewind() != nil || m.rewind != nil {
				t.Fatal("recovery misplaced the tree lock or allowed another rewind")
			}
			m.input.SetValue("new draft")
			handoff := localipc.StartTurnParams{SessionID: new(tuiTreeA), Handoff: &localipc.HandoffConfirmation{BaseSeq: 3}}
			if tuiPress(m, tea.KeyEnter) != nil || m.sendTurn(handoff, coreTurnSelection{}, &coreSharedAttempt{}) != nil ||
				m.work != nil || m.input.Value() != "new draft" {
				t.Fatal("an unverified tree change allowed a start or handoff")
			}
			tuiStep(t, m, tuiPress(m, tea.KeyF8))
			tuiRecorded(t, ctx, next, localipc.ReadSharedContext)
			for _, key := range "pcewbs" {
				if tuiPress(m, key) != nil || m.shared.edit != "" {
					t.Fatal("unverified tree change allowed another shared edit")
				}
			}
			tuiPress(m, tea.KeyEscape)
			tuiPress(m, tea.KeyF9)
			tuiViewContains(t, m, req.InstanceID, req.RequestID, req.Method, tuiTreeA, tuiRun2)
			for _, secret := range []string{"private-correction", "dir/a.go", "private/source.go", strings.Repeat("d", 64), m.cfg.Workspace} {
				if strings.Contains(m.View().Content, secret) {
					t.Fatal("receipt exposed private material")
				}
			}
			workbenchNarrow(t, m)
			tuiPress(m, tea.KeyEscape)
			tuiCheckOriginal(t, m, next, req, true)
			if method == localipc.RewindApply && !strings.Contains(m.notice, "仅还原 1 个路径") {
				t.Fatalf("partial rewind outcome lost: %s", m.notice)
			}
			if host.writes.Load() != 1 || dials.Load() != 1 || len(next) != 0 || m.agentStartBlocked() || m.input.Value() != "new draft" {
				t.Fatal("receipt check repeated the edit, left a lock, or changed a newer draft")
			}
		})
	}
}

func TestWorkbenchFlowRewindOriginalTarget(t *testing.T) {
	root := tuiRoot(tuiTreeA, tuiRun2, "completed", "", 3, 5)
	root.TreeKind = localipc.TreeKindWorkflow
	w := tuiOpenFeatureView(t, root, 104, 28)
	m := w.m
	m.turnsCapable = true
	if tuiPress(m, tea.KeyF9) != nil || m.agentControlActive() {
		t.Fatal("workflow without pending edits opened chat controls")
	}
	w.turnPage(tuiSelectionSlash(m, "/rewind"), 5, 0, tuiTurn(tuiRun1, 1, 2), tuiTurn(tuiRun2, 3, 5))
	tuiPress(m, tea.KeyDown)
	p := localipc.CheckpointParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, RunID: tuiRun1, HeadSeq: 5}
	plan := localipc.CheckpointReply{Method: localipc.RewindPreview, TreeID: tuiTreeA, RunID: tuiRun1,
		HeadSeq: 5, Token: strings.Repeat("b", 64), TurnCount: 2, Status: "ready"}
	w.turnRead(tuiPress(m, tea.KeyEnter), localipc.RewindPreview, p)(localipc.CheckpointResult{Checkpoint: plan})
	tuiPress(m, '3')
	write := tuiPress(m, tea.KeyEnter)
	req := tuiRequest(t, w.peer, localipc.RewindApply)
	p.Token, p.Scope = plan.Token, "both"
	if req.Params != p {
		t.Fatal("rewind changed the selected turn or scope")
	}
	r := localipc.CheckpointReply{Method: req.Method, TreeID: p.TreeID, RunID: p.RunID, HeadSeq: p.HeadSeq,
		Scope: p.Scope, Status: "code_applied_log_unknown", Applied: 1}
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.CheckpointResult{Checkpoint: r}})
	reload := tuiStep(t, m, write)
	if m.rewind != nil || !strings.Contains(m.notice, "代码已还原") || !strings.Contains(m.notice, "F9") {
		t.Fatalf("uncertain audit lost its warning: %s", m.notice)
	}
	tuiReplyRoot(t, m, w.peer, reload, root)
	tuiSubscribe(t, w.peer, tuiTreeA, 5, 5)
	tuiPress(m, tea.KeyF9)
	tuiViewContains(t, m, tuiRun1, "代码与对话", "#5")
	w.workbenchReceipt(req, nil)
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.CheckpointResult{Checkpoint: r}})
	tuiPendingRequest(t, m, req)
	r.Status = "code_applied_only"
	for _, change := range []func(*localipc.CheckpointReply){
		func(p *localipc.CheckpointReply) { p.TreeID = tuiTreeB },
		func(p *localipc.CheckpointReply) { p.RunID = tuiRun2 },
		func(p *localipc.CheckpointReply) { p.HeadSeq++ },
		func(p *localipc.CheckpointReply) { p.Scope = "code" },
	} {
		other := r
		change(&other)
		w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.CheckpointResult{Checkpoint: other}})
		tuiPendingRequest(t, m, req)
	}
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.CheckpointResult{Checkpoint: r}})
	if m.agentStartBlocked() || !strings.Contains(m.notice, "审计写入失败") {
		t.Fatal("the matching code-only result did not settle the original rewind")
	}
}

func TestWorkbenchFlowSharedRejection(t *testing.T) {
	w := tuiOpenFeatureView(t, tuiHandoffRoot(), 104, 28)
	m := w.m
	read := localipc.ReadSharedContextParams{Workspace: m.cfg.Workspace, TreeID: tuiTreeA, HeadSeq: 3}
	w.turnRead(tuiPress(m, tea.KeyF8), localipc.ReadSharedContext, read)(tuiSharedPage())
	tuiPress(m, 'p')
	write := tuiPress(m, tea.KeyEnter)
	req := tuiRequest(t, w.peer, localipc.UpdateSharedContext)
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeHeadConflict, Detail: "private-diagnostic"})
	if tuiStep(t, m, write) != nil || m.agentStartBlocked() || !strings.Contains(m.notice, "F8") ||
		!strings.Contains(m.notice, localipc.CodeHeadConflict) || strings.Contains(m.notice, "private-diagnostic") {
		t.Fatal("a definitive shared edit rejection retried, stayed locked or lost its safe reload notice")
	}
}

func TestWorkbenchFlowLateSharedEdit(t *testing.T) {
	w := tuiOpenFeatureView(t, tuiHandoffRoot(), 104, 28)
	m, path := w.m, w.m.cfg.Workspace
	read := localipc.ReadSharedContextParams{Workspace: path, TreeID: tuiTreeA, HeadSeq: 3}
	w.turnRead(tuiPress(m, tea.KeyF8), localipc.ReadSharedContext, read)(tuiSharedPage())
	tuiPress(m, 'w')
	write := tuiPress(m, tea.KeyEnter)
	req := tuiRequest(t, w.peer, localipc.UpdateSharedContext)
	tuiPress(m, tea.KeyF9)
	tuiPress(m, tea.KeyEscape)
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	tuiStep(t, m, write)
	w.event(tuiEvent(t, tuiTreeA, 4, "context.changed", map[string]any{}))
	tuiPendingRequest(t, m, req)
	m.switchWorkspace(t.TempDir(), CoreTarget{})
	if m.agentStartBlocked() || m.agentSessionLocked(m.cfg.Workspace, tuiTreeA) {
		t.Fatal("another workspace inherited the lock")
	}
	m.switchWorkspace(path, CoreTarget{})
	tuiPress(m, tea.KeyF9)
	tuiPress(m, 'v')
	tuiViewContains(t, m, req.RequestID, "永久撤回", "1:1:1")
	w.workbenchReceipt(req, localipc.Result{RequestID: tuiRun1, Value: localipc.Empty{}})
	w.workbenchReceipt(req, localipc.Result{RequestID: req.RequestID, Value: localipc.StartTurnResult{TreeID: tuiTreeA, RunID: tuiRun2}})
	tuiPendingRequest(t, m, req)
	tuiPress(m, 'v')
	if workbenchConfirm(t, m) != nil || m.agentSessionLocked(path, tuiTreeA) || m.root.TreeID != "" {
		t.Fatal("manual unlock failed or navigated back to the original tree")
	}
}
