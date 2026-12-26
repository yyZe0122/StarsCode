package coreclient

import (
	"context"
	"sync/atomic"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// SessionChange is bound to the confirming connection. Keep just Key() in
// the receipt list, so an unconfirmed rename need not retain its text.
type SessionChange struct {
	client *Client
	key    localipc.GetCommandReceiptParams
	params any
	sent   atomic.Bool
}

func (a *SessionChange) Key() localipc.GetCommandReceiptParams { return a.key }

func (c *Client) PrepareSessionChange(params any) (*SessionChange, error) {
	ack := c.Negotiated()
	key := localipc.GetCommandReceiptParams{OriginInstance: ack.InstanceID, RequestID: newID()}
	switch params.(type) {
	case localipc.RenameRootParams:
		key.Method = localipc.RenameRoot
	case localipc.SetRootPinnedParams:
		key.Method = localipc.SetRootPinned
	case localipc.SetRootArchivedParams:
		key.Method = localipc.SetRootArchived
	case localipc.DeleteRootParams:
		key.Method = localipc.DeleteRoot
	default:
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if !ack.Allows(localipc.ListSessions) || !ack.Allows(key.Method) || !ack.Allows(localipc.GetCommandReceipt) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	req := localipc.Request{InstanceID: key.OriginInstance, RequestID: key.RequestID, Method: key.Method, Params: params}
	if _, err := localipc.EncodeFrame(req); err != nil {
		return nil, localipc.Error{Code: localipc.CodeInvalidInput}
	}
	return &SessionChange{client: c, key: key, params: params}, nil
}

// WriteOnce never reconnects. A non-network writer error may still follow
// delivery of the entire frame. Only a failure before Send proves no write.
func (a *SessionChange) WriteOnce(ctx context.Context) error {
	if !a.sent.CompareAndSwap(false, true) {
		return sessionChangeOutcome(a.key, nil)
	}
	reply := a.client.exchange(ctx, a.key.RequestID, a.key.Method, a.params)
	if reply.err != nil && !reply.unknown && (reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded) {
		return localipc.Error{RequestID: a.key.RequestID, Code: localipc.CodeCancelled}
	}
	return sessionChangeOutcome(a.key, reply.frame)
}

// CheckSessionChange only asks for a stored reply to the original request.
func (c *Client) CheckSessionChange(ctx context.Context, key localipc.GetCommandReceiptParams) error {
	ack := c.Negotiated()
	switch key.Method {
	case localipc.RenameRoot, localipc.SetRootPinned, localipc.SetRootArchived, localipc.DeleteRoot:
		if ack.Allows(localipc.ListSessions) && ack.Allows(key.Method) && ack.Allows(localipc.GetCommandReceipt) &&
			(ack.Mode == localipc.ModePersistent || ack.InstanceID == key.OriginInstance) {
			return sessionChangeOutcome(key, c.receiptFrame(ctx, key))
		}
	}
	return sessionChangeOutcome(key, nil)
}

func sessionChangeOutcome(key localipc.GetCommandReceiptParams, frame localipc.Frame) error {
	switch f := frame.(type) {
	case localipc.Result:
		if _, ok := f.Value.(localipc.Empty); ok && f.RequestID == key.RequestID {
			return nil
		}
	case localipc.Error:
		if f.RequestID == key.RequestID && f.Diagnostic == nil {
			switch f.Code {
			case "head_conflict", "invalid_workspace", "not_found", "session_archived", "run_busy", "core_closing", "idempotency_full":
				return localipc.SafeSessionManageError(f)
			case "invalid_title":
				if key.Method == localipc.RenameRoot {
					return localipc.SafeSessionManageError(f)
				}
			case "not_archived", "delete_incomplete":
				if key.Method == localipc.DeleteRoot {
					return localipc.SafeSessionManageError(f)
				}
			}
		}
	}
	return localipc.Error{RequestID: key.RequestID, Code: localipc.CodeRunUnresolved}
}
