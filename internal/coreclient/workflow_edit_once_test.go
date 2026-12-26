package coreclient_test

import (
	"context"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func workflowEditPeer(t *testing.T, ctx context.Context, id string) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	grant := []string{localipc.GroupCore, localipc.GroupWorkflows}
	done := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: grant}, func(context.Context) (net.Conn, error) {
			t.Error("unexpected redial")
			return nil, net.ErrClosed
		})
	})
	readFrame(t, peer)
	sendFrame(t, peer, localipc.HelloAck{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Mode: localipc.ModePersistent, Capabilities: grant, InstanceID: id})
	got := wait(t, ctx, done)
	if got.err != nil {
		t.Fatal(got.err)
	}
	t.Cleanup(func() { _ = got.value.Close() })
	return got.value, peer
}

func workflowEditParams() localipc.WorkflowSaveParams {
	w := workflow.WorkflowV1{
		SchemaVersion: 1, WorkflowID: "测试", DisplayName: "测试", State: workflow.Active,
		Nodes: []workflow.Node{
			{Kind: workflow.Star, NodeID: "a", ProfileRef: &driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: "star", Revision: treeA + treeA}},
			{Kind: workflow.Planet, NodeID: "b", ProfileRef: &driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: "planet", Revision: treeB + treeB}},
		},
		Edges:       []workflow.Edge{{Kind: workflow.Delegate, From: "a", To: "b", EdgeID: "e"}},
		TerminalIDs: []string{"b"}, Limits: workflow.Limits{MaxTotalAttempts: 10},
	}
	return localipc.WorkflowSaveParams{Scope: driver.GlobalScope, WorkflowID: w.WorkflowID, ExpectedRevision: workflow.Absent, Workflow: w}
}

func TestWorkflowEditOneAttemptAndExactRecovery(t *testing.T) {
	ctx := testContext(t)
	client, peer := workflowEditPeer(t, ctx, instance)
	p := workflowEditParams()
	ref, _ := p.Workflow.Ref(p.Scope)
	edit, err := client.PrepareWorkflowEdit(localipc.WorkflowSave, p)
	if err != nil {
		t.Fatal(err)
	}
	key := edit.Key()
	p.Workflow.Nodes[0].ProfileRef.ProfileID = "changed"
	p.Workflow.Edges[0].To = "unrelated"
	p.Workflow.TerminalIDs[0] = "unexpected"
	done := async(func() (localipc.WorkflowWriteResult, error) { return edit.WriteOnce(ctx) })
	write := readRequest(t, peer, localipc.WorkflowSave)
	frozen := write.Params.(localipc.WorkflowSaveParams)
	gotRef, _ := frozen.Workflow.Ref(frozen.Scope)
	if gotRef != ref || write.RequestID != key.RequestID || key.Method != write.Method || key.OriginInstance != write.InstanceID {
		t.Fatal("original request changed")
	}
	_ = peer.Close()
	if checkCode(t, wait(t, ctx, done).err, localipc.CodeRunUnresolved).RequestID != write.RequestID {
		t.Fatal("lost write identity")
	}
	if _, err = edit.WriteOnce(ctx); checkCode(t, err, localipc.CodeRunUnresolved).RequestID != write.RequestID {
		t.Fatal("second dispatch changed identity")
	}
	next, remote := workflowEditPeer(t, ctx, nextInstance)
	want := localipc.WorkflowWriteReceipt{Scope: p.Scope, WorkflowID: p.WorkflowID, State: workflow.Active, Revision: ref.Revision}
	for _, tc := range []string{"pending", "unknown", "not_found", "wrongScope", "wrongID", "wrongRevision", "wrongState", "wrongRequest", "storage_error", "ok"} {
		done = async(func() (localipc.WorkflowWriteResult, error) { return next.CheckWorkflowWrite(ctx, edit) })
		query := readFrame(t, remote).(localipc.Request)
		if query.Method != localipc.GetCommandReceipt || query.Params != key || query.InstanceID != nextInstance || query.RequestID == key.RequestID {
			t.Fatalf("%s changed the receipt key or resubmitted the request", tc)
		}
		r := localipc.CommandReceipt{State: "done"}
		receipt, id := want, key.RequestID
		switch tc {
		case "wrongScope":
			receipt.Scope = driver.WorkspaceScope
		case "wrongID":
			receipt.WorkflowID = "other"
		case "wrongRevision":
			receipt.Revision = treeB + treeB
		case "wrongState":
			receipt.State = workflow.Archived
		case "wrongRequest":
			id = query.RequestID
		case "pending", "unknown":
			r.State = tc
		}
		if tc == "not_found" {
			sendFrame(t, remote, localipc.Error{RequestID: query.RequestID, Code: tc})
		} else {
			if r.State == "done" {
				var base localipc.Frame = localipc.Result{RequestID: id, Value: localipc.WorkflowWriteResult{WorkflowWrite: receipt}}
				if tc == "storage_error" {
					base = localipc.Error{RequestID: id, Code: tc}
				}
				raw, err := localipc.EncodeFrame(base)
				if err != nil {
					t.Fatal(err)
				}
				r.Reply = string(raw[4:])
			}
			sendFrame(t, remote, localipc.Result{RequestID: query.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: r}})
		}
		result := wait(t, ctx, done)
		if tc == "ok" {
			if result.err != nil || result.value.WorkflowWrite != want {
				t.Fatalf("valid receipt rejected: %v", result.err)
			}
		} else if e := checkCode(t, result.err, localipc.CodeRunUnresolved); e.RequestID != key.RequestID || e.Detail != "" {
			t.Fatalf("unexpected outcome for %s", tc)
		}
	}
}

func TestWorkflowEditPhysicalVersionAndDefiniteRefusal(t *testing.T) {
	ctx := testContext(t)
	c, peer := workflowEditPeer(t, ctx, instance)
	p := workflowEditParams()
	ref, _ := p.Workflow.Ref(p.Scope)
	for _, method := range []string{localipc.WorkflowArchive, localipc.WorkflowDelete} {
		if _, err := c.PrepareWorkflowEdit(method, p); err == nil {
			t.Fatal("allowed withdrawal without original revision")
		}
	}
	p.ExpectedRevision = ref.Revision
	for _, method := range []string{localipc.WorkflowArchive, localipc.WorkflowDelete, localipc.WorkflowSave} {
		edit, err := c.PrepareWorkflowEdit(method, p)
		if err != nil {
			t.Fatal(err)
		}
		done := async(func() (localipc.WorkflowWriteResult, error) { return edit.WriteOnce(ctx) })
		req := readRequest(t, peer, method)
		if method == localipc.WorkflowSave {
			sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: "workflow_conflict", Detail: "private"})
			if checkCode(t, wait(t, ctx, done).err, "workflow_conflict").Detail != "" {
				t.Fatal("leaked peer detail")
			}
			continue
		}
		want := localipc.WorkflowWriteReceipt{Scope: p.Scope, WorkflowID: p.WorkflowID, Revision: workflow.Absent}
		target := localipc.WorkflowArchiveParams{Scope: p.Scope, WorkflowID: p.WorkflowID, ExpectedRevision: ref.Revision}
		if method == localipc.WorkflowArchive {
			if req.Params != target {
				t.Fatal("wrong archive target")
			}
			w := p.Workflow
			w.State = workflow.Archived
			archived, _ := w.Ref(p.Scope)
			want.Revision, want.State = archived.Revision, w.State
		} else if req.Params != localipc.WorkflowDeleteParams(target) {
			t.Fatal("wrong delete target")
		}
		sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.WorkflowWriteResult{WorkflowWrite: want}})
		if got := wait(t, ctx, done); got.err != nil || got.value.WorkflowWrite != want {
			t.Fatalf("lost %s receipt: %v", method, got.err)
		}
	}
}
