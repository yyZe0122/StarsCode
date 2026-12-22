package coreclient_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

var startWorkflow = localipc.WorkflowStartParams{
	Workspace: "/目录", Ref: workflow.Ref{Scope: driver.ProjectScope, WorkflowID: "demo", Revision: treeA + treeA},
	Input: " 新建🌟 ",
}

func TestWorkflowStartClientGateAndPrivateReply(t *testing.T) {
	caps := []string{localipc.GroupWorkflows}
	for _, grant := range [][]string{nil, caps} {
		ctx := testContext(t)
		conn, peer := pipePair(t, ctx)
		h := coreclient.Handshake{OptionalCapabilities: caps}
		opened := async(func() (*coreclient.Client, error) { return coreclient.Open(ctx, conn, h, nil) })
		readFrame(t, peer)
		sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: grant, InstanceID: instance})
		ready := wait(t, ctx, opened)
		if ready.err != nil {
			t.Fatal(ready.err)
		}
		c := ready.value
		defer c.Close()
		start := func() (*coreclient.Client, error) {
			_, next, err := c.WorkflowStart(ctx, startWorkflow)
			return next, err
		}
		if len(grant) == 0 {
			if next, err := start(); next != nil || checkCode(t, err, "unsupported_command").Detail != "" || len(c.Negotiated().Capabilities) != 0 {
				t.Fatal("accepted an old peer echo")
			}
			_ = c.Close()
			expectPipeClosed(t, peer)
			continue
		}
		for _, tc := range []struct {
			reply localipc.Frame
			code  string
		}{
			{localipc.Error{Code: "workflow_conflict", Detail: "/private"}, "workflow_conflict"},
			{localipc.Error{Code: "invalid_media"}, "invalid_media"},
			{localipc.Error{Code: "export_conflict"}, "command_failed"},
			{localipc.Error{Code: "approval_unavailable", Detail: "/private"}, "approval_unavailable"},
			{localipc.Error{Code: "private-marker", Detail: "/private"}, "command_failed"},
			{localipc.Error{Code: "workflow_invalid", Diagnostic: &workflow.ValidationError{Field: "node_id", Reason: "duplicate node"}}, "workflow_invalid"},
			{localipc.Result{Value: localipc.StatusResult{State: "private"}}, "protocol_error"},
			{localipc.Result{Value: localipc.StartTurnResult{TreeID: treeA, RunID: strings.Repeat("a", 1024)}}, "protocol_error"},
			{localipc.Error{Code: "rules_error", Detail: strings.Repeat("x", 1024)}, "protocol_error"},
		} {
			done := async(start)
			req := readRequest(t, peer, localipc.WorkflowStart)
			switch reply := tc.reply.(type) {
			case localipc.Error:
				reply.RequestID = req.RequestID
				sendFrame(t, peer, reply)
			case localipc.Result:
				reply.RequestID = req.RequestID
				sendFrame(t, peer, reply)
			}
			if got := wait(t, ctx, done); got.value != nil || got.err != (localipc.Error{RequestID: req.RequestID, Code: tc.code}) {
				t.Fatalf("incorrect start rejection: %+v", got)
			}
		}
	}
}

type workflowStartReceiptHost struct{ receiptHost }

func (h *workflowStartReceiptHost) WorkflowStart(localipc.WorkflowStartParams) (localipc.StartTurnResult, error) {
	return localipc.StartTurnResult{TreeID: treeA, RunID: runID}, h.execute()
}

func TestWorkflowStartClientRecoversSameGenerationOnly(t *testing.T) {
	for _, tc := range []struct{ generation, code string }{
		{instance, ""}, {nextInstance, "instance_changed"}, {"", "run_unresolved"},
	} {
		ctx := testContext(t)
		host := &workflowStartReceiptHost{}
		caps := []string{localipc.GroupWorkflows}
		server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
		if err != nil {
			t.Fatal(err)
		}
		capture := &capturedWrites{}
		launch := startWorkflow
		launch.PermissionIntents = []localipc.WorkflowPermissionIntent{{NodeID: "planet", Intent: localipc.WorkflowPreferReadOnly}}
		launch.AcceptedPermissionDigest, launch.ShareTaskReports = treeA+treeA, true
		h := coreclient.Handshake{OptionalCapabilities: caps}
		c, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), h, func(ctx context.Context) (net.Conn, error) {
			// Changing an editor draft during recovery cannot change this receipt.
			launch.PermissionIntents[0].Intent = localipc.WorkflowExecute
			if tc.generation == "" {
				return nil, errors.New("private dial detail")
			}
			retry := server
			if tc.generation != instance {
				var err error
				retry, err = localipc.NewServer(tc.generation, localipc.ModePersistent, caps, host, ipcTestStore(t))
				if err != nil {
					return nil, err
				}
			}
			return receiptPipe(t, ctx, retry, capture, false), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		v, next, err := c.WorkflowStart(ctx, launch)
		if next != nil {
			defer next.Close()
		}
		if host.executions.Load() != 1 || len(capture.requests) == 0 {
			t.Fatal("expected exactly one workflow start")
		}
		req := mustSessionRequest(t, capture.requests[0])
		launch.PermissionIntents[0].Intent = localipc.WorkflowPreferReadOnly
		if req.Method != localipc.WorkflowStart || !reflect.DeepEqual(req.Params, launch) {
			t.Fatal("wrong workflow request")
		}
		if tc.code != "" {
			if next != nil || len(capture.requests) != 1 || err != (localipc.Error{RequestID: req.RequestID, Code: tc.code}) {
				t.Fatalf("unsafe recovery: %v", err)
			}
		} else if err != nil || next == nil || next == c || v != (localipc.StartTurnResult{TreeID: treeA, RunID: runID}) ||
			len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
			t.Fatalf("lost or changed workflow start receipt: %v", err)
		}
	}
}
