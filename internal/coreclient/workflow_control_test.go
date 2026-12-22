package coreclient_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type workflowControlReceiptHost struct{ receiptHost }

func (h *workflowControlReceiptHost) WorkflowDecide(localipc.WorkflowDecideParams) error {
	return h.execute()
}

func (h *workflowControlReceiptHost) WorkflowResolveRun(localipc.WorkflowResolveRunParams) error {
	return h.execute()
}

func (h *workflowControlReceiptHost) WorkflowSupplement(localipc.WorkflowSupplementParams) error {
	return h.execute()
}

func TestWorkflowControlClientRecoversSameGenerationOnly(t *testing.T) {
	caps := []string{localipc.GroupWorkflows}
	for _, tc := range []struct{ method, generation, code string }{
		{localipc.WorkflowDecide, instance, ""}, {localipc.WorkflowResolveRun, instance, ""},
		{localipc.WorkflowDecide, nextInstance, "instance_changed"}, {localipc.WorkflowResolveRun, "", "run_unresolved"},
		{localipc.WorkflowSupplement, instance, "run_unresolved"},
	} {
		ctx := testContext(t)
		host := &workflowControlReceiptHost{}
		server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
		if err != nil {
			t.Fatal(err)
		}
		capture := &capturedWrites{}
		args := localipc.WorkflowDecisionArgs{MaxTotalAttempts: new(4), MaxRetries: map[string]int{"p": 1},
			MaxReworks: map[string]int{"e": 1}, NodeID: "star", Model: "provider/model", Input: "private"}
		h := coreclient.Handshake{OptionalCapabilities: caps}
		c, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), h, func(ctx context.Context) (net.Conn, error) {
			*args.MaxTotalAttempts, args.MaxRetries["p"], args.MaxReworks["e"] = 5, 2, 2
			if tc.generation == "" {
				return nil, errors.New("private dial error")
			}
			if tc.generation != instance {
				replacement, err := localipc.NewServer(tc.generation, localipc.ModePersistent, caps, host, ipcTestStore(t))
				if err != nil {
					return nil, err
				}
				return receiptPipe(t, ctx, replacement, capture, false), nil
			}
			return receiptPipe(t, ctx, server, capture, false), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		var next *coreclient.Client
		if tc.method == localipc.WorkflowSupplement {
			next, err = c.WorkflowSupplement(ctx, localipc.WorkflowSupplementParams{
				Workspace: "/w", TreeID: treeA, ExpectedStateSeq: 12, Input: "private",
			})
		} else if tc.method == localipc.WorkflowDecide {
			next, err = c.WorkflowDecide(ctx, localipc.WorkflowDecideParams{
				Workspace: "/w", TreeID: treeA, PendingID: treeB, ExpectedStateSeq: 12, Action: "amend", Args: args,
			})
		} else {
			next, err = c.WorkflowResolveRun(ctx, localipc.WorkflowResolveRunParams{
				Workspace: "/w", TreeID: treeA, PendingID: treeB, RunID: runID, ExpectedStateSeq: 12,
				State: "cancelled", Confirmed: true, Terminate: true,
			})
		}
		if next != nil {
			defer next.Close()
		}
		if host.executions.Load() != 1 || len(capture.requests) == 0 {
			t.Fatalf("expected one control write: %v", err)
		}
		req := mustSessionRequest(t, capture.requests[0])
		if tc.code != "" {
			if next != nil || len(capture.requests) != 1 || err != (localipc.Error{RequestID: req.RequestID, Code: tc.code}) {
				t.Fatalf("unsafe retry: %v", err)
			}
		} else if req.Method != tc.method || err != nil || next == nil || next == c ||
			len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
			t.Fatalf("changed or lost receipt: %v", err)
		}
	}
}
