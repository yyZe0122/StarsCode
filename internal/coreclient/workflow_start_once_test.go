package coreclient_test

import (
	"context"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestWorkflowStartOnceLookupOnly(t *testing.T) {
	ctx := testContext(t)
	c, peer := workflowEditPeer(t, ctx, instance)
	p := startWorkflow
	p.PermissionIntents = []localipc.WorkflowPermissionIntent{{NodeID: "star", Intent: localipc.WorkflowStrictReadOnly}}
	p.AcceptedPermissionDigest = treeA + treeA
	p.StrictAcceptance = true
	attempt, err := c.PrepareWorkflowStart(p)
	if err != nil {
		t.Fatal(err)
	}
	key := attempt.Key()
	p.PermissionIntents[0].Intent = localipc.WorkflowExecute
	p.Workspace = "/other"
	started := async(func() (localipc.StartTurnResult, error) { return attempt.StartOnce(ctx) })
	req := readRequest(t, peer, localipc.WorkflowStart)
	got := req.Params.(localipc.WorkflowStartParams)
	if req.InstanceID != key.OriginInstance || req.RequestID != key.RequestID || req.Method != key.Method ||
		got.Workspace != startWorkflow.Workspace || got.Ref != startWorkflow.Ref || !got.StrictAcceptance ||
		got.PermissionIntents[0].Intent != localipc.WorkflowStrictReadOnly || got.AcceptedPermissionDigest != p.AcceptedPermissionDigest {
		t.Fatal("start parameters changed before dispatch")
	}
	_ = peer.Close()
	if checkCode(t, wait(t, ctx, started).err, localipc.CodeRunUnresolved).RequestID != key.RequestID {
		t.Fatal("lost original request identity")
	}
	if _, err := attempt.StartOnce(ctx); checkCode(t, err, localipc.CodeRunUnresolved).RequestID != key.RequestID {
		t.Fatal("repeated start")
	}
	next, remote := workflowEditPeer(t, ctx, nextInstance)
	for _, state := range []string{"pending", "unknown", "not_found", "storage_error", "invalid", "done"} {
		done := async(func() (localipc.StartTurnResult, error) { return next.CheckWorkflowStart(ctx, attempt) })
		read := readFrame(t, remote).(localipc.Request)
		if read.Method != localipc.GetCommandReceipt || read.Params != key || read.InstanceID != nextInstance || read.RequestID == key.RequestID {
			t.Fatal("changed key or resubmitted start")
		}
		want := localipc.StartTurnResult{TreeID: treeA, RunID: runID}
		r := localipc.CommandReceipt{State: state}
		switch state {
		case "not_found":
			sendFrame(t, remote, localipc.Error{RequestID: read.RequestID, Code: state})
		case "done", "storage_error", "invalid":
			r.State = "done"
			var reply localipc.Frame = localipc.Result{RequestID: key.RequestID, Value: want}
			if state == "storage_error" {
				reply = localipc.Error{RequestID: key.RequestID, Code: state}
			}
			if state == "invalid" {
				reply = localipc.Result{RequestID: key.RequestID, Value: localipc.Empty{}}
			}
			raw, err := localipc.EncodeFrame(reply)
			if err != nil {
				t.Fatal(err)
			}
			r.Reply = string(raw[4:])
		}
		if state != "not_found" {
			sendFrame(t, remote, localipc.Result{RequestID: read.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: r}})
		}
		result := wait(t, ctx, done)
		if state == "done" {
			if result.err != nil || result.value != want {
				t.Fatalf("exact result rejected: %v", result.err)
			}
		} else if e := checkCode(t, result.err, localipc.CodeRunUnresolved); e.RequestID != key.RequestID || e.Detail != "" {
			t.Fatalf("unlocked on %s", state)
		}
	}
}

func TestWorkflowStartOnceGatesAndRefusal(t *testing.T) {
	ctx := testContext(t)
	c, peer := workflowEditPeer(t, ctx, instance)
	p := startWorkflow
	p.Input = "   "
	if _, err := c.PrepareWorkflowStart(p); err == nil {
		t.Fatal("empty task")
	}
	p = startWorkflow
	p.SeedAttachment = &localipc.SeedAttachment{PortID: "picture", MediaID: treeA}
	if _, err := c.PrepareWorkflowStart(p); err == nil {
		t.Fatal("missing media grant")
	}
	a, err := c.PrepareWorkflowStart(startWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	before, cancel := context.WithCancel(ctx)
	cancel()
	_, err = a.StartOnce(before)
	checkCode(t, err, localipc.CodeCancelled)
	a, err = c.PrepareWorkflowStart(startWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	done := async(func() (localipc.StartTurnResult, error) { return a.StartOnce(ctx) })
	req := readRequest(t, peer, localipc.WorkflowStart)
	sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: localipc.CodePermissionEscalation, Detail: "private"})
	if checkCode(t, wait(t, ctx, done).err, localipc.CodePermissionEscalation).Detail != "" {
		t.Fatal("peer diagnostic leaked")
	}
}
