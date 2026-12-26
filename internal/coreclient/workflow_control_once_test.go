package coreclient_test

import (
	"context"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestWorkflowControlOnceOriginalReceipt(t *testing.T) {
	for _, tc := range []struct {
		method string
		params any
	}{
		{localipc.WorkflowSupplement, localipc.WorkflowSupplementParams{Workspace: "/w", TreeID: treeA, ExpectedStateSeq: 9, Input: "new"}},
		{localipc.WorkflowDecide, localipc.WorkflowDecideParams{Workspace: "/w", TreeID: treeA, ExpectedStateSeq: 9, PendingID: treeB, Action: "continue"}},
		{localipc.WorkflowResolveRun, localipc.WorkflowResolveRunParams{Workspace: "/w", TreeID: treeA, ExpectedStateSeq: 9, PendingID: treeB, RunID: runID, State: "failed", Confirmed: true}},
		{localipc.WorkflowGateAnswer, localipc.CheckpointParams{Workspace: "/w", TreeID: treeA, RunID: runID, GateID: "gate", ApprovalID: "9", Decision: driver.Deny, Feedback: "revise"}},
		{"answer_approval", localipc.ApprovalParams{TreeID: treeA, TaskID: treeA, ApprovalID: "9", Decision: string(driver.Allow)}},
		{"answer_question", localipc.QuestionParams{TreeID: treeA, TaskID: treeB, QuestionID: "9", Answer: "test"}},
		{localipc.CancelTask, localipc.CancelTaskParams{Workspace: "/w", TreeID: treeA, RunID: runID, TaskID: treeB, AdmissionSeq: 7}},
		{"cancel_run", localipc.RunParams{TreeID: treeA, RunID: runID}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			ctx := testContext(t)
			c, peer := watchClient(t, ctx, func(context.Context) (net.Conn, error) { t.Error("implicit redial"); return nil, net.ErrClosed })
			a, err := c.PrepareWorkflowControl(tc.params)
			if err != nil {
				t.Fatal(err)
			}
			done := async(func() (bool, error) { return true, a.WriteOnce(ctx) })
			req := readFrame(t, peer).(localipc.Request)
			if req.Method != tc.method || a.Key() != (localipc.GetCommandReceiptParams{OriginInstance: instance, RequestID: req.RequestID, Method: tc.method}) {
				t.Fatal("wrong request")
			}
			_ = peer.Close()
			checkCode(t, wait(t, ctx, done).err, localipc.CodeRunUnresolved)
			checkCode(t, a.WriteOnce(ctx), localipc.CodeRunUnresolved)
			next, conn := watchClient(t, ctx, nil)
			for _, correct := range []bool{false, true} {
				check := async(func() (bool, error) { return true, next.CheckWorkflowControl(ctx, a) })
				query := watchRequest(t, conn, instance, localipc.GetCommandReceipt, a.Key())
				var result any = localipc.Empty{}
				if tc.method == localipc.WorkflowGateAnswer {
					gate := localipc.CheckpointReply{Method: tc.method, TreeID: treeA, RunID: runID, GateID: "gate", ApprovalID: "9"}
					if !correct {
						gate.ApprovalID = "8"
					}
					result = localipc.CheckpointResult{Checkpoint: gate}
				} else if !correct {
					result = localipc.StatusResult{State: "completed"}
				}
				raw, err := localipc.EncodeFrame(localipc.Result{RequestID: req.RequestID, Value: result})
				if err != nil {
					t.Fatal(err)
				}
				sendFrame(t, conn, localipc.Result{RequestID: query, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}}})
				got := wait(t, ctx, check)
				if correct && got.err != nil {
					t.Fatal(got.err)
				}
				if !correct {
					checkCode(t, got.err, localipc.CodeRunUnresolved)
				}
			}
		})
	}
}
