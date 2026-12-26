package coreclient

import (
	"context"
	"sync/atomic"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (c *Client) RootWorktreeBranches(ctx context.Context, p localipc.RootWorktreeBranchesParams) (localipc.RootWorktreeListing, error) {
	v, _, err := query[localipc.RootWorktreeBranchesResult](ctx, c, localipc.RootWorktreeBranches, p)
	return v.Listing, err
}

func (c *Client) RootWorktreeDiff(ctx context.Context, p localipc.RootWorktreeDiffParams) (localipc.RootWorktreeDiffPage, error) {
	v, _, err := query[localipc.RootWorktreeDiffResult](ctx, c, localipc.RootWorktreeDiff, p)
	return v.Diff, err
}

// The receipt identifies the original operation without keeping its client,
// project token or request body alive across a workspace switch.
type RootWorktreeReceipt struct {
	key localipc.GetCommandReceiptParams
	id  string
}

func (r RootWorktreeReceipt) Key() localipc.GetCommandReceiptParams { return r.key }

func (r RootWorktreeReceipt) CanCheck(c *Client) bool {
	h := c.Negotiated()
	return r.id != "" && h.Mode == localipc.ModePersistent && h.Allows(r.key.Method) && h.Allows(localipc.GetCommandReceipt)
}

type RootWorktreeChange struct {
	client  *Client
	receipt RootWorktreeReceipt
	params  any
	sent    atomic.Bool
}

func (a *RootWorktreeChange) Receipt() RootWorktreeReceipt { return a.receipt }

func (c *Client) PrepareRootWorktreeChange(params any) (*RootWorktreeChange, error) {
	h := c.Negotiated()
	r := RootWorktreeReceipt{key: localipc.GetCommandReceiptParams{OriginInstance: h.InstanceID, RequestID: newID()}}
	switch p := params.(type) {
	case localipc.RootWorktreeCreateParams:
		r.key.Method, r.id = localipc.RootWorktreeCreate, p.WorktreeID
	case localipc.RootWorktreeCleanParams:
		r.key.Method, r.id = localipc.RootWorktreeClean, p.WorktreeID
	default:
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if !r.CanCheck(c) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	req := localipc.Request{InstanceID: r.key.OriginInstance, RequestID: r.key.RequestID, Method: r.key.Method, Params: params}
	if _, err := localipc.EncodeFrame(req); err != nil {
		return nil, localipc.Error{Code: localipc.CodeInvalidInput}
	}
	return &RootWorktreeChange{client: c, receipt: r, params: params}, nil
}

// WriteOnce never reconnects. A failed transport write can follow delivery
// of the entire frame. Only failure before Send proves it was never sent.
func (a *RootWorktreeChange) WriteOnce(ctx context.Context) (localipc.RootWorktreeCreated, error) {
	r := a.receipt
	if !a.sent.CompareAndSwap(false, true) {
		return r.outcome(nil)
	}
	reply := a.client.exchange(ctx, r.key.RequestID, r.key.Method, a.params)
	if reply.err != nil && !reply.unknown && (reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded) {
		return localipc.RootWorktreeCreated{}, localipc.Error{RequestID: r.key.RequestID, Code: localipc.CodeCancelled}
	}
	return r.outcome(reply.frame)
}

func (r RootWorktreeReceipt) Check(ctx context.Context, c *Client) (localipc.RootWorktreeCreated, error) {
	if !r.CanCheck(c) {
		return r.outcome(nil)
	}
	return r.outcome(c.receiptFrame(ctx, r.key))
}

func (r RootWorktreeReceipt) outcome(frame localipc.Frame) (localipc.RootWorktreeCreated, error) {
	var empty localipc.RootWorktreeCreated
	switch f := frame.(type) {
	case localipc.Result:
		if f.RequestID != r.key.RequestID {
			break
		}
		switch v := f.Value.(type) {
		case localipc.RootWorktreeCreateResult:
			if r.key.Method == localipc.RootWorktreeCreate && v.Created.WorktreeID == r.id {
				return v.Created, nil
			}
		case localipc.RootWorktreeCleanResult:
			if r.key.Method == localipc.RootWorktreeClean && v.Cleaned.WorktreeID == r.id && v.Cleaned.WorktreeState == "cleaned" {
				return empty, nil
			}
		}
	case localipc.Error:
		if f.RequestID != r.key.RequestID || f.Diagnostic != nil || f.Failure != nil {
			break
		}
		// Git and storage failures can leave a branch or directory behind.
		// Only known rejections resolve the lock without a success receipt.
		switch f.Code {
		case "idempotency_full", "core_closing":
			return empty, localipc.Error{RequestID: r.key.RequestID, Code: f.Code}
		case "worktree_dirty", "worktree_busy", "worktree_changed", "worktree_cleaned":
			// Creation can fail identity verification after git worktree add.
			if r.key.Method == localipc.RootWorktreeClean {
				return empty, localipc.Error{RequestID: r.key.RequestID, Code: f.Code}
			}
		case "invalid_workspace", "worktree_base_changed", "worktree_no_branches", "not_git_root":
			if r.key.Method == localipc.RootWorktreeCreate {
				return empty, localipc.Error{RequestID: r.key.RequestID, Code: f.Code}
			}
		}
	}
	return empty, localipc.Error{RequestID: r.key.RequestID, Code: localipc.CodeRunUnresolved}
}
