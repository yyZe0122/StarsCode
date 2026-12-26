package tui

import (
	"context"
	"net"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func graphPhysical(t *testing.T, w workflow.WorkflowV1, scope driver.Scope) localipc.WorkflowGetResult {
	t.Helper()
	ref, err := w.Ref(scope)
	if err != nil {
		t.Fatal(err)
	}
	return localipc.WorkflowGetResult{Scope: scope, Revision: ref.Revision, Workflow: cloneStarGraph(w)}
}

func (w graphWire) review(key, method string) tea.Cmd {
	w.t.Helper()
	w.press(key, "enter")
	if w.p.confirm != method || w.p.locked() {
		w.t.Fatalf("unexpected confirmation: %s, %s", w.p.confirm, w.p.notice)
	}
	w.press("right")
	if w.p.key(w.m, tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true}) != nil || w.p.locked() {
		w.t.Fatal("repeat confirmed write")
	}
	return w.press("enter")
}

func (w graphWire) confirmWrite(cmd tea.Cmd, method string, physical localipc.WorkflowGetResult) tea.Cmd {
	w.t.Helper()
	expected := w.p.expected()
	done := runConnectCmd(w.t, cmd)
	receipt := localipc.WorkflowWriteReceipt{Scope: physical.Scope, WorkflowID: physical.Workflow.WorkflowID, Revision: physical.Revision, State: physical.Workflow.State}
	r := w.result(method, localipc.WorkflowWriteResult{WorkflowWrite: receipt})
	switch x := r.Params.(type) {
	case localipc.WorkflowSaveParams:
		if x.Workspace != w.p.workspace || x.Scope != physical.Scope || x.ExpectedRevision != expected || x.Workflow.State != physical.Workflow.State {
			w.t.Fatalf("wrong physical save: %+v", x)
		}
	case localipc.WorkflowArchiveParams:
		if x.ExpectedRevision != expected || x.Scope != physical.Scope {
			w.t.Fatal("archive target changed")
		}
	}
	next := w.finish(done)
	if saved := w.p.takeSaved(); saved == nil || *saved != receipt || w.p.takeSaved() != nil || w.p.locked() {
		w.t.Fatal("did not consume receipt exactly once")
	}
	return next
}

func (w graphWire) readBack(cmd tea.Cmd, physical, effective localipc.WorkflowGetResult) {
	w.t.Helper()
	done := runConnectCmd(w.t, cmd)
	for _, target := range []struct {
		scope driver.Scope
		v     localipc.WorkflowGetResult
	}{{physical.Scope, physical}, {"", effective}} {
		req := w.result(localipc.WorkflowGet, target.v)
		if req.Params != (localipc.WorkflowGetParams{Workspace: w.p.workspace, Scope: target.scope, WorkflowID: physical.Workflow.WorkflowID}) {
			w.t.Fatal("wrong physical/effective query")
		}
	}
	if w.finish(done) != nil {
		w.t.Fatal("write triggered another action")
	}
}

func TestStarGraphSaveUpdateArchiveRestoreDelete(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	w.pin()
	p := w.p
	for _, step := range []struct {
		key, method string
		state       workflow.State
	}{
		{"ctrl+s", localipc.WorkflowSave, workflow.Active},
		{"ctrl+s", localipc.WorkflowSave, workflow.Active},
		{"a", localipc.WorkflowArchive, workflow.Archived},
		{"a", localipc.WorkflowSave, workflow.Active},
	} {
		if step.key == "ctrl+s" && p.base != nil {
			w.press("g")
			w.replace("改名")
			w.press("ctrl+s")
			if p.base.Workflow.DisplayName == "改名" {
				t.Fatal("edited saved graph before receipt")
			}
		}
		next := cloneStarGraph(p.graph)
		next.State = step.state
		physical := graphPhysical(t, next, driver.GlobalScope)
		cmd := w.review(step.key, step.method)
		if !p.locked() || w.press("ctrl+s") != nil {
			t.Fatal("second submission during write")
		}
		read := w.confirmWrite(cmd, step.method, physical)
		different := cloneStarGraph(next)
		different.DisplayName, different.State = "遮蔽图", workflow.Active
		w.readBack(read, physical, graphPhysical(t, different, driver.ProjectScope))
		if p.base.Revision != physical.Revision || p.scope != driver.GlobalScope || p.graph.DisplayName == "遮蔽图" ||
			p.dirty() || strings.Contains(p.notice, "一致") {
			t.Fatalf("adopted another layer: %s", p.notice)
		}
	}
	cmd := w.review("d", localipc.WorkflowDelete)
	done := runConnectCmd(t, cmd)
	w.result(localipc.ListWorkflowSessions, localipc.WorkflowSessionsPage{WorkflowSessions: []localipc.WorkflowSessionSummary{}})
	next := w.finish(done)
	done = runConnectCmd(t, next)
	want := localipc.WorkflowWriteReceipt{Scope: p.scope, WorkflowID: p.graph.WorkflowID, Revision: workflow.Absent}
	req := w.result(localipc.WorkflowDelete, localipc.WorkflowWriteResult{WorkflowWrite: want})
	if req.Params != (localipc.WorkflowDeleteParams{Workspace: p.workspace, Scope: p.scope, WorkflowID: p.graph.WorkflowID, ExpectedRevision: p.expected()}) {
		t.Fatal("wrong delete target")
	}
	if w.finish(done) != nil || !p.closed || *p.takeSaved() != want {
		t.Fatal("delete did not end editing")
	}
}

func TestStarGraphBlockDeleteAcrossPagesAndRevisions(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	w.pin()
	v := graphPhysical(t, w.p.graph, driver.GlobalScope)
	w.p = newStarGraph(w.m, w.p.workspace, driver.ProjectScope, &v, false)
	target := chainTarget{workspace: "/other", ref: chainRef(v)}
	target.ref.Revision = tuiTreeA + tuiTreeA
	w.m.stars.chains.launches = []*chainLaunch{{target: target}}
	if w.press("d") != nil || w.p.confirm != "" || !strings.Contains(w.p.notice, "启动结果待核实") {
		t.Fatal("delete was offered while a launch in another project was unresolved")
	}
	w.m.stars.chains.launches = nil
	for _, tc := range []string{"older", "partial", "unknown source"} {
		done := runConnectCmd(t, w.review("d", localipc.WorkflowDelete))
		row := func(tree, id string) localipc.WorkflowSessionSummary {
			return localipc.WorkflowSessionSummary{TreeID: tree, Workspace: "/other", WorkspaceKey: tree + tree,
				WorkspaceProject: localipc.WorkspaceProject{ProjectID: tree + tree, ProjectRoot: "/other"},
				HeadSeq:          2, UpdatedAt: "2026-01-01T00:00:00Z", Status: "lost_run", Title: "未结束", WorkflowName: "星链",
				WorkflowRef: &workflow.Ref{Scope: v.Scope, WorkflowID: id, Revision: tuiTreeA + tuiTreeA}}
		}
		first := row(tuiTreeA, "unrelated")
		w.result(localipc.ListWorkflowSessions, localipc.WorkflowSessionsPage{WorkflowSessions: []localipc.WorkflowSessionSummary{first}, NextAfterID: tuiTreeA})
		second := row(tuiTreeB, v.Workflow.WorkflowID)
		if tc == "unknown source" {
			second.WorkflowRef = nil
		}
		req := w.result(localipc.ListWorkflowSessions, localipc.WorkflowSessionsPage{WorkflowSessions: []localipc.WorkflowSessionSummary{second}, Partial: tc == "partial"})
		if params := req.Params.(localipc.ListWorkflowSessionsParams); params.View != "active" || params.AfterID != tuiTreeA {
			t.Fatal("incorrect active cursor")
		}
		if w.finish(done) != nil || w.p.locked() || !strings.Contains(w.p.notice, "禁止删除") {
			t.Fatalf("%s allowed deletion", tc)
		}
	}
}

func TestStarGraphUnresolvedDeleteBlocksOnlyThatTemplate(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	w.pin()
	v := graphPhysical(t, w.p.graph, driver.ProjectScope)
	w.p = newStarGraph(w.m, w.p.workspace, v.Scope, &v, false)
	done := runConnectCmd(t, w.review("d", localipc.WorkflowDelete))
	w.result(localipc.ListWorkflowSessions, localipc.WorkflowSessionsPage{WorkflowSessions: []localipc.WorkflowSessionSummary{}})
	if w.finish(done) == nil || !w.p.locked() {
		t.Fatal("delete not reserved")
	}
	w.m.stars.chains.graph = w.p
	p := starChain{starChains: &w.m.stars.chains}
	if !p.existing(chainTarget{workspace: w.p.workspace, ref: chainRef(v)}) ||
		p.existing(chainTarget{workspace: "/other", ref: chainRef(v)}) {
		t.Fatal("launch did not respect the pending deletion's physical scope")
	}
	w.p.close()
}

func TestStarGraphConflictKeepsDraftAndOriginalRevision(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	w.pin()
	v := graphPhysical(t, w.p.graph, driver.WorkspaceScope)
	w.p = newStarGraph(w.m, w.p.workspace, driver.GlobalScope, &v, false)
	w.press("g")
	w.replace("保留这份草稿")
	w.press("ctrl+s")
	p := w.p
	before := cloneStarGraph(p.graph)
	done := runConnectCmd(t, w.review("ctrl+s", localipc.WorkflowSave))
	req := tuiRequest(t, w.peer, localipc.WorkflowSave)
	if params := req.Params.(localipc.WorkflowSaveParams); params.Scope != v.Scope || params.ExpectedRevision != v.Revision {
		t.Fatal("did not pin original layer")
	}
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeWorkflowConflict, Detail: "private-error"})
	if w.finish(done) != nil || !p.conflict || p.locked() || strings.Contains(p.notice, "private-error") {
		t.Fatal("conflict not retained safely")
	}
	newer := cloneStarGraph(v.Workflow)
	newer.DisplayName = "另一端的图"
	other := graphPhysical(t, newer, v.Scope)
	w.readBack(w.press("f5"), other, other)
	w.press("esc", "ctrl+s")
	if p.confirm != "" || p.expected() != v.Revision || !reflect.DeepEqual(before, p.graph) || v.Workflow.DisplayName == before.DisplayName {
		t.Fatal("refreshed over a draft or allowed stale overwrite")
	}
}

func TestStarGraphUnknownSurvivesCloseLateReplyAndChange(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	w.pin()
	p := w.p
	v := graphPhysical(t, p.graph, p.scope)
	done := runConnectCmd(t, w.review("ctrl+s", localipc.WorkflowSave))
	req := tuiRequest(t, w.peer, localipc.WorkflowSave)
	key := p.edit.Key()
	w.press("esc")
	w.m.gen++
	p.resume(w.m)
	r := localipc.WorkflowWriteResult{WorkflowWrite: localipc.WorkflowWriteReceipt{WorkflowID: p.graph.WorkflowID, Scope: p.scope, State: workflow.Active, Revision: v.Revision}}
	tuiSend(t, w.peer, localipc.Result{RequestID: req.RequestID, Value: r})
	if w.finish(done) != nil || !p.locked() || p.base != nil || p.takeSaved() != nil {
		t.Fatal("late write stole focus or unlocked original request")
	}
	for _, keyName := range []string{"ctrl+s", "a", "d", "f5", "+", "ctrl+z"} {
		if w.press(keyName) != nil || !p.locked() || p.edit.Key() != key {
			t.Fatalf("%s changed a pending edit", keyName)
		}
	}
	for _, state := range []string{"unknown", "done"} {
		done = runConnectCmd(t, w.press("ctrl+r"))
		receipt := localipc.CommandReceipt{State: state}
		if state == "done" {
			raw, err := localipc.EncodeFrame(localipc.Result{RequestID: req.RequestID, Value: r})
			if err != nil {
				t.Fatal(err)
			}
			receipt.Reply = string(raw[4:])
		}
		query := w.result(localipc.GetCommandReceipt, localipc.GetCommandReceiptResult{CommandReceipt: receipt})
		if query.Params != key {
			t.Fatal("changed original request")
		}
		next := w.finish(done)
		if state == "unknown" {
			if next != nil || !p.locked() || p.edit.Key() != key {
				t.Fatal("unknown unlocked the original")
			}
			w.press("esc")
			p.resume(w.m)
		} else {
			newer := cloneStarGraph(v.Workflow)
			newer.DisplayName = "other"
			other := graphPhysical(t, newer, v.Scope)
			w.readBack(next, other, other)
			if p.locked() || !p.conflict || p.expected() != v.Revision || p.graph.DisplayName == "other" {
				t.Fatal("receipt mistaken for current physical version")
			}
		}
	}
}

func TestStarGraphManualCheckDoesNotPublishDraft(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	w.pin()
	done := runConnectCmd(t, w.review("ctrl+s", localipc.WorkflowSave))
	req := tuiRequest(t, w.peer, localipc.WorkflowSave)
	tuiSend(t, w.peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodeRunUnresolved})
	w.finish(done)
	w.press("v", "enter", "right", "esc")
	if !w.p.locked() || w.p.edit.Key().RequestID != req.RequestID {
		t.Fatal("unconfirmed manual check released the request")
	}
	if w.press("v", "right", "enter") != nil || w.p.locked() || w.p.takeSaved() != nil || !w.p.dirty() {
		t.Fatal("manual check must only release the selected write")
	}
}

func TestStarGraphEphemeralCannotManage(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModeEphemeral)
	w.pin()
	for _, key := range []string{"a", "d", "ctrl+s"} {
		if w.press(key) != nil || w.p.confirm != "" || w.p.locked() {
			t.Fatal("ephemeral management")
		}
	}
}

func TestStarGraphExplicitReceiptReconnectOnly(t *testing.T) {
	w := openGraphWire(t, true, localipc.ModePersistent)
	w.pin()
	done := runConnectCmd(t, w.review("ctrl+s", localipc.WorkflowSave))
	req := tuiRequest(t, w.peer, localipc.WorkflowSave)
	key := w.p.edit.Key()
	_ = w.peer.Close()
	if w.finish(done) != nil || !w.p.locked() {
		t.Fatal("disconnect unlocked or retried a write")
	}
	w.m.cfg.Redial = func(context.Context) (net.Conn, error) { return nil, net.ErrClosed }
	if w.finish(runConnectCmd(t, w.press("ctrl+r"))) != nil || !w.p.locked() || w.p.edit.Key() != key {
		t.Fatal("redial failure cleared unknown result")
	}
	conn, peer := tuiPipe(t, w.m.ctx)
	w.m.cfg.Redial = func(context.Context) (net.Conn, error) { return conn, nil }
	done = runConnectCmd(t, w.press("ctrl+r"))
	hello := tuiRead(t, peer).(localipc.Hello)
	tuiSend(t, peer, localipc.HelloAck{Major: hello.Major, Minor: hello.Minor, Mode: localipc.ModePersistent, InstanceID: tuiRestarted, Capabilities: hello.Capabilities})
	query := tuiRequest(t, peer, localipc.GetCommandReceipt)
	if query.InstanceID != tuiRestarted || query.Params != key || key.RequestID != req.RequestID {
		t.Fatal("receipt key did not survive replacement Core")
	}
	frame, err := localipc.EncodeFrame(localipc.Error{RequestID: req.RequestID, Code: localipc.CodeWorkflowConflict})
	if err != nil {
		t.Fatal(err)
	}
	tuiSend(t, peer, localipc.Result{RequestID: query.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(frame[4:])}}})
	if w.finish(done) != nil || w.p.locked() || !strings.Contains(w.p.notice, "冲突") || w.p.base != nil {
		t.Fatal("definite refusal did not preserve draft")
	}
}
