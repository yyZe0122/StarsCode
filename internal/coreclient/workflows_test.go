package coreclient_test

import (
	"bytes"
	"context"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowReceiptHost struct {
	receiptHost
	want localipc.WorkflowWriteResult
}

func (h *workflowReceiptHost) WorkflowSave(context.Context, localipc.WorkflowSaveParams) (localipc.WorkflowWriteResult, error) {
	return h.want, h.execute()
}

func (h *workflowReceiptHost) WorkflowArchive(context.Context, localipc.WorkflowArchiveParams) (localipc.WorkflowWriteResult, error) {
	return h.want, h.execute()
}

func (h *workflowReceiptHost) WorkflowDelete(context.Context, localipc.WorkflowDeleteParams) (localipc.WorkflowWriteResult, error) {
	return h.want, h.execute()
}

func (h *workflowReceiptHost) WorkflowPreflight(context.Context, localipc.WorkflowPreflightParams) (localipc.WorkflowPreflightResult, error) {
	return localipc.WorkflowPreflightResult{}, localipc.CommandError("workflow_conflict")
}

func TestWorkflowClientRecoversOnlyOriginalWrite(t *testing.T) {
	for _, generation := range []string{instance, nextInstance} {
		ctx := testContext(t)
		w := workflow.WorkflowV1{
			SchemaVersion: 1, WorkflowID: "demo", DisplayName: "Demo", State: workflow.Active,
			Nodes: []workflow.Node{{
				NodeID: "review", Kind: workflow.Planet, Required: new(true), MaxRetries: new(2), Layout: &workflow.Layout{},
				ProfileRef: &driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: "review", Revision: treeA + treeA},
				Inputs:     []workflow.Port{{PortID: "doc", TypeID: "article", Modality: "text"}},
			}},
			Edges:       []workflow.Edge{{EdgeID: "draft", Kind: workflow.Delegate, From: "star", To: "review"}},
			TerminalIDs: []string{"review"}, Limits: workflow.Limits{MaxTotalAttempts: 5},
		}
		ref, err := w.Ref(driver.GlobalScope)
		if err != nil {
			t.Fatal(err)
		}
		host := &workflowReceiptHost{want: localipc.WorkflowWriteResult{WorkflowWrite: localipc.WorkflowWriteReceipt{
			Scope: ref.Scope, WorkflowID: ref.WorkflowID, Revision: ref.Revision, State: w.State,
		}}}
		caps := []string{localipc.GroupWorkflows}
		server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
		if err != nil {
			t.Fatal(err)
		}
		capture := &capturedWrites{}
		open := func(redial coreclient.Redial) *coreclient.Client {
			c, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), coreclient.Handshake{OptionalCapabilities: caps}, redial)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			return c
		}
		c := open(func(ctx context.Context) (net.Conn, error) {
			n := &w.Nodes[0]
			n.Layout.X, n.Inputs[0].PortID, *n.Required, *n.MaxRetries = 1, "edit", false, 3
			n.ProfileRef.ProfileID, w.Edges[0].To, w.TerminalIDs[0] = "edit", "edit", "edit"
			retry := server
			if generation != instance {
				var err error
				retry, err = localipc.NewServer(generation, localipc.ModePersistent, caps, host, ipcTestStore(t))
				if err != nil {
					return nil, err
				}
			}
			return receiptPipe(t, ctx, retry, capture, false), nil
		})
		got, next, err := c.WorkflowSave(ctx, localipc.WorkflowSaveParams{
			Scope: ref.Scope, WorkflowID: ref.WorkflowID, ExpectedRevision: localipc.WorkflowAbsent, Workflow: w,
		})
		if next != nil {
			_ = next.Close()
		}
		if host.executions.Load() != 1 {
			t.Fatal("write did not execute exactly once")
		}
		if generation == instance {
			if err != nil || next == nil || next == c || got != host.want || len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
				t.Fatalf("lost or changed workflow receipt: %v", err)
			}
		} else if next != nil || len(capture.requests) != 1 || checkCode(t, err, "instance_changed").Detail != "" {
			t.Fatal("replayed to a new generation")
		}
		c = open(func(context.Context) (net.Conn, error) {
			t.Error("replayed a read")
			return nil, net.ErrClosed
		})
		if _, err := c.WorkflowPreflight(ctx, localipc.WorkflowPreflightParams{Workspace: "/w", Ref: ref}); err == nil {
			t.Fatal("successful preflight after disconnect")
		}
	}
}
