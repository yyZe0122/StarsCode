package coreclient

import (
	"context"
	"io"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// WorkflowView reads one page. Continue with the same HeadSeq and the last
// NextAfterKey until the returned NextAfterKey is empty.
func (c *Client) WorkflowView(ctx context.Context, p localipc.WorkflowViewParams) (localipc.WorkflowViewResult, error) {
	v, _, err := query[localipc.WorkflowViewResult](ctx, c, localipc.WorkflowView, p)
	return v, workflowViewError(err)
}

func workflowViewError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, io.EOF, io.ErrUnexpectedEOF, io.ErrClosedPipe, ErrSlowConsumer:
		return err
	case localipc.ErrFrameSize:
		return localipc.Error{Code: "cursor_expired"}
	}
	e, _ := err.(localipc.Error)
	return localipc.SafeWorkflowViewError(e)
}

// WorkflowSubscription has its own frame and byte budget.
// Its cursor advances between graph commits, which can skip ordinary output.
type WorkflowSubscription struct {
	sub    *Subscription
	treeID string
}

// WorkflowSubscribe returns once the peer has accepted the requested cursor.
func (c *Client) WorkflowSubscribe(ctx context.Context, p localipc.WorkflowSubscribeParams) (*WorkflowSubscription, error) {
	s := &Subscription{client: c, id: newID(), consumeGate: make(chan struct{}, 1)}
	s.applied.Store(p.AfterStateSeq)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return nil, workflowViewError(err)
	}
	c.subscriptions[s.id] = s
	c.mu.Unlock()
	if _, err := c.send(ctx, s.id, localipc.WorkflowSubscribe, p); err != nil {
		s.retire(err)
		return nil, workflowViewError(err)
	}
	stream := &WorkflowSubscription{sub: s, treeID: p.TreeID}
	entry, err := stream.receive(ctx)
	if err != nil {
		if s.retire(err) && ctx.Err() != nil {
			// The request entered the wire. Release a possible concurrent
			// registration without holding up the cancelled caller.
			go c.send(c.ctx, newID(), "unsubscribe", localipc.UnsubscribeParams{SubscriptionID: s.id})
		}
		return nil, err
	}
	if e, ok := entry.frame.(localipc.Error); ok {
		s.retire(e)
		return nil, localipc.SafeWorkflowViewError(e)
	}
	// The wire checks the subscription ID, tree and after_state_seq.
	return stream, nil
}

func (w *WorkflowSubscription) LastApplied() int64 { return w.sub.LastApplied() }

func (w *WorkflowSubscription) Unsubscribe(ctx context.Context) error {
	return workflowViewError(w.sub.Unsubscribe(ctx))
}

func (w *WorkflowSubscription) receive(ctx context.Context) (frameAt, error) {
	s := w.sub
	for {
		if err := ctx.Err(); err != nil {
			return frameAt{}, err
		}
		entry, _, wake, err := s.take(nil)
		if err != nil || entry.frame != nil {
			return entry, workflowViewError(err)
		}
		select {
		case <-ctx.Done():
			return frameAt{}, ctx.Err()
		case <-s.client.done:
		case <-wake:
		}
	}
}

// Next passes a complete update to apply. A failed callback or missing
// predecessor stops this stream without moving its last applied cursor.
func (w *WorkflowSubscription) Next(ctx context.Context, apply func(localipc.WorkflowDelta) error) error {
	s := w.sub
	select {
	case s.consumeGate <- struct{}{}:
		defer func() { <-s.consumeGate }()
	case <-ctx.Done():
		return ctx.Err()
	case <-s.client.discarded.Done():
		return workflowViewError(s.client.err)
	}
	entry, err := w.receive(ctx)
	if err != nil {
		return err
	}
	switch f := entry.frame.(type) {
	case localipc.Error:
		err = localipc.SafeWorkflowViewError(f)
	case localipc.WorkflowDeltaFrame:
		if f.TreeID != w.treeID || f.PrevStateSeq != w.LastApplied() {
			err = localipc.Error{RequestID: s.id, Code: "cursor_expired"}
		} else if err = apply(f.WorkflowDelta); err == nil {
			s.applied.Store(f.StateSeq)
		}
	default:
		err = localipc.Error{RequestID: s.id, Code: "protocol_error"}
	}
	c := s.client
	c.mu.Lock()
	if s.err == nil && c.discarded.Err() == nil {
		if err != nil {
			s.failLocked(err)
		} else {
			s.releaseLocked(entry)
		}
	}
	c.mu.Unlock()
	return err
}
