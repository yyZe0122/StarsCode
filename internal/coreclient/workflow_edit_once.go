package coreclient

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// WorkflowEdit pins the original connection, parameters and exact expected
// reply before the caller schedules any I/O. Keep this ticket while unresolved.
type WorkflowEdit struct {
	client *Client
	key    localipc.GetCommandReceiptParams
	params any
	want   localipc.WorkflowWriteReceipt
	sent   atomic.Bool
}

func (e *WorkflowEdit) Key() localipc.GetCommandReceiptParams { return e.key }

// PrepareWorkflowEdit takes the proposed graph for save (including restore)
// and the original physical graph for archive/delete. Only save sends a graph.
func (c *Client) PrepareWorkflowEdit(method string, p localipc.WorkflowSaveParams) (*WorkflowEdit, error) {
	ack := c.Negotiated()
	if !ack.Allows(method) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	invalid := localipc.Error{Code: localipc.CodeWorkflowInvalid}
	if p.WorkflowID != p.Workflow.WorkflowID {
		return nil, invalid
	}
	e := &WorkflowEdit{
		client: c, key: localipc.GetCommandReceiptParams{OriginInstance: ack.InstanceID, Method: method, RequestID: newID()},
		want: localipc.WorkflowWriteReceipt{Scope: p.Scope, WorkflowID: p.WorkflowID, State: p.Workflow.State},
	}
	switch method {
	case localipc.WorkflowSave:
		if err := p.Workflow.Validate(); err != nil {
			invalid.Diagnostic, _ = errors.AsType[*workflow.ValidationError](err)
			return nil, localipc.SafeWorkflowError(invalid)
		}
		// Freeze every nested slice and pointer in the canonical wire form.
		raw, err := p.Workflow.MarshalJSON()
		if err != nil {
			return nil, invalid
		}
		p.Workflow, err = workflow.Decode(raw)
		if err != nil {
			return nil, invalid
		}
		e.params = p
	case localipc.WorkflowArchive, localipc.WorkflowDelete:
		ref, err := p.Workflow.Ref(p.Scope)
		if err != nil || ref.Revision != p.ExpectedRevision {
			return nil, invalid
		}
		target := localipc.WorkflowArchiveParams{Workspace: p.Workspace, Scope: p.Scope, WorkflowID: p.WorkflowID, ExpectedRevision: p.ExpectedRevision}
		if method == localipc.WorkflowArchive {
			p.Workflow.State = workflow.Archived
			e.want.State, e.params = workflow.Archived, target
		} else {
			e.want.State, e.want.Revision, e.params = "", localipc.WorkflowAbsent, localipc.WorkflowDeleteParams(target)
		}
	default:
		return nil, invalid
	}
	if method != localipc.WorkflowDelete {
		ref, err := p.Workflow.Ref(p.Scope)
		if err != nil {
			return nil, invalid
		}
		e.want.Revision = ref.Revision
	}
	request := localipc.Request{InstanceID: ack.InstanceID, RequestID: e.key.RequestID, Method: method, Params: e.params}
	if _, err := localipc.EncodeFrame(request); err != nil {
		return nil, invalid
	}
	return e, nil
}

// WriteOnce never redials, including on an untyped transport write error.
func (e *WorkflowEdit) WriteOnce(ctx context.Context) (localipc.WorkflowWriteResult, error) {
	if !e.sent.CompareAndSwap(false, true) {
		return e.outcome(nil)
	}
	reply := e.client.exchange(ctx, e.key.RequestID, e.key.Method, e.params)
	if reply.err != nil && !reply.unknown && (reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded) {
		return localipc.WorkflowWriteResult{}, workflowError(reply.err)
	}
	return e.outcome(reply.frame)
}

// CheckWorkflowWrite may use a different connection or Core generation.
// A lookup failure (including not_found) never settles the original attempt.
func (c *Client) CheckWorkflowWrite(ctx context.Context, e *WorkflowEdit) (localipc.WorkflowWriteResult, error) {
	ack := c.Negotiated()
	if !e.sent.Load() || !ack.Allows(e.key.Method) || !ack.Allows(localipc.GetCommandReceipt) {
		return e.outcome(nil)
	}
	return e.outcome(c.receiptFrame(ctx, e.key))
}

func (e *WorkflowEdit) outcome(frame localipc.Frame) (localipc.WorkflowWriteResult, error) {
	switch f := frame.(type) {
	case localipc.Result:
		if v, ok := f.Value.(localipc.WorkflowWriteResult); ok && f.RequestID == e.key.RequestID && v.WorkflowWrite == e.want {
			return v, nil
		}
	case localipc.Error:
		if f.RequestID == e.key.RequestID {
			switch f.Code {
			case "workflow_conflict", "workflow_invalid", "workflow_unsafe", "workflow_io_error", "invalid_workspace", "core_closing", "idempotency_full":
				return localipc.WorkflowWriteResult{}, localipc.SafeWorkflowError(f)
			}
		}
	}
	return localipc.WorkflowWriteResult{}, localipc.Error{RequestID: e.key.RequestID, Code: localipc.CodeRunUnresolved}
}
