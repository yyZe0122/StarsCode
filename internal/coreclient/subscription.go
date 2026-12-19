package coreclient

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Subscription consumes one tree in wire order. Its cursor can be read while
// a callback is running, and resumed on another subscription after it stops.
type Subscription struct {
	client      *Client
	id          string
	cursor      *localipc.Cursor
	treeID      string
	consumeGate chan struct{}
	applied     atomic.Int64

	// Protected by client.mu.
	wake          chan struct{}
	hasBoundary   bool
	boundary      frameAt
	queue         []frameAt
	frames, bytes int
	err           error
}

// Subscribe registers a new stream before sending the request. Next or
// ApplyBefore validates its boundary before applying events or snapshots.
func (c *Client) Subscribe(ctx context.Context, params localipc.SubscribeParams) (*Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	id := newID()
	cursor, err := localipc.NewCursor(id, params.TreeID, params.AfterSeq)
	if err != nil {
		return nil, err
	}
	s := &Subscription{client: c, id: id, cursor: cursor, treeID: params.TreeID, consumeGate: make(chan struct{}, 1)}
	s.applied.Store(params.AfterSeq)
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return nil, err
	}
	c.subscriptions[id] = s
	c.mu.Unlock()
	if _, err := c.send(ctx, id, "subscribe", params); err != nil {
		s.retire(err)
		return nil, err
	}
	return s, nil
}

// LastApplied returns the last sequence for which the consumer succeeded.
func (s *Subscription) LastApplied() int64 { return s.applied.Load() }

// Next applies one event or snapshot, waiting for one to arrive. A tick on
// idle returns false with no error. Callbacks may issue commands on the Client.
func (s *Subscription) Next(ctx context.Context, idle <-chan time.Time, apply func(localipc.Frame) error) (bool, error) {
	return s.applyNext(ctx, idle, nil, apply)
}

// ApplyBefore applies one already queued event or snapshot received before r.
// It returns false when that prefix is exhausted and never waits for frames.
// A receipt is not a tree sequence fence. Use Next and LastApplied to drain
// batches that are still waiting for application confirmations at the peer.
func (s *Subscription) ApplyBefore(ctx context.Context, r Receipt, apply func(localipc.Frame) error) (bool, error) {
	if r.client == nil {
		return false, nil
	}
	if r.client != s.client {
		return false, errors.New("coreclient: receipt belongs to a different connection")
	}
	return s.applyNext(ctx, nil, &r, apply)
}

func (s *Subscription) applyNext(ctx context.Context, idle <-chan time.Time, limit *Receipt, apply func(localipc.Frame) error) (bool, error) {
	c := s.client
	for {
		select {
		case s.consumeGate <- struct{}{}:
		default:
			select {
			case s.consumeGate <- struct{}{}:
			case <-ctx.Done():
				return false, ctx.Err()
			case <-c.ctx.Done():
				return false, c.ctx.Err()
			case <-c.discarded.Done():
				return false, c.err
			case <-idle:
				return false, nil
			}
		}
		applied, wake, err := s.applyQueued(ctx, limit, apply)
		if wake == nil {
			return applied, err
		}
		select {
		case <-wake:
		case <-c.done:
		case <-ctx.Done():
			return false, ctx.Err()
		case <-idle:
			return false, nil
		}
	}
}

// applyQueued owns the consumer gate until one stream frame has been applied
// or the eligible prefix is empty. A non-nil wake lets Next wait without it.
func (s *Subscription) applyQueued(ctx context.Context, limit *Receipt, apply func(localipc.Frame) error) (bool, <-chan struct{}, error) {
	defer func() { <-s.consumeGate }()
	c := s.client
	for {
		if err := ctx.Err(); err != nil {
			return false, nil, err
		}
		if err := c.ctx.Err(); err != nil {
			return false, nil, err
		}
		entry, streamFrame, wake, err := s.take(limit)
		if err == ErrSlowConsumer && limit == nil {
			if err := s.resume(ctx); err != nil {
				return false, nil, err
			}
			continue
		}
		if err != nil || entry.frame == nil {
			return false, wake, err
		}

		err = s.cursor.Apply(entry.frame, apply)
		if streamFrame || err != nil {
			c.mu.Lock()
			seq := s.cursor.LastApplied()
			if streamFrame {
				s.applied.Store(seq)
			}
			if s.err == nil && c.discarded.Err() == nil {
				if err != nil {
					s.failLocked(err)
				} else {
					s.releaseLocked(entry)
				}
			}
			confirm := entry.ack && s.err == nil && c.err == nil
			id := s.id
			c.mu.Unlock()
			if confirm {
				// A failed send closes the transport. The read loop preserves
				// frames already received before that transport failure.
				_ = c.wire.SubscribeApplied(id, seq)
			}
			return err == nil, nil, err
		}
	}
}

// The replay cache is smaller than either stream limit. Request from zero
// for a snapshot, retaining the successful prefix as the cursor floor.
// A receipt fence never crosses into another physical subscription.
func (s *Subscription) resume(ctx context.Context) error {
	c := s.client
	id := newID()
	after := s.LastApplied()
	cursor, err := localipc.NewCursor(id, s.treeID, after)
	if err != nil {
		return err
	}
	// A racing Unsubscribe must either prevent this generation or write
	// its cancellation after the new subscribe request.
	if err := c.acquireSend(ctx); err != nil {
		return err
	}
	defer func() { <-c.sendGate }()
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return c.err
	}
	old := s.id
	if c.subscriptions[old] != s {
		c.mu.Unlock()
		return s.err
	}
	delete(c.subscriptions, old)
	s.id, s.cursor, s.hasBoundary, s.err = id, cursor, false, nil
	c.subscriptions[id] = s
	c.mu.Unlock()
	if err = c.wire.Send(newID(), "unsubscribe", localipc.UnsubscribeParams{SubscriptionID: old}); err == nil {
		err = c.wire.Send(id, "subscribe", localipc.SubscribeParams{TreeID: s.treeID})
	}
	if err != nil {
		s.retire(err)
	}
	return err
}

func (s *Subscription) take(limit *Receipt) (frameAt, bool, <-chan struct{}, error) {
	c := s.client
	c.mu.Lock()
	defer c.mu.Unlock()
	if s.err != nil {
		return frameAt{}, false, nil, s.err
	}
	if c.discarded.Err() != nil {
		return frameAt{}, false, nil, c.err
	}
	if s.boundary.frame != nil && (limit == nil || s.boundary.position <= limit.position) {
		entry := s.boundary
		s.boundary = frameAt{}
		return entry, false, nil, nil
	}
	if len(s.queue) != 0 && (limit == nil || s.queue[0].position <= limit.position) {
		entry := s.queue[0]
		if batch, ok := entry.frame.(localipc.EventsBatch); ok {
			entry.frame = localipc.Event{SubscriptionID: batch.SubscriptionID, Event: batch.Events[0]}
			if len(batch.Events) > 1 {
				// Keep the whole charge and receipt position until the last
				// callback. A CLI consumer may stop at a terminal event.
				batch.Events[0] = localipc.TreeEvent{}
				batch.Events = batch.Events[1:]
				s.queue[0].frame = batch
				entry.ack, entry.frames, entry.bytes = false, 0, 0
				return entry, true, nil, nil
			}
		}
		s.queue[0] = frameAt{}
		s.queue = s.queue[1:]
		if len(s.queue) == 0 {
			s.queue = nil
		}
		// Keep the frame charged until its callback returns.
		return entry, true, nil, nil
	}
	if limit != nil {
		return frameAt{}, false, nil, nil
	}
	if c.err != nil {
		return frameAt{}, false, nil, c.err
	}
	if s.wake == nil {
		s.wake = make(chan struct{})
	}
	return frameAt{}, false, s.wake, nil
}

// Unsubscribe retires this stream locally and sends a separate request to the
// same connection. In-flight frames for this subscription are discarded.
func (s *Subscription) Unsubscribe(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.retire(errors.New("coreclient: subscription closed")) {
		return nil
	}
	_, _, err := query[localipc.Empty](ctx, s.client, "unsubscribe", localipc.UnsubscribeParams{SubscriptionID: s.id})
	return err
}

func (s *Subscription) retire(err error) bool {
	c := s.client
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.subscriptions[s.id] != s {
		return false
	}
	delete(c.subscriptions, s.id)
	if s.err == nil || s.err == ErrSlowConsumer {
		s.err = err
	}
	s.discardLocked()
	s.notifyLocked()
	return true
}

func (s *Subscription) discardLocked() {
	s.frames, s.bytes = 0, 0
	s.queue = nil
	s.boundary = frameAt{}
}

func (s *Subscription) releaseLocked(entry frameAt) {
	s.frames -= entry.frames
	s.bytes -= entry.bytes
}

func (s *Subscription) failLocked(err error) {
	if s.err != nil {
		return
	}
	s.err = err
	s.discardLocked()
	s.notifyLocked()
}

func (s *Subscription) notifyLocked() {
	if s.wake != nil {
		close(s.wake)
		s.wake = nil
	}
}
