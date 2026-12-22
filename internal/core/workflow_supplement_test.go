package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func supplementGraph(t *testing.T, config string, gate bool) localipc.WorkflowSaveParams {
	t.Helper()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 64))
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, "deliver the requested work"))
	if !gate {
		w := &save.Workflow
		w.Nodes, w.Edges, w.TerminalIDs = w.Nodes[1:], w.Edges[:1], []string{"planet"}
	}
	return save
}

func supplementCall(t *testing.T, calls <-chan driverCall) driverCall {
	t.Helper()
	select {
	case root := <-calls:
		t.Cleanup(func() { close(root.finish) })
		notebookDispatch(t, root)
		return root
	case <-time.After(5 * time.Second):
		t.Fatal("missing supervisor")
		return driverCall{}
	}
}

func supplementView(t *testing.T, c *Core, p localipc.WorkflowSupplementParams) (localipc.WorkflowPage, localipc.WorkflowState, *localipc.WorkflowPending) {
	t.Helper()
	v, err := c.WorkflowView(t.Context(), localipc.WorkflowViewParams{Workspace: p.Workspace, TreeID: p.TreeID})
	if err != nil {
		t.Fatal(err)
	}
	var state *localipc.WorkflowState
	var pending *localipc.WorkflowPending
	for _, i := range v.WorkflowView.Items {
		switch i.Key {
		case "state":
			state = i.State
		case "pending":
			pending = i.Pending
		}
	}
	if state == nil {
		t.Fatal("missing state")
	}
	return v.WorkflowView, *state, pending
}

func supplementStep(seq int64, during func()) driver.TaskWork {
	return driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", NodeID: "planet", StateSeq: seq},
		RunWorkflow: func(_ context.Context, _ AdmittedNode, input string, _ bool, opts driver.TurnOptions) (string, error) {
			if opts.Notebook != nil || opts.NotebookContext != nil || strings.Contains(input, "PRIVATE") {
				return "", errors.New("planet received supervisor data")
			}
			receipt, err := opts.TaskStarted(opts.TaskRules.Summary())
			if err != nil {
				return "", err
			}
			if err = receipt(opts.TaskRules.SHA256()); err != nil {
				return "", err
			}
			if during != nil {
				during()
			}
			return `{"outputs":[]}`, nil
		}}
}

func supplementAction(t *testing.T, root driverCall, work driver.TaskWork, ok bool) workflowPage {
	t.Helper()
	results, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{work})
	var page workflowPage
	if err != nil || len(results) != 1 || (results[0].Err == nil) != ok || json.Unmarshal([]byte(results[0].Text), &page) != nil ||
		strings.Contains(results[0].Text, "PRIVATE") {
		t.Fatalf("action %s: %v, %+v", work.Workflow.Action, err, results)
	}
	return page
}

func supplementAck(t *testing.T, root driverCall, through int64, ok bool) workflowPage {
	t.Helper()
	result, err := root.book.Call(root.ctx, driver.NotebookArgs{Action: "ack_requirements", ThroughSeq: through})
	var page workflowPage
	if (err == nil) != ok || ok && (json.Unmarshal([]byte(result.JSON), &page) != nil || page.StateSeq <= through || result.Received != nil) {
		t.Fatalf("ack %d: %v", through, err)
	}
	return page
}

func TestWorkflowSupplementIPC(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	save := supplementGraph(t, config, false)
	log, store := historyDiskLog(t, config), session.NewMemory()
	// Lose append's success reply after the real SQLite transaction. The
	// server must confirm that exact row without writing or publishing twice.
	var confirmations atomic.Int64
	hook := logHook{SQLiteStore: log,
		append: func(ctx context.Context, id string, head int64, kind string, data json.RawMessage) (session.TreeEvent, error) {
			row, err := appendFixtureEvent(log, ctx, id, head, kind, data)
			if err == nil && kind == workflowSupplemented {
				return row, session.ErrTreeCommitUnknown
			}
			return row, err
		},
		confirm: func(ctx context.Context, id string, candidate session.TreeEvent) (session.TreeEvent, error) {
			if candidate.Type == workflowSupplemented {
				confirmations.Add(1)
			}
			return log.ConfirmEvent(ctx, id, candidate)
		},
	}
	c, l, calls := startTaskTreeCore(t, config, hook, store)
	ref := savePermissionGraph(t, c, save)
	peer := versionedPeer(t, l, localipc.GroupCore, localipc.GroupWorkflows)
	run := resultWire[localipc.StartTurnResult](t, callWire(t, peer, "start", localipc.WorkflowStart,
		localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "initial goal", PromptLanguage: "zh"}), "start")
	root := supplementCall(t, calls)
	page := supplementAction(t, root, supplementStep(root.tasks.Parent.Seq, nil), true)
	if !page.CanComplete {
		t.Fatal("planet did not finish")
	}
	p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID, ExpectedStateSeq: page.StateSeq,
		Input: "PRIVATE 补充 " + strings.Repeat("中<&>", 1700)}
	for _, bad := range []string{"", " \n ", string([]byte{255}), "abc\x00", strings.Repeat("a", workflow.MaxPublicationBytes+1),
		"prefix\nAuthorization: Bearer hidden-value"} {
		x := p
		x.Input = bad
		requireCode(t, c.WorkflowSupplement(x), "invalid_input")
	}
	x := p
	x.Workspace = t.TempDir()
	requireCode(t, c.WorkflowSupplement(x), errNotFound)
	x = p
	x.TreeID = session.NewID()
	requireCode(t, c.WorkflowSupplement(x), errNotFound)
	limited := versionedPeer(t, l, localipc.GroupCore)
	sessionWireError(t, limited, "denied", localipc.WorkflowSupplement, p, "unsupported_command")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watch, err := c.WorkflowSubscribe(ctx, localipc.WorkflowSubscribeParams{Workspace: dir, TreeID: p.TreeID, AfterStateSeq: p.ExpectedStateSeq})
	if err != nil {
		t.Fatal(err)
	}
	const id = "add"
	query := localipc.GetCommandReceiptParams{OriginInstance: c.InstanceID(), RequestID: id, Method: localipc.WorkflowSupplement}
	receipt := func(conn *localipc.Client) {
		t.Helper()
		got := resultWire[localipc.GetCommandReceiptResult](t, callWire(t, conn, "receipt", localipc.GetCommandReceipt, query), "receipt").CommandReceipt
		want, err := localipc.EncodeFrame(localipc.Result{RequestID: id, Value: localipc.Empty{}})
		if err != nil || got.ValidateFor(id) != nil || got.State != "done" || len(want) > 1024 || got.Reply != string(want[4:]) {
			t.Fatalf("receipt: %+v %v", got, err)
		}
	}
	resultWire[localipc.Empty](t, callWire(t, peer, id, localipc.WorkflowSupplement, p), id)
	other := versionedPeer(t, l, localipc.GroupCore, localipc.GroupWorkflows)
	resultWire[localipc.Empty](t, callWire(t, other, id, localipc.WorkflowSupplement, p), id)
	receipt(other)
	if confirmations.Load() != 1 {
		t.Fatal("missing or repeated confirmation")
	}
	sessionWireError(t, limited, "no-grant", localipc.GetCommandReceipt, query, "unsupported_command")
	x = p
	x.Input = "replacement"
	sessionWireError(t, other, id, localipc.WorkflowSupplement, x, "request_id_conflict")
	if got := callWire(t, peer, "stale", localipc.WorkflowSupplement, p); got != (localipc.Error{RequestID: "stale", Code: "workflow_decision_conflict"}) {
		t.Fatalf("unexpected stale reply %#v", got)
	}
	v, state, _ := supplementView(t, c, p)
	one := v.StateSeq
	if !state.CanSupplement || state.PendingRequirements != 1 || state.RequirementsSeq != one || one <= p.ExpectedStateSeq || state.CanComplete {
		t.Fatalf("wrong supplement state %+v", state)
	}
	delta, err := watch.Next(t.Context())
	raw, _ := json.Marshal(delta)
	if err != nil || delta.PrevStateSeq != p.ExpectedStateSeq || delta.StateSeq != one || len(delta.Changes) != 1 ||
		delta.Changes[0].Key != "state" || *delta.Changes[0].State != state || bytes.Contains(raw, []byte("PRIVATE")) {
		t.Fatal("unsafe or inconsistent delta", err)
	}
	cancel()
	complete := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "complete", StateSeq: one}}
	if result := supplementAction(t, root, complete, false); result.Blocked != nil || result.CanComplete ||
		!strings.Contains(result.RequirementsInstruction, "补充") || !strings.Contains(result.RequirementsInstruction, "ack_requirements") {
		t.Fatal("missing pending action guidance")
	}
	ui := localipc.ReadTaskNotebookParams{Workspace: dir, TreeID: p.TreeID, HeadSeq: v.HeadSeq, Section: "overview"}
	view := resultWire[localipc.ReadTaskNotebookResult](t, callWire(t, peer, "ui", localipc.ReadTaskNotebook, ui), "ui").TaskNotebook
	if len(view.Items) < 2 || view.Items[1].Seq != one || view.Items[1].Author != "user" || view.Items[1].Kind != "supplement" {
		t.Fatal("wrong desktop provenance")
	}
	text, err := root.render(root.ctx, 8192)
	if err != nil || len(text) > 8192 || !json.Valid([]byte(text)) || !strings.Contains(text, "initial goal") || !strings.Contains(text, "PRIVATE") ||
		!strings.Contains(text, "planet") || !strings.Contains(text, "pending_requirements") {
		t.Fatal("missing bounded recovery", err)
	}
	if tiny, err := root.render(root.ctx, 48); err != nil || len(tiny) > 48 || !strings.Contains(tiny, "pending_requirements") {
		t.Fatal("lost narrow-window marker")
	}
	supplementAck(t, root, one, false)
	first, miss := notebookReadPage(t, root, "requirements", 0)
	if first.NextOffset == 0 || miss.Receipt(root.ctx, time.Now().Add(time.Minute), func() error { return nil })(miss.JSON+"x") != nil {
		t.Fatal("expected long input")
	}
	for offset := first.NextOffset; offset > 0; {
		part, result := notebookReadPage(t, root, "requirements", offset)
		if result.Received() == nil {
			offset = part.NextOffset
		} else {
			t.Fatal("failed page echo")
		}
	}
	supplementAck(t, root, one, false)
	var received strings.Builder
	for offset := 0; ; {
		part, result := notebookReadPage(t, root, "requirements", offset)
		for _, item := range part.Items {
			if item.Kind == "supplement" && item.Seq == one && item.Author == "user" {
				received.WriteString(item.Text)
			}
		}
		supplementAck(t, root, one, false)
		if result.Receipt(root.ctx, time.Now().Add(time.Minute), func() error { return nil })(result.JSON) != nil || result.Received() == nil {
			t.Fatal("receipt missing or duplicated")
		}
		if part.NextOffset == 0 {
			break
		}
		offset = part.NextOffset
	}
	if received.String() != p.Input {
		t.Fatal("incomplete UTF-8 recovery")
	}
	x = p
	x.ExpectedStateSeq, x.Input = one, "PRIVATE later requirement"
	if err := c.WorkflowSupplement(x); err != nil {
		t.Fatal(err)
	}
	v, _, _ = supplementView(t, c, p)
	two := v.StateSeq
	supplementAck(t, root, one-1, false)
	supplementAck(t, root, two, false)
	ack := supplementAck(t, root, one, true)
	if ack.PendingRequirements != 1 || ack.RequirementsSeq != two {
		t.Fatal("old ack consumed a later request")
	}
	supplementAck(t, root, one, false)
	for offset := 0; ; {
		part, result := notebookReadPage(t, root, "requirements", offset)
		if result.Received() != nil {
			t.Fatal("receipt rejected")
		}
		if part.NextOffset == 0 {
			break
		}
		offset = part.NextOffset
	}
	ack = supplementAck(t, root, two, true)
	complete.Workflow.StateSeq = ack.StateSeq
	closed := supplementAction(t, root, complete, true)
	x.ExpectedStateSeq = closed.StateSeq
	requireCode(t, c.WorkflowSupplement(x), errWorkflowDecisionConflict)
	root.finish <- nil
	waitTaskLease(t, c, run)
	v, state, _ = supplementView(t, c, p)
	if !state.Completed || state.CanSupplement || state.PendingRequirements != 0 || state.RequirementsSeq != two {
		t.Fatal("wrong final state")
	}
	x.ExpectedStateSeq = v.StateSeq
	requireCode(t, c.WorkflowSupplement(x), errWorkflowDecisionConflict)
	_, err = c.HistoryInputRead(t.Context(), localipc.HistoryInputReadParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, TaskID: run.TreeID, AdmissionSeq: one, HeadSeq: v.HeadSeq})
	requireCode(t, err, errNotFound)
	checkSupplementReplay(t, c, l, log, run.TreeID)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ = startTaskTreeCore(t, config, log, store)
	receipt(versionedPeer(t, l, localipc.GroupCore, localipc.GroupWorkflows))
	cold, after, _ := supplementView(t, c, p)
	if cold.StateSeq != v.StateSeq || !reflect.DeepEqual(after, state) {
		t.Fatal("cold projection differs")
	}
}

func checkSupplementReplay(t *testing.T, c *Core, l *testListener, log *session.SQLiteStore, id string) {
	t.Helper()
	s := emptyTree(id)
	rows := readTree(t, log, id)
	peer := versionedPeer(t, l, localipc.GroupCore)
	if sub := subscribeWire(t, peer, "events", id, 0); sub.Mode != "replay" || sub.HeadSeq != int64(len(rows)) {
		t.Fatal("missing replay")
	}
	for _, e := range rows {
		event := readWire(t, peer).(localipc.Event).Event
		if event.Seq != e.Seq || bytes.Contains(e.Payload, []byte("PRIVATE")) || bytes.Contains(event.Payload, []byte("PRIVATE")) {
			t.Fatalf("body leak or sequence gap at %d", e.Seq)
		}
		record, err := decodeVersionedTreeRecord(e, s.interactionVersion)
		if err != nil {
			t.Fatal(err)
		}
		bad := func(v any) {
			t.Helper()
			if string(event.Payload) != "{}" {
				t.Fatal("private metadata reached the public stream")
			}
			if _, err := s.project(e.Seq, v, c.history); err == nil {
				t.Fatalf("accepted bad %s", e.Type)
			}
		}
		switch row := record.(type) {
		case workflowSupplementRecord:
			r := row
			r.Root.RunID = session.NewID()
			bad(r)
			r = row
			in, ref := *r.Input, *r.Input.Ref
			ref.AdmissionSeq--
			in.Ref = &ref
			r.Input = &in
			bad(r)
		case workflowReadRecord:
			row.CallSeq--
			bad(row)
		case workflowAckRecord:
			x := row
			x.ReceiptSeq = 0
			bad(x)
			x = row
			x.Root.TaskID = session.NewID()
			bad(x)
			x = row
			x.BindingSeq++
			bad(x)
			if row.ThroughSeq < s.workflow.RequirementsSeq {
				row.ThroughSeq = s.workflow.RequirementsSeq
				bad(row)
			}
		}
		view, err := s.project(e.Seq, record, c.history)
		if err != nil {
			t.Fatal(e.Type, err)
		}
		s.apply(view, record, c.history)
	}
	kinds := eventKinds(rows)
	if countMethod(kinds, workflowSupplemented) != 2 || countMethod(kinds, workflowRequirementsAck) != 2 || countMethod(kinds, workflowRequirementsRead) != 2 || !s.workflow.Completed {
		t.Fatal("duplicate write or missing receipt", kinds)
	}
}

func TestWorkflowSupplementInFlightAndRecovery(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	save := supplementGraph(t, config, true)
	log, store := historyDiskLog(t, config), session.NewMemory()
	c, _, calls := startTaskTreeCore(t, config, log, store)
	// Pause after the next lease was reserved, with the previous run
	// settled and the tree unlocked while the real Native adapter binds.
	opening, resume := make(chan struct{}), make(chan struct{})
	defer close(resume)
	adapter := c.drivers[driver.NativeID]
	adapter.prepare = func(c *Core, s *providerconfig.Snapshot, sel driver.Selection) (driverBinding, error) {
		b, err := prepareNative(c, s, sel)
		bind := b.bind
		b.bind = func(in driverOpen) (driver.Driver, error) {
			if in.saved != nil && in.spec.WorkflowStar {
				close(opening)
				<-resume
			}
			return bind(in)
		}
		return b, err
	}
	c.drivers[driver.NativeID] = adapter
	ref := savePermissionGraph(t, c, save)
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "goal", PromptLanguage: "en"})
	if err != nil {
		t.Fatal(err)
	}
	root := supplementCall(t, calls)
	p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID, Input: "PRIVATE during planet"}
	step := supplementStep(root.tasks.Parent.Seq, func() {
		v, err := c.WorkflowView(root.ctx, localipc.WorkflowViewParams{Workspace: dir, TreeID: run.TreeID})
		if err != nil {
			t.Error(err)
			return
		}
		x := p
		x.ExpectedStateSeq = v.WorkflowView.StateSeq
		if err := c.WorkflowSupplement(x); err != nil {
			t.Error(err)
		}
	})
	page := supplementAction(t, root, step, true)
	if page.PendingRequirements != 1 || !strings.Contains(page.RequirementsInstruction, "User") || !slices.Contains(page.Ready, "gate") {
		t.Fatal("lost new requirement or in-flight result")
	}
	gate := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "step", StateSeq: page.StateSeq, NodeID: "gate"}}
	done := make(chan []driver.TaskResult, 1)
	go func() { done <- dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{gate}) }()
	approval := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
	v, state, _ := supplementView(t, c, p)
	if state.InFlight != "gate" || !state.CanSupplement {
		t.Fatal("gate is not waiting")
	}
	p.ExpectedStateSeq, p.Input = v.StateSeq, "PRIVATE during gate"
	if err := c.WorkflowSupplement(p); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetInteraction(approval); err != nil {
		t.Fatal("gate was displaced", err)
	}
	if err := c.AnswerWorkflowGate(WorkflowGateAnswerParams{WorkflowGateParams: WorkflowGateParams{
		Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, GateID: "gate", ApprovalID: approval.ID,
	}, Decision: driver.Allow}); err != nil {
		t.Fatal(err)
	}
	if out := <-done; len(out) != 1 || out[0].Err != nil || json.Unmarshal([]byte(out[0].Text), &page) != nil ||
		page.CanComplete || page.Blocked != nil || page.PendingRequirements != 2 || strings.Contains(out[0].Text, "PRIVATE") {
		t.Fatal("gate did not settle with both requirements pending", out)
	}
	_, receipt := notebookReadPage(t, root, "requirements", 0)
	if receipt.Received() != nil {
		t.Fatal("read receipt failed")
	}
	_, late := notebookReadPage(t, root, "requirements", 0)
	root.finish <- nil
	select {
	case <-opening:
	case <-time.After(5 * time.Second):
		t.Fatal("successor did not start opening")
	}
	v, state, _ = supplementView(t, c, p)
	if state.RunID != "" || !state.CanSupplement {
		t.Fatal("automatic successor lost the preceding settlement")
	}
	p.ExpectedStateSeq, p.Input = v.StateSeq, "PRIVATE between turns"
	if err := c.WorkflowSupplement(p); err != nil {
		t.Fatal(err)
	}
	resume <- struct{}{}
	auto := supplementCall(t, calls)
	if late.Received() == nil || !strings.Contains(auto.request.Input, "ack_requirements") || !strings.Contains(auto.request.Input, `"pending_requirements":3`) || strings.Contains(auto.request.Input, "PRIVATE") {
		t.Fatal("wrong successor evidence or guidance")
	}
	supplementAck(t, auto, page.RequirementsSeq, false)
	auto.finish <- nil
	waitTaskLease(t, c, run)
	v, state, pending := supplementView(t, c, p)
	if pending == nil || pending.Reason != workflow.NoProgress || !slices.Contains(pending.Actions, "continue") || state.PendingRequirements != 3 {
		t.Fatal("unread requirements must not trigger an unbounded loop", pending)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, _, calls = startTaskTreeCore(t, config, log, store)
	decision := localipc.WorkflowDecideParams{Workspace: dir, TreeID: run.TreeID, ExpectedStateSeq: v.StateSeq, PendingID: pending.PendingID, Action: "continue", PromptLanguage: "zh"}
	p.ExpectedStateSeq, p.Input = v.StateSeq, "PRIVATE during decision"
	if err := c.WorkflowSupplement(p); err != nil {
		t.Fatal(err)
	}
	requireCode(t, c.WorkflowDecide(decision), errWorkflowDecisionConflict)
	v, state, pending = supplementView(t, c, p)
	if pending == nil || pending.PendingID != decision.PendingID || state.PendingRequirements != 4 {
		t.Fatal("supplement changed the decision")
	}
	decision.ExpectedStateSeq = v.StateSeq
	if err := c.WorkflowDecide(decision); err != nil {
		t.Fatal(err)
	}
	next := supplementCall(t, calls)
	if !strings.Contains(next.request.Input, "补充") || strings.Contains(next.request.Input, "PRIVATE") {
		t.Fatal("controlled run has wrong guidance")
	}
	supplementAck(t, next, page.RequirementsSeq, false)
	items, _ := notebookReadPage(t, next, "requirements", 0)
	if len(items.Items) != 5 || items.Items[3].Text != "PRIVATE between turns" || items.Items[4].Text != p.Input || items.Items[4].Seq != state.RequirementsSeq {
		t.Fatal("incomplete cold recovery")
	}
	next.finish <- nil
	waitTaskLease(t, c, run)
	v, _, pending = supplementView(t, c, p)
	if pending == nil {
		t.Fatal("missing second decision")
	}
	p.ExpectedStateSeq, p.Input = v.StateSeq, "PRIVATE before stop"
	if err := c.WorkflowSupplement(p); err != nil {
		t.Fatal(err)
	}
	v, _, _ = supplementView(t, c, p)
	decision.PendingID, decision.ExpectedStateSeq, decision.Action = pending.PendingID, v.StateSeq, "terminate"
	if err := c.WorkflowDecide(decision); err != nil {
		t.Fatal(err)
	}
	list, err := c.ListWorkflowSessions(t.Context(), localipc.ListWorkflowSessionsParams{View: "ended"})
	if err != nil || list.Partial || len(list.WorkflowSessions) != 1 || list.WorkflowSessions[0].Status != "terminated" {
		t.Fatal("lost manual termination", list, err)
	}
	v, state, _ = supplementView(t, c, p)
	if !state.Terminated || state.CanSupplement || state.PendingRequirements != 5 {
		t.Fatal("termination fabricated an acknowledgement")
	}
	p.ExpectedStateSeq = v.StateSeq
	requireCode(t, c.WorkflowSupplement(p), errWorkflowDecisionConflict)
}

func TestWorkflowSupplementRace(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	w := supplementGraph(t, config, false).Workflow
	raw, err := w.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, config, "workflows/workflow-draft.json", string(raw))
	ref, err := w.Ref(driver.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	home, work := indexFiles(t, config), indexFiles(t, dir)
	c, conn, err := StartEphemeralWithOptions(t.Context(), config, EphemeralOptions{EnableNativeAskUser: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); c.Close() })
	calls := make(chan driverCall, 1)
	c.factory = registryTestEngine(calls)
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "goal"})
	if err != nil {
		t.Fatal(err)
	}
	root := supplementCall(t, calls)
	p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID, ExpectedStateSeq: root.tasks.Parent.Seq, Input: "PRIVATE first"}
	if err := c.WorkflowSupplement(p); err != nil {
		t.Fatal(err)
	}
	v, _, _ := supplementView(t, c, p)
	page := supplementAction(t, root, supplementStep(v.StateSeq, nil), true)
	readPending := func() {
		t.Helper()
		_, read := notebookReadPage(t, root, "requirements", 0)
		if read.Received() != nil {
			t.Fatal("missing receipt")
		}
	}
	readPending()
	p.ExpectedStateSeq, p.Input = page.StateSeq, "PRIVATE concurrent with ack"
	written := make(chan error, 1)
	go func() { written <- c.WorkflowSupplement(p) }()
	ack := supplementAck(t, root, page.RequirementsSeq, true)
	if err = <-written; err == nil {
		if ack.PendingRequirements != 1 || ack.RequirementsSeq <= page.RequirementsSeq {
			t.Fatal("concurrent ack consumed an unseen requirement")
		}
		readPending()
		ack = supplementAck(t, root, ack.RequirementsSeq, true)
	} else {
		requireCode(t, err, errWorkflowDecisionConflict)
	}
	p.ExpectedStateSeq, p.Input = ack.StateSeq, "PRIVATE concurrent with complete"
	complete := driver.TaskWork{Workflow: &driver.WorkflowAction{Action: "complete", StateSeq: p.ExpectedStateSeq}}
	go func() { written <- c.WorkflowSupplement(p) }()
	out := dispatchTaskResults(root.tasks, root.ctx, []driver.TaskWork{complete})
	err = <-written
	if len(out) != 1 || (out[0].Err == nil) == (err == nil) {
		t.Fatalf("expected one winner: %v %+v", err, out)
	}
	if err == nil {
		_, state, _ := supplementView(t, c, p)
		readPending()
		complete.Workflow.StateSeq = supplementAck(t, root, state.RequirementsSeq, true).StateSeq
		supplementAction(t, root, complete, true)
	} else {
		requireCode(t, err, errWorkflowDecisionConflict)
	}
	root.finish <- nil
	waitTaskLease(t, c, run)
	if !maps.Equal(home, indexFiles(t, config)) || !maps.Equal(work, indexFiles(t, dir)) {
		t.Fatal("ephemeral supplement persisted")
	}
}

func TestWorkflowSupplementPermissions(t *testing.T) {
	for _, tc := range []struct {
		name, rules string
		ok          bool
	}{
		{"ask notebook", `{"ask":["task_notebook"]}`, true},
		{"mixed deny task", `{"ask":["task_notebook"],"deny":["task"]}`, false},
		{"mixed deny notebook", `{"ask":["task"],"deny":["task_notebook"]}`, false},
		{"deny notebook", `{"deny":["task_notebook"]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			save := supplementGraph(t, config, false)
			const key = "STARSCODE_TEST_SUPPLEMENT_KEY"
			t.Setenv(key, "")
			writeCoreRule(t, config, providerconfig.EnvFilename, key+"=synthetic-first\n")
			settings := `{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
				"options":{"baseURL":"https://example.invalid","apiKey":"{env:` + key + `}"},"models":{"model":{}}}},"mcp":{"enabled":false},
				"chat":` + schedulerChat(1, 3, 16, 64) + `,"permissions":` + tc.rules + `}`
			writeSelectionConfig(t, config, settings)
			c, _, calls := startTaskTreeCore(t, config, nil, session.NewMemory())
			ref := savePermissionGraph(t, c, save)
			run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "goal"})
			if err != nil {
				t.Fatal(err)
			}
			root := supplementCall(t, calls)
			p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID, ExpectedStateSeq: root.tasks.Parent.Seq, Input: "PRIVATE new"}
			_, state, _ := supplementView(t, c, p)
			if state.CanSupplement != tc.ok {
				t.Fatal("wrong availability")
			}
			err = c.WorkflowSupplement(p)
			if !tc.ok {
				requireCode(t, err, "permission_unsupported")
				root.finish <- nil
			} else if err != nil {
				t.Fatal(err)
			} else {
				if text, err := root.render(root.ctx, 8192); err != nil || text != "" {
					t.Fatal("ask rule allowed automatic delivery")
				}
				root.finish <- nil
				next := supplementCall(t, calls)
				if strings.Contains(next.request.Input, "PRIVATE") || !strings.Contains(next.request.Input, "ack_requirements") {
					t.Fatal("ask rule must preserve only the pending hint")
				}
				next.finish <- nil
			}
			waitTaskLease(t, c, run)
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c = startTestCore(t, config, newTestListener(), nil, noACPBackend(t))
			// A readConfigInputs call would invalidate this revision after
			// the env-only edit, even if the caller ignored its error.
			c.inspectionRevision = currentView(t, c).SavedRevision
			writeCoreRule(t, config, providerconfig.EnvFilename, key+"=invalid\x00\n")
			v, state, pending := supplementView(t, c, p)
			if c.inspectionRevision == "" || c.snapshot != nil {
				t.Fatal("cold graph read consulted configuration inputs")
			}
			if pending == nil || state.CanSupplement != tc.ok {
				t.Fatal("cold decision lost the original policy")
			}
			p.ExpectedStateSeq = v.StateSeq
			if !tc.ok {
				requireCode(t, c.WorkflowSupplement(p), "permission_unsupported")
				return
			}
			requireCode(t, c.WorkflowSupplement(p), "config_error")
			writeCoreRule(t, config, providerconfig.EnvFilename, key+"=synthetic-rotated\n")
			writeSelectionConfig(t, config, strings.Replace(settings, tc.rules, `{"ask":["task_notebook"],"deny":["task"]}`, 1))
			requireCode(t, c.WorkflowSupplement(p), "permission_unsupported")
			writeSelectionConfig(t, config, strings.Replace(settings, "example.invalid", "other.invalid", 1))
			requireCode(t, c.WorkflowSupplement(p), errConnectionChanged)
			writeSelectionConfig(t, config, settings)
			p.Input = "includes synthetic-rotated"
			requireCode(t, c.WorkflowSupplement(p), "invalid_input")
			p.Input = "PRIVATE after restart"
			if err := c.WorkflowSupplement(p); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWorkflowSupplementRuleEvidence(t *testing.T) {
	id := session.NewID()
	root, _, _ := workflowControlFixture(t, t.TempDir(), id)
	root.Binding.HostTools.NotebookRegistered = true
	root.Selection.PermissionRules = driver.PermissionRuleSummary{Restricted: true, SHA256: strings.Repeat("a", 64)}
	s := emptyTree(id)
	root.WorkflowAttempt.SupplementRulesSHA256 = new(emptyRuleHash)
	if _, err := s.project(1, root, publishedV2DriverRules); err == nil {
		t.Fatal("accepted supplement evidence from a different policy")
	}
	root.WorkflowAttempt.SupplementRulesSHA256 = nil
	view, err := s.project(1, root, publishedV2DriverRules)
	if err != nil {
		t.Fatal(err)
	}
	s.apply(view, root, publishedV2DriverRules)
	if s.supplementRecipient() {
		t.Fatal("mixed rules without evidence enabled supplements")
	}
}

func TestWorkflowSupplementWrongRoot(t *testing.T) {
	t.Run("unregistered with a legal next step", func(t *testing.T) { checkSupplementLostRun(t, false, true) })
	t.Run("registered with only termination", func(t *testing.T) { checkSupplementLostRun(t, true, false) })
	t.Run("ordinary", func(t *testing.T) {
		config, dir := t.TempDir(), t.TempDir()
		writeCoreConfigTask(t, config, "https://example.invalid", true)
		c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
		ordinary, chat, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: ordinary.TreeID, ExpectedStateSeq: chat.tasks.Parent.Seq, Input: "PRIVATE"}
		requireCode(t, c.WorkflowSupplement(p), errNotFound)
		notebookDispatch(t, chat)
		supplementAck(t, chat, 1, false)
		finish()
		waitTaskLease(t, c, ordinary)
	})
}

func checkSupplementLostRun(t *testing.T, registered, seeded bool) {
	t.Helper()
	config, id, log := t.TempDir(), session.NewID(), memorySQLite(t)
	root, _, _ := workflowControlFixture(t, config, id)
	root.Binding.HostTools.NotebookRegistered = registered
	appendSelectionTestRow(t, log, id, 0, runStarted, root)
	p := localipc.WorkflowSupplementParams{Workspace: root.Workspace, TreeID: id, ExpectedStateSeq: 1, Input: "PRIVATE"}
	if seeded {
		// This graph requires a seed that only its first supervisor can publish.
		appendSelectionTestRow(t, log, id, 1, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running})
		out := []workflow.Output{{PortID: "doc", TypeID: "draft", Modality: "text", SHA256: strings.Repeat("a", 64), Bytes: 7}}
		appendSelectionTestRow(t, log, id, 2, workflowSeeded, workflowSeedRecord{Root: root.WorkflowAttempt.Call, Outputs: out})
		p.ExpectedStateSeq = 3
	}
	c, _, _ := startTaskTreeCore(t, config, log, session.NewMemory())
	_, state, pending := supplementView(t, c, p)
	if pending == nil || pending.Kind != "lost_run" || state.CanSupplement {
		t.Fatal("wrong lost-run state")
	}
	requireCode(t, c.WorkflowSupplement(p), errWorkflowDecisionConflict)
	if err := c.WorkflowResolveRun(localipc.WorkflowResolveRunParams{TreeID: id, Workspace: root.Workspace, RunID: root.RunID,
		PendingID: pending.PendingID, ExpectedStateSeq: p.ExpectedStateSeq, State: failed, Confirmed: true}); err != nil {
		t.Fatal(err)
	}
	v, state, pending := supplementView(t, c, p)
	if state.CanSupplement || pending == nil || slices.Contains(pending.Actions, "continue") != seeded {
		t.Fatal("wrong post-resolution capabilities", pending)
	}
	p.ExpectedStateSeq = v.StateSeq
	if registered {
		if !slices.Equal(pending.Actions, []string{"terminate"}) {
			t.Fatal("expected only termination")
		}
		requireCode(t, c.WorkflowSupplement(p), errWorkflowDecisionConflict)
	} else {
		requireCode(t, c.WorkflowSupplement(p), "permission_unsupported")
	}
}

func TestWorkflowSupplementNative(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	save := supplementGraph(t, config, false)
	const text = "PRIVATE 补充核验"
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	var latest atomic.Int64
	provider := worktreeProvider(t, func(w http.ResponseWriter, r *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
		if strings.HasPrefix(input, "Execute this workflow step") {
			if hasSchedulerTool(req, "task_notebook") {
				t.Error("planet received the notebook")
			}
			select {
			case arrived <- struct{}{}:
			case <-r.Context().Done():
				return
			}
			select {
			case <-release:
				writeSelectionReply(w, `{"outputs":[]}`)
			case <-r.Context().Done():
			}
			return
		}
		var page workflowPage
		switch last.ToolCallID {
		case "":
			if !hasSchedulerTool(req, "task_notebook") || json.Unmarshal([]byte(input), &page) != nil {
				t.Error("missing supervisor tools")
				break
			}
			writeSelectionReply(w, "", worktreeTask("run", fmt.Sprintf(`{"action":"step","node_id":"planet","state_seq":"%d"}`, page.StateSeq)))
			return
		case "run":
			var envelope map[string]string
			if json.Unmarshal([]byte(last.Content), &envelope) != nil || json.Unmarshal([]byte(envelope["result"]), &page) != nil ||
				page.PendingRequirements != 1 || page.CanComplete || strings.Contains(last.Content, text) || !strings.Contains(page.RequirementsInstruction, "task_notebook") {
				t.Error("wrong state after concurrent write")
				break
			}
			latest.Store(page.RequirementsSeq)
			writeSelectionReply(w, "", worktreeTool("task_notebook", "read", `{"action":"read","section":"requirements","offset":0}`))
			return
		case "read":
			var book notebookPage
			if json.Unmarshal([]byte(last.Content), &book) != nil || len(book.Items) != 2 || book.Items[1].Text != text || book.Items[1].Seq != latest.Load() {
				t.Error("wrong page in Native request")
				break
			}
			writeSelectionReply(w, "", worktreeTool("task_notebook", "ack", fmt.Sprintf(`{"action":"ack_requirements","through_seq":"%d"}`, latest.Load())))
			return
		case "ack":
			if json.Unmarshal([]byte(last.Content), &page) != nil || page.StateSeq <= latest.Load() || page.PendingRequirements != 0 {
				t.Error("missing acknowledgement")
				break
			}
			writeSelectionReply(w, "", worktreeTask("finish", fmt.Sprintf(`{"action":"complete","state_seq":"%d"}`, page.StateSeq)))
			return
		case "finish":
			writeSelectionReply(w, "done")
			return
		default:
			t.Error("unexpected tool call")
		}
		writeSelectionReply(w, "stop")
	})
	writeTaskTreeConfig(t, config, provider.URL, schedulerChat(1, 2, 4, 16))
	log, l := memorySQLite(t), newTestListener()
	c := startTestCore(t, config, l, log, openNative)
	ref := savePermissionGraph(t, c, save)
	peer := versionedPeer(t, l, localipc.GroupCore, localipc.GroupWorkflows)
	run := resultWire[localipc.StartTurnResult](t, callWire(t, peer, "start", localipc.WorkflowStart,
		localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "goal", PromptLanguage: "en"}), "start")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("planet did not start")
	}
	p := localipc.WorkflowSupplementParams{Workspace: dir, TreeID: run.TreeID, Input: text}
	v, state, _ := supplementView(t, c, p)
	if state.InFlight != "planet" || !state.CanSupplement {
		t.Fatal("expected running planet")
	}
	p.ExpectedStateSeq = v.StateSeq
	resultWire[localipc.Empty](t, callWire(t, peer, "supplement", localipc.WorkflowSupplement, p), "supplement")
	close(release)
	waitTaskLease(t, c, run)
	_, state, _ = supplementView(t, c, p)
	if !state.Completed || state.PendingRequirements != 0 || state.RequirementsSeq != latest.Load() {
		t.Fatalf("incomplete Native round trip %+v", state)
	}
	rows := readTree(t, log, run.TreeID)
	for _, row := range rows {
		if bytes.Contains(row.Payload, []byte("PRIVATE")) {
			t.Fatal("private content in Native event log", row.Type)
		}
	}
	kinds := eventKinds(rows)
	if countMethod(kinds, workflowRequirementsRead) != 1 || countMethod(kinds, workflowRequirementsAck) != 1 {
		t.Fatal("missing proof of delivery", kinds)
	}
}
