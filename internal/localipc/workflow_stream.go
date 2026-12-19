package localipc

import (
	"context"
	"errors"
)

// SafeWorkflowViewError never forwards host details, raw values or diagnostics.
func SafeWorkflowViewError(e Error) Error {
	return Error{RequestID: e.RequestID, Code: workflowViewError(CommandError(e.Code)).Error()}
}

func (c *serverConn) subscribeWorkflow(ctx context.Context, id string, key requestSignature, p WorkflowSubscribeParams) {
	if len(c.requests) >= maxConnectionIDs {
		c.reply(errorReply(id, "idempotency_full"))
		return
	}
	// A subscription may be waiting on a cold host or a quiet tree with
	// nothing in the outbox. Bound these readers independently of the queue.
	c.mu.Lock()
	if c.workflowReaders == maxLiveFrames {
		c.stopLocked(errSlowClient)
		c.mu.Unlock()
		return
	}
	c.workflowReaders++
	c.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	r := &receipt{done: make(chan struct{})}
	c.requests[id] = localReceipt{signature: key, workflow: r, cancel: cancel}
	go func() {
		defer func() {
			cancel()
			c.mu.Lock()
			c.workflowReaders--
			c.mu.Unlock()
		}()
		c.sendWorkflow(ctx, id, p, r)
	}()
}

// Queue the acknowledgement first. Pull one delta at a time only after the
// writer has delivered its predecessor. A blocked peer cannot stall a commit,
// or exhaust the live queue merely by replaying a long retained prefix.
func (c *serverConn) sendWorkflow(ctx context.Context, id string, p WorkflowSubscribeParams, r *receipt) {
	stream, err := c.server.host.(workflowsViewHost).WorkflowSubscribe(ctx, p)
	if err == nil && stream == nil {
		err = CommandError("invalid_result")
	}
	ack := WorkflowSubscribeResult{WorkflowSubscription{id, p.TreeID, p.AfterStateSeq}}
	r.bytes, _ = encodeReply(id, ack, workflowViewError(err), MaxPayloadBytes)
	close(r.done)
	raw := r.bytes
	sent := make(chan struct{}, 1)
	for {
		if !c.enqueueStream(ctx, outbound{reply: raw, sent: sent}) || err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-sent:
		}
		if ctx.Err() != nil {
			return
		}
		var d WorkflowDelta
		d, err = stream.Next(ctx)
		if err == nil && (d.TreeID != p.TreeID || d.PrevStateSeq != p.AfterStateSeq || d.StateSeq <= d.PrevStateSeq) {
			err = CommandError("cursor_expired")
		}
		if err == nil {
			raw, err = EncodeFrame(WorkflowDeltaFrame{SubscriptionID: id, WorkflowDelta: d})
			p.AfterStateSeq = d.StateSeq
		}
		if err != nil {
			if errors.Is(err, errWorkflowResult) {
				err = CommandError("invalid_result")
			}
			raw = errorReply(id, workflowViewError(err).Error())
		}
	}
}
