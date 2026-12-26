package tui

import (
	"net"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func starsTestList(t *testing.T, m *coreModel, peer net.Conn, cmd tea.Cmd, view string, rows ...localipc.WorkflowSessionSummary) {
	t.Helper()
	done := runConnectCmd(t, cmd)
	starsTestPage(t, peer, view, "", "", rows...)
	if _, next := m.Update(<-done); next != nil {
		t.Fatal("read triggered an action")
	}
}

func starsTestConfirm(t *testing.T, m *coreModel, key rune) tea.Cmd {
	t.Helper()
	if cmd := tuiPress(m, key); cmd != nil || m.stars.confirm == nil {
		t.Fatal("missing confirmation")
	}
	if cmd := tuiPress(m, tea.KeyEnter); cmd != nil {
		t.Fatal("default Enter committed a write")
	}
	tuiPress(m, tea.KeyRight)
	if _, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}); cmd != nil {
		t.Fatal("repeat confirmed a write")
	}
	return tuiPress(m, tea.KeyEnter)
}

func TestCoreStarsSessionManagement(t *testing.T) {
	m, peer := starsTestModel(t)
	r := starsTestRow(tuiTreeB, "/乙", "completed")
	archived := starsTestRow(tuiTreeB, "/乙", "archived")
	starsTestList(t, m, peer, tuiPress(m, tea.KeyF4), "active", starsTestRow(tuiTreeA, "/甲", "running"))
	for _, key := range []rune{'a', 'd', 'p'} {
		if cmd := tuiPress(m, key); cmd != nil || m.stars.confirm != nil {
			t.Fatal("unsafe active task action")
		}
	}
	starsTestList(t, m, peer, tuiPress(m, tea.KeyTab), "ended", r)
	apply := func(key rune, method string, params any, view string, rows ...localipc.WorkflowSessionSummary) {
		t.Helper()
		done := runConnectCmd(t, starsTestConfirm(t, m, key))
		req := tuiRequest(t, peer, method)
		if req.Params != params {
			t.Fatalf("wrong target %+v", req)
		}
		if cmd := tuiPress(m, key); cmd != nil || m.stars.confirm != nil || len(m.stars.pending) != 1 {
			t.Fatal("in-flight write resubmitted")
		}
		tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
		_, cmd := m.Update(<-done)
		if len(m.stars.pending) != 0 {
			t.Fatal("missing receipt")
		}
		starsTestList(t, m, peer, cmd, view, rows...)
	}
	r.PinnedAt = r.UpdatedAt
	r.HeadSeq = 6
	apply('p', localipc.SetRootPinned, localipc.SetRootPinnedParams{Workspace: r.Workspace, TreeID: r.TreeID, BaseHeadSeq: 5, Pinned: true}, "ended", r)
	r.PinnedAt = ""
	r.HeadSeq = 7
	apply('p', localipc.SetRootPinned, localipc.SetRootPinnedParams{Workspace: r.Workspace, TreeID: r.TreeID, BaseHeadSeq: 6}, "ended", r)
	apply('a', localipc.SetRootArchived, localipc.SetRootArchivedParams{Workspace: r.Workspace, TreeID: r.TreeID, BaseHeadSeq: 7, Archived: true}, "ended")
	archived.HeadSeq = 8
	starsTestList(t, m, peer, tuiPress(m, tea.KeyTab), "archived", archived)
	apply('a', localipc.SetRootArchived, localipc.SetRootArchivedParams{Workspace: r.Workspace, TreeID: r.TreeID, BaseHeadSeq: 8}, "archived")
	archived.HeadSeq = 10
	starsTestList(t, m, peer, tuiPress(m, 'r'), "archived", archived)
	tuiPress(m, 'd')
	tuiViewContains(t, m, "永久删除", "无法撤销", r.TreeID, r.Workspace)
	tuiPress(m, tea.KeyRight)
	m.root.TreeID, m.root.HeadSeq = r.TreeID, 11
	if cmd := tuiPress(m, tea.KeyEnter); cmd != nil || len(m.stars.pending) != 0 {
		t.Fatal("stale tree head accepted")
	}
	m.root = localipc.RootViewSnapshot{}
	apply('d', localipc.DeleteRoot, localipc.DeleteRootParams{Workspace: r.Workspace, TreeID: r.TreeID, BaseHeadSeq: 10}, "archived")
}

func TestCoreStarsUnknownAndLateWritesStayLocked(t *testing.T) {
	m, peer := starsTestModel(t)
	r := starsTestRow(tuiTreeB, "/乙", "archived")
	starsTestList(t, m, peer, tuiPress(m, tea.KeyF4), "active")
	starsTestList(t, m, peer, tuiPress(m, tea.KeyLeft), "archived", r)
	done := runConnectCmd(t, starsTestConfirm(t, m, 'd'))
	req := tuiRequest(t, peer, localipc.DeleteRoot)
	tuiPress(m, tea.KeyF4)
	tuiSend(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
	late := <-done
	if _, cmd := m.Update(late); cmd != nil || !m.stars.locked(r.TreeID) || m.stars.open {
		t.Fatal("late receipt unlocked a closed task")
	}
	query := localipc.GetCommandReceiptParams{OriginInstance: tuiInstance, RequestID: req.RequestID, Method: localipc.DeleteRoot}
	if m.stars.pending[0].query != query {
		t.Fatal("original receipt lost")
	}
	next, other := starsTestClient(t, m.ctx, tuiRestarted)
	_ = m.client.Close()
	m.client = next
	starsTestList(t, m, other, tuiPress(m, tea.KeyF4), "archived", r)
	starsTestList(t, m, other, tuiPress(m, 'r'), "archived", r)
	tuiPress(m, 'a')
	if m.stars.confirm != nil {
		t.Fatal("refresh or restart cleared the deletion lock")
	}
	tuiPress(m, 'u')
	tuiViewContains(t, m, query.OriginInstance, query.Method, query.RequestID, r.TreeID)
	verify := func(state string) tea.Msg {
		t.Helper()
		check := runConnectCmd(t, tuiPress(m, 'r'))
		q := tuiRequest(t, other, localipc.GetCommandReceipt)
		if q.Params != query || q.RequestID == query.RequestID || q.InstanceID != tuiRestarted {
			t.Fatalf("retargeted receipt %+v", q)
		}
		result := localipc.CommandReceipt{State: state}
		if state == "done" {
			raw, err := localipc.EncodeFrame(localipc.Result{RequestID: query.RequestID, Value: localipc.Empty{}})
			if err != nil {
				t.Fatal(err)
			}
			result.Reply = string(raw[4:])
		}
		tuiSend(t, other, localipc.Result{RequestID: q.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: result}})
		return <-check
	}
	if _, cmd := m.Update(verify("pending")); cmd != nil || !m.stars.locked(r.TreeID) {
		t.Fatal("pending receipt cleared lock")
	}
	stale := verify("done")
	tuiPress(m, tea.KeyEscape)
	tuiPress(m, 'u')
	if _, cmd := m.Update(stale); cmd != nil || !m.stars.locked(r.TreeID) {
		t.Fatal("late check unlocked after reopening")
	}
	_, cmd := m.Update(verify("done"))
	if m.stars.locked(r.TreeID) {
		t.Fatal("exact original receipt not honored")
	}
	starsTestList(t, m, other, cmd, "archived")
}

func TestCoreStarsManualVerificationIsPerRequest(t *testing.T) {
	m, peer := starsTestModel(t)
	a, b := starsTestRow(tuiTreeA, "/甲", "completed"), starsTestRow(tuiTreeB, "/乙", "completed")
	starsTestList(t, m, peer, tuiPress(m, tea.KeyF4), "active")
	starsTestList(t, m, peer, tuiPress(m, tea.KeyTab), "ended", a, b)
	for _, r := range []localipc.WorkflowSessionSummary{a, b} {
		done := runConnectCmd(t, starsTestConfirm(t, m, 'a'))
		req := tuiRequest(t, peer, localipc.SetRootArchived)
		tuiSend(t, peer, localipc.Error{RequestID: req.RequestID, Code: "run_unresolved", Detail: "private-marker"})
		if _, cmd := m.Update(<-done); cmd != nil || !m.stars.locked(r.TreeID) {
			t.Fatal("unknown write repeated or unlocked")
		}
		tuiPress(m, tea.KeyDown)
	}
	tuiPress(m, 'u')
	tuiPress(m, tea.KeyTab)
	restore := starsTestConfirm(t, m, 'v')
	starsTestList(t, m, peer, restore, "ended", a, b)
	if !m.stars.locked(a.TreeID) || m.stars.locked(b.TreeID) {
		t.Fatal("manual confirmation released the wrong target")
	}
}
