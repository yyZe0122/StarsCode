package coreclient

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// ManageStarsSessionOnce never redials or resubmits. Return the original
// receipt key even on success, since the user may already have left the view.
func (c *Client) ManageStarsSessionOnce(ctx context.Context, params any) (localipc.GetCommandReceiptParams, error) {
	ack := c.Negotiated()
	key := localipc.GetCommandReceiptParams{OriginInstance: ack.InstanceID, RequestID: newID()}
	switch params.(type) {
	case localipc.SetRootPinnedParams:
		key.Method = localipc.SetRootPinned
	case localipc.SetRootArchivedParams:
		key.Method = localipc.SetRootArchived
	case localipc.DeleteRootParams:
		key.Method = localipc.DeleteRoot
	default:
		return key, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if !ack.Allows(localipc.ListWorkflowSessions) || !ack.Allows(key.Method) {
		return key, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	reply := c.exchange(ctx, key.RequestID, key.Method, params)
	if reply.err != nil && !reply.unknown {
		// A writer can report a non-network error after delivering all
		// bytes. Only a queued failure or local rejection proves no send.
		if reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded {
			return key, localipc.Error{Code: localipc.CodeCancelled}
		}
		request := localipc.Request{InstanceID: key.OriginInstance, RequestID: key.RequestID, Method: key.Method, Params: params}
		if _, err := localipc.EncodeFrame(request); err != nil {
			return key, localipc.Error{Code: localipc.CodeProtocolError}
		}
	}
	return key, starsSessionOutcome(key, reply.frame)
}

// CheckStarsSessionWrite only reads the recorded response for the exact
// original instance, method and request ID, including after a Core restart.
func (c *Client) CheckStarsSessionWrite(ctx context.Context, key localipc.GetCommandReceiptParams) error {
	ack := c.Negotiated()
	switch key.Method {
	case localipc.SetRootPinned, localipc.SetRootArchived, localipc.DeleteRoot:
		if ack.Allows(localipc.ListWorkflowSessions) && ack.Allows(key.Method) && ack.Allows(localipc.GetCommandReceipt) {
			return starsSessionOutcome(key, c.receiptFrame(ctx, key))
		}
	}
	return localipc.Error{RequestID: key.RequestID, Code: localipc.CodeRunUnresolved}
}

func starsSessionOutcome(key localipc.GetCommandReceiptParams, frame localipc.Frame) error {
	switch f := frame.(type) {
	case localipc.Result:
		if _, ok := f.Value.(localipc.Empty); ok && f.RequestID == key.RequestID {
			return nil
		}
	case localipc.Error:
		if f.RequestID == key.RequestID {
			switch f.Code {
			case "head_conflict", "invalid_workspace", "not_found", "not_archived", "session_archived", "run_busy", "core_closing", "idempotency_full":
				return localipc.SafeSessionManageError(f)
			case "delete_incomplete":
				if key.Method == localipc.DeleteRoot {
					return localipc.SafeSessionManageError(f)
				}
			}
		}
	}
	return localipc.Error{RequestID: key.RequestID, Code: localipc.CodeRunUnresolved}
}
