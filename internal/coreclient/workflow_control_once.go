package coreclient

import (
	"context"
	"maps"
	"reflect"
	"slices"
	"sync/atomic"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// WorkflowControlAttempt owns one immutable command on the connection where
// the operator confirmed it. A subsequent connection can only read its receipt.
type WorkflowControlAttempt struct {
	client *Client
	key    localipc.GetCommandReceiptParams
	params any
	sent   atomic.Bool
}

func (a *WorkflowControlAttempt) Key() localipc.GetCommandReceiptParams { return a.key }

func (c *Client) PrepareWorkflowControl(params any) (*WorkflowControlAttempt, error) {
	ack := c.Negotiated()
	key := localipc.GetCommandReceiptParams{OriginInstance: ack.InstanceID, RequestID: newID()}
	switch p := params.(type) {
	case localipc.WorkflowSupplementParams:
		key.Method = localipc.WorkflowSupplement
	case localipc.WorkflowDecideParams:
		key.Method = localipc.WorkflowDecide
		p.Args.MaxTotalAttempts = copyOptional(p.Args.MaxTotalAttempts)
		p.Args.MaxRetries = maps.Clone(p.Args.MaxRetries)
		p.Args.MaxReworks = maps.Clone(p.Args.MaxReworks)
		params = p
	case localipc.WorkflowResolveRunParams:
		key.Method = localipc.WorkflowResolveRun
	case localipc.CheckpointParams:
		key.Method = localipc.WorkflowGateAnswer
		p.Input = copyOptional(p.Input)
		params = p
	case localipc.ApprovalParams:
		key.Method = "answer_approval"
	case localipc.QuestionParams:
		key.Method = "answer_question"
		p.Answers = slices.Clone(p.Answers)
		params = p
	case localipc.CancelTaskParams:
		key.Method = localipc.CancelTask
	case localipc.RunParams:
		key.Method = "cancel_run"
	default:
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if !ack.Allows(localipc.WorkflowView) || !ack.Allows(key.Method) || key.Method == localipc.WorkflowGateAnswer && !ack.Allows(localipc.GetInteraction) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	req := localipc.Request{InstanceID: key.OriginInstance, RequestID: key.RequestID, Method: key.Method, Params: params}
	if _, err := localipc.EncodeFrame(req); err != nil {
		return nil, localipc.Error{Code: localipc.CodeInvalidInput}
	}
	return &WorkflowControlAttempt{client: c, key: key, params: params}, nil
}

// CheckWorkflowControlView rechecks the projection for commands without a
// state_seq field. Ordinary text output may advance HeadSeq independently.
func (c *Client) CheckWorkflowControlView(ctx context.Context, workspace string, want WorkflowSnapshot) error {
	if !c.Negotiated().Allows(localipc.WorkflowView) || c.Negotiated().InstanceID != want.InstanceID {
		return localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	v, err := c.workflowSnapshot(ctx, workspace, want.TreeID)
	if err != nil {
		return err
	}
	if v.StateSeq != want.StateSeq || v.HeadSeq < want.HeadSeq || !reflect.DeepEqual(v.Items, want.Items) {
		return localipc.Error{Code: localipc.CodeWorkflowDecisionConflict}
	}
	return nil
}

func (a *WorkflowControlAttempt) WriteOnce(ctx context.Context) error {
	if !a.sent.CompareAndSwap(false, true) {
		return a.outcome(nil)
	}
	reply := a.client.exchange(ctx, a.key.RequestID, a.key.Method, a.params)
	// Cancellation before Send and a failure while queued are definite.
	// An untyped writer error can follow a complete write.
	if reply.err != nil && !reply.unknown && (reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded) {
		return localipc.Error{RequestID: a.key.RequestID, Code: localipc.CodeCancelled}
	}
	return a.outcome(reply.frame)
}

func (c *Client) CheckWorkflowControl(ctx context.Context, a *WorkflowControlAttempt) error {
	ack, old := c.Negotiated(), a.client.Negotiated()
	if !a.sent.Load() || !ack.Allows(a.key.Method) || !ack.Allows(localipc.WorkflowView) ||
		!ack.Allows(localipc.GetCommandReceipt) || ack.Mode != old.Mode ||
		ack.Mode == localipc.ModeEphemeral && ack.InstanceID != a.key.OriginInstance ||
		a.key.Method == localipc.WorkflowGateAnswer && !ack.Allows(localipc.GetInteraction) {
		return a.outcome(nil)
	}
	if p, ok := a.params.(localipc.WorkflowDecideParams); ok && p.Action != "terminate" && old.Supports(localipc.GroupProfiles) && !ack.Supports(localipc.GroupProfiles) {
		return a.outcome(nil)
	}
	return a.outcome(c.receiptFrame(ctx, a.key))
}

func (a *WorkflowControlAttempt) outcome(frame localipc.Frame) error {
	switch f := frame.(type) {
	case localipc.Result:
		if f.RequestID == a.key.RequestID {
			if p, ok := a.params.(localipc.CheckpointParams); ok {
				r, ok := f.Value.(localipc.CheckpointResult)
				if ok && reflect.DeepEqual(r.Checkpoint, localipc.CheckpointReply{Method: localipc.WorkflowGateAnswer, TreeID: p.TreeID, RunID: p.RunID, GateID: p.GateID, ApprovalID: p.ApprovalID}) {
					return nil
				}
			} else if _, ok := f.Value.(localipc.Empty); ok {
				return nil
			}
		}
	case localipc.Error:
		if f.RequestID == a.key.RequestID && !uncertainHandoff(f.Code) && f.Code != localipc.CodeCommandFailed &&
			f.Code != localipc.CodeHandoffDeliveryUnconfirmed && slices.Contains(localipc.Methods[a.key.Method].Errors, f.Code) {
			return localipc.Error{RequestID: f.RequestID, Code: f.Code}
		}
	}
	return localipc.Error{RequestID: a.key.RequestID, Code: localipc.CodeRunUnresolved}
}
