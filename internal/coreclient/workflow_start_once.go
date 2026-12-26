package coreclient

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// WorkflowStartAttempt reserves one request on the original client. A lost
// reply can only be looked up, never recovered by replaying the command.
type WorkflowStartAttempt struct {
	client *Client
	key    localipc.GetCommandReceiptParams
	params localipc.WorkflowStartParams
	sent   atomic.Bool
}

func (a *WorkflowStartAttempt) Key() localipc.GetCommandReceiptParams { return a.key }

func (c *Client) PrepareWorkflowStart(p localipc.WorkflowStartParams) (*WorkflowStartAttempt, error) {
	ack := c.Negotiated()
	if !ack.Allows(localipc.WorkflowStart) || (p.SeedAttachment != nil || p.MediaOutput) && !ack.Supports(localipc.GroupMedia) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if strings.TrimSpace(p.Input) == "" || !p.Ref.Valid() {
		return nil, localipc.Error{Code: localipc.CodeInvalidInput}
	}
	p.SeedAttachment = copyOptional(p.SeedAttachment)
	p.PermissionIntents = slices.Clone(p.PermissionIntents)
	key := localipc.GetCommandReceiptParams{OriginInstance: ack.InstanceID, Method: localipc.WorkflowStart, RequestID: newID()}
	if _, err := localipc.EncodeFrame(localipc.Request{InstanceID: key.OriginInstance, Method: key.Method, RequestID: key.RequestID, Params: p}); err != nil {
		return nil, localipc.Error{Code: localipc.CodeInvalidInput}
	}
	return &WorkflowStartAttempt{client: c, key: key, params: p}, nil
}

func (a *WorkflowStartAttempt) StartOnce(ctx context.Context) (localipc.StartTurnResult, error) {
	if !a.sent.CompareAndSwap(false, true) {
		return a.outcome(nil)
	}
	reply := a.client.exchange(ctx, a.key.RequestID, a.key.Method, a.params)
	// Only a cancellation before Send or a failure while queued proves
	// non-delivery. A writer may return an untyped error after a full write.
	if reply.err != nil && !reply.unknown && (reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded) {
		return localipc.StartTurnResult{}, localipc.Error{Code: localipc.CodeCancelled}
	}
	return a.outcome(reply.frame)
}

func (c *Client) CheckWorkflowStart(ctx context.Context, a *WorkflowStartAttempt) (localipc.StartTurnResult, error) {
	ack, old := c.Negotiated(), a.client.Negotiated()
	if !a.sent.Load() || !ack.Allows(a.key.Method) || !ack.Allows(localipc.GetCommandReceipt) || ack.Mode != old.Mode ||
		ack.Mode == localipc.ModeEphemeral && ack.InstanceID != a.key.OriginInstance ||
		(a.params.SeedAttachment != nil || a.params.MediaOutput) && !ack.Supports(localipc.GroupMedia) {
		return a.outcome(nil)
	}
	return a.outcome(c.receiptFrame(ctx, a.key))
}

func (a *WorkflowStartAttempt) outcome(frame localipc.Frame) (localipc.StartTurnResult, error) {
	switch f := frame.(type) {
	case localipc.Result:
		if v, ok := f.Value.(localipc.StartTurnResult); ok && f.RequestID == a.key.RequestID && handoffRunID.MatchString(v.TreeID) && handoffRunID.MatchString(v.RunID) {
			return v, nil
		}
	case localipc.Error:
		if f.RequestID == a.key.RequestID && !uncertainHandoff(f.Code) && f.Code != localipc.CodeCommandFailed &&
			slices.Contains(localipc.Methods[localipc.WorkflowStart].Errors, f.Code) {
			return localipc.StartTurnResult{}, localipc.Error{RequestID: f.RequestID, Code: f.Code}
		}
	}
	return localipc.StartTurnResult{}, localipc.Error{RequestID: a.key.RequestID, Code: localipc.CodeRunUnresolved}
}
