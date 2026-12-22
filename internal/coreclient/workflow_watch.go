package coreclient

import (
	"context"
	"maps"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// WorkflowSnapshot is a complete, read-only view. It may be retained across
// callbacks. Unchanged items share their nested data with earlier views.
// HeadSeq is the physical boundary observed by the last read or delta.
// StateSeq is the graph cursor to use for decisions.
type WorkflowSnapshot struct {
	InstanceID string
	TreeID     string
	HeadSeq    int64
	StateSeq   int64
	Items      map[string]localipc.WorkflowItem
}

func (c *Client) workflowSnapshot(ctx context.Context, workspace, treeID string) (WorkflowSnapshot, error) {
	p := localipc.WorkflowViewParams{Workspace: workspace, TreeID: treeID}
	view := WorkflowSnapshot{InstanceID: c.Negotiated().InstanceID, TreeID: treeID, Items: make(map[string]localipc.WorkflowItem)}
	for {
		result, err := c.WorkflowView(ctx, p)
		if err != nil {
			return WorkflowSnapshot{}, err
		}
		page := result.WorkflowView
		// The wire checks the tree, requested head and strictly increasing keys.
		if p.HeadSeq == 0 {
			view.HeadSeq, view.StateSeq = page.HeadSeq, page.StateSeq
		} else if page.StateSeq != view.StateSeq {
			return WorkflowSnapshot{}, localipc.Error{Code: "protocol_error"}
		}
		for _, item := range page.Items {
			view.Items[item.Key] = item
		}
		if page.NextAfterKey == "" {
			if view.Items["graph"].Graph == nil || view.Items["state"].State == nil || view.lostCanSupplement() {
				return WorkflowSnapshot{}, localipc.Error{Code: "protocol_error"}
			}
			return view, nil
		}
		p.HeadSeq, p.AfterKey = view.HeadSeq, page.NextAfterKey
	}
}

// A pending item and the state it constrains may arrive on different pages.
func (v WorkflowSnapshot) lostCanSupplement() bool {
	pending := v.Items["pending"].Pending
	return pending != nil && pending.Kind == "lost_run" && v.Items["state"].State.CanSupplement
}

func (v WorkflowSnapshot) updated(d localipc.WorkflowDelta) WorkflowSnapshot {
	v.HeadSeq, v.StateSeq = d.StateSeq, d.StateSeq
	v.Items = maps.Clone(v.Items)
	for _, item := range d.Changes {
		if item.Deleted {
			delete(v.Items, item.Key)
		} else {
			v.Items[item.Key] = item
		}
	}
	return v
}

// WatchWorkflow calls apply serially for the initial view, each delta and any
// replacement view. Return nil only after installing the whole view. Any
// callback error stops the watch. Cancel ctx to detach without closing c.
// With a Redial supplied to Open, the watch owns its replacement connections.
// Between successful deltas it retries at most one disconnect and one gap.
func (c *Client) WatchWorkflow(ctx context.Context, workspace, treeID string, apply func(WorkflowSnapshot) error) error {
	// Redial and its handshake must also stop when the client lifetime ends.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	active := c
	defer func() {
		if active != c {
			_ = active.Close()
		}
	}()
	var view WorkflowSnapshot
	var reconnected, refreshed bool
	for {
		var err error
		if view.Items == nil {
			var full WorkflowSnapshot
			full, err = active.workflowSnapshot(ctx, workspace, treeID)
			if err == nil {
				if err := apply(full); err != nil {
					return err
				}
				view = full
			}
		}
		if err == nil {
			p := localipc.WorkflowSubscribeParams{Workspace: workspace, TreeID: treeID, AfterStateSeq: view.StateSeq}
			var rejected error
			err = active.followWorkflow(ctx, p, func(d localipc.WorkflowDelta) error {
				// Next has matched the predecessor against the applied cursor.
				next := view.updated(d)
				if next.lostCanSupplement() || next.Items["state"].State.RequirementsSeq < view.Items["state"].State.RequirementsSeq {
					return localipc.Error{Code: "protocol_error"}
				}
				rejected = apply(next)
				if rejected == nil {
					view = next
					reconnected, refreshed = false, false
				}
				return rejected
			})
			if rejected != nil {
				return rejected
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		problem, _ := err.(localipc.Error)
		if err == ErrSlowConsumer {
			problem.Code = "cursor_expired"
		}
		switch problem.Code {
		case "cursor_expired":
			if refreshed {
				return err
			}
			refreshed = true
			view = WorkflowSnapshot{}
			// An in-band gap leaves the connection usable. A rejected
			// oversized wire frame can also have closed the transport.
			select {
			case <-active.done:
			default:
				continue
			}
		case "instance_changed":
			view = WorkflowSnapshot{}
		default:
			if !active.workflowDisconnected(err) {
				return err
			}
		}
		if reconnected || c.redial == nil || c.ctx.Err() != nil || active.discarded.Err() != nil {
			return err
		}
		next, dialErr := active.Reconnect(ctx, c.redial)
		if dialErr != nil {
			return workflowViewError(dialErr)
		}
		if next.Negotiated().InstanceID != active.Negotiated().InstanceID {
			view = WorkflowSnapshot{}
		}
		if active != c {
			_ = active.Close()
		}
		active, reconnected = next, true
	}
}

func (c *Client) workflowDisconnected(err error) bool {
	// Workflow reads sanitize OS errors. Consult the closed transport only
	// for an unclassified failure, never for a peer's command rejection.
	if e, ok := err.(localipc.Error); ok && e.Code == "command_failed" && e.RequestID == "" {
		select {
		case <-c.done:
			err = c.err
		default:
		}
	}
	return transportError(err)
}

func (c *Client) followWorkflow(ctx context.Context, p localipc.WorkflowSubscribeParams, apply func(localipc.WorkflowDelta) error) error {
	sub, err := c.WorkflowSubscribe(ctx, p)
	if err != nil {
		return err
	}
	defer func() {
		// The watch context can already be cancelled on a shared connection.
		cleanup, cancel := context.WithTimeout(c.ctx, time.Second)
		defer cancel()
		_ = sub.Unsubscribe(cleanup)
	}()
	for {
		if err := sub.Next(ctx, apply); err != nil {
			return err
		}
	}
}
