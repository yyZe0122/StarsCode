// Package coreclient routes replies and subscriptions on an authenticated Core transport.
package coreclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Handshake lists required and optional IPC groups.
type Handshake struct {
	Capabilities         []string
	OptionalCapabilities []string
	// NegotiateHandoff requests the optional v1 extension on each core connection.
	NegotiateHandoff bool
	// NegotiateToolCalls requests tool start sequences on each core connection.
	NegotiateToolCalls bool
}

// Redial opens an authenticated transport to the existing endpoint without launching Core.
type Redial func(context.Context) (net.Conn, error)

const maxBufferedFrames = localipc.MaxStreamFrames

// ErrSlowConsumer reports that a single stream exceeded its frame or byte budget.
var ErrSlowConsumer = errors.New("coreclient: slow_consumer")

// Client owns one physical connection. Commands can be issued concurrently.
type Client struct {
	ctx       context.Context
	wire      *localipc.Client
	handshake Handshake
	handoff   bool
	toolCalls bool
	redial    Redial
	done      chan struct{}
	sendGate  chan struct{}
	discarded context.Context
	discard   context.CancelFunc

	mu            sync.Mutex
	err           error // Set once before done is closed.
	position      uint64
	waiters       map[string]chan frameAt
	subscriptions map[string]*Subscription
}

// Receipt identifies a point in the incoming frame order of one Client.
type Receipt struct {
	client   *Client
	position uint64
}

type frameAt struct {
	frame         localipc.Frame
	position      uint64
	frames, bytes int
	ack           bool
}

// Open takes ownership of conn, including when negotiation fails. Cancelling
// ctx closes the connection and wakes its waiters.
func Open(ctx context.Context, conn net.Conn, handshake Handshake, redial Redial) (*Client, error) {
	handshake.Capabilities = slices.Clone(handshake.Capabilities)
	handshake.OptionalCapabilities = slices.Clone(handshake.OptionalCapabilities)
	return open(ctx, ctx, conn, handshake, redial)
}

// Reconnect uses a dial-only transport and the original handshake policy.
// ctx bounds the dial and handshake. The new client inherits the old lifetime.
func (c *Client) Reconnect(ctx context.Context, redial Redial) (*Client, error) {
	conn, err := redial(ctx)
	if err != nil {
		return nil, err
	}
	return open(c.ctx, ctx, conn, c.handshake, redial)
}

type ownedConn struct {
	net.Conn
	reader    io.Reader
	closeOnce func() error
}

func (c *ownedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
func (c *ownedConn) Close() error               { return c.closeOnce() }

func open(ctx, handshakeCtx context.Context, conn net.Conn, handshake Handshake, redial Redial) (*Client, error) {
	// Keep the reply until NewClient returns so a mismatched ack can be reported
	// as version_mismatch, just like a peer's explicit handshake rejection.
	var handshakeReply bytes.Buffer
	transport := &ownedConn{Conn: conn, reader: io.TeeReader(conn, &handshakeReply), closeOnce: sync.OnceValue(conn.Close)}
	if err := handshakeCtx.Err(); err != nil {
		_ = transport.Close()
		return nil, err
	}
	stopHandshake := context.AfterFunc(handshakeCtx, func() { _ = transport.Close() })
	wire, err := localipc.NewClient(transport, localipc.Hello{
		Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor,
		// The IPC encoder sorts and deduplicates the offered union.
		Capabilities: slices.Concat(handshake.Capabilities, handshake.OptionalCapabilities),
	})
	stopHandshake()
	transport.reader = conn
	if ctxErr := handshakeCtx.Err(); ctxErr != nil {
		_ = transport.Close()
		return nil, ctxErr
	}
	if err != nil {
		// Only a fully decoded handshake can be a mismatched acknowledgment.
		// Never retry a rejected length header with the larger handoff limit.
		if rejection, ok := err.(localipc.Error); !ok || rejection.Code != "protocol_error" {
			return nil, err
		}
		if frame, decodeErr := localipc.ReadFrame(&handshakeReply); decodeErr == nil {
			if ack, ok := frame.(localipc.HelloAck); ok && ack.Major != localipc.ProtocolMajor {
				return nil, localipc.Error{Code: "version_mismatch", SupportedMajor: &ack.Major}
			}
		}
		return nil, err
	}
	ack := wire.Negotiated()
	// NewClient has checked the protocol version and the group subset.
	if err := requireHandshake(ack, handshake); err != nil {
		_ = wire.Close()
		return nil, err
	}
	discarded, discard := context.WithCancel(context.Background())
	c := &Client{
		ctx: ctx, wire: wire, handshake: handshake, redial: redial,
		done: make(chan struct{}), sendGate: make(chan struct{}, 1), discarded: discarded, discard: discard,
		waiters: make(map[string]chan frameAt), subscriptions: make(map[string]*Subscription),
	}
	stop := context.AfterFunc(ctx, func() { _ = c.shutdown(ctx.Err(), true) })
	go c.readLoop(stop)
	// Neither extension inherits a grant from a previous connection or from
	// the other probe. Finish both before exposing the transport to callers.
	if handshake.NegotiateHandoff && ack.Allows(localipc.HandoffCapabilities) {
		c.handoff, err = negotiate[localipc.HandoffCapabilitiesResult](handshakeCtx, c, localipc.HandoffCapabilities,
			localipc.HandoffCapabilitiesParams{Version: localipc.HandoffCapabilitiesVersion})
	}
	if err == nil && handshake.NegotiateToolCalls && ack.Allows(localipc.ToolCallCapabilities) {
		c.toolCalls, err = negotiate[localipc.ToolCallCapabilitiesResult](handshakeCtx, c, localipc.ToolCallCapabilities,
			localipc.ToolCallCapabilitiesParams{Version: localipc.ToolCallCapabilitiesVersion})
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

func negotiate[T any](ctx context.Context, c *Client, method string, params any) (bool, error) {
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _, err := query[T](probe, c, method, params) // The wire decoder checks the exact version.
	if e, ok := err.(localipc.Error); ok && e.Code == localipc.CodeUnsupportedCommand {
		return false, nil
	}
	return err == nil, err
}

func requireHandshake(ack localipc.HelloAck, handshake Handshake) error {
	for _, capability := range handshake.Capabilities {
		if !slices.Contains(ack.Capabilities, capability) {
			return localipc.Error{Code: "unsupported_command", Detail: "Core IPC is missing required capability " + capability}
		}
	}
	return nil
}

// Negotiated returns the acknowledged protocol and Core instance identity.
func (c *Client) Negotiated() localipc.HelloAck { return c.wire.Negotiated() }

// HandoffNegotiated applies only to this physical connection.
func (c *Client) HandoffNegotiated() bool { return c.handoff }

// ToolCallsNegotiated applies only to this physical connection.
func (c *Client) ToolCallsNegotiated() bool { return c.toolCalls }

// Disconnected reports whether this transport has already shut down.
func (c *Client) Disconnected() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Close releases the connection and its subscriptions. It is safe to repeat.
func (c *Client) Close() error { return c.shutdown(net.ErrClosed, true) }

func (c *Client) shutdown(err error, discard bool) error {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
		clear(c.waiters)
		close(c.done)
	}
	if discard && c.discarded.Err() == nil {
		for _, sub := range c.subscriptions {
			sub.discardLocked()
		}
		clear(c.subscriptions)
		// A passive disconnect leaves received frames and receipt recovery available.
		c.discard()
	}
	c.mu.Unlock()
	return c.wire.Close()
}

func (c *Client) readLoop(stop func() bool) {
	defer stop()
	for {
		frame, err := c.wire.Read()
		if err != nil {
			// Frames already read still precede a transport failure.
			_ = c.shutdown(err, false)
			return
		}
		if err := c.route(frame); err != nil {
			_ = c.shutdown(err, true)
			return
		}
	}
}

func (c *Client) route(frame localipc.Frame) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	c.position++
	entry := frameAt{frame: frame, position: c.position, frames: 1, bytes: c.wire.FrameBytes()}
	switch f := frame.(type) {
	case localipc.Result:
		c.routeReply(f.RequestID, entry)
	case localipc.Error:
		if sub := c.subscriptions[f.RequestID]; sub != nil && f.Code == "slow_consumer" {
			sub.failLocked(ErrSlowConsumer)
			return nil
		}
		// Graph subscriptions have no physical tree cursor. An error after
		// their acknowledgement follows every already queued delta.
		if sub := c.subscriptions[f.RequestID]; sub != nil && sub.cursor == nil && sub.hasBoundary {
			return c.routeStream(f.RequestID, entry)
		}
		c.routeReply(f.RequestID, entry)
	case localipc.WorkflowDeltaFrame:
		return c.routeStream(f.SubscriptionID, entry)
	case localipc.EventsBatch:
		entry.ack = true
		entry.frames = len(f.Events)
		return c.routeStream(f.SubscriptionID, entry)
	case localipc.Event:
		// Only events that cannot fit a one-item batch use the standalone
		// encoding in the root delivery window.
		entry.ack = localipc.StandaloneEvent(entry.bytes)
		return c.routeStream(f.SubscriptionID, entry)
	case localipc.Snapshot:
		entry.ack = true
		return c.routeStream(f.SubscriptionID, entry)
	}
	return nil
}

func (c *Client) routeReply(id string, entry frameAt) {
	if waiter := c.waiters[id]; waiter != nil {
		delete(c.waiters, id)
		waiter <- entry
	} else if sub := c.subscriptions[id]; sub != nil && sub.err == nil && !sub.hasBoundary {
		sub.hasBoundary = true
		sub.boundary = entry
		sub.notifyLocked()
	}
}

func (c *Client) routeStream(id string, entry frameAt) error {
	sub := c.subscriptions[id]
	if sub == nil || sub.err != nil {
		return nil // A retired subscription may still have frames on the wire.
	}
	if !sub.hasBoundary {
		return localipc.Error{RequestID: id, Code: "protocol_error", Detail: "stream frame before subscription boundary"}
	}
	if sub.frames+entry.frames > localipc.MaxStreamFrames || sub.bytes+entry.bytes > localipc.MaxStreamBytes {
		sub.failLocked(ErrSlowConsumer)
		return nil
	}
	sub.frames += entry.frames
	sub.bytes += entry.bytes
	sub.queue = append(sub.queue, entry)
	sub.notifyLocked()
	return nil
}

type commandReply struct {
	frame   localipc.Frame
	at      Receipt
	err     error
	unknown bool
}

// send serializes entry to the wire so callers can cancel while queued.
// The boolean reports whether the request entered wire.Send.
func (c *Client) send(ctx context.Context, id, method string, params any) (bool, error) {
	if err := c.acquireSend(ctx); err != nil {
		return false, err
	}
	defer func() { <-c.sendGate }()
	return true, c.wire.Send(id, method, params)
}

func (c *Client) acquireSend(ctx context.Context) error {
	select {
	case c.sendGate <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.err
	}
	if err := ctx.Err(); err != nil {
		<-c.sendGate
		return err
	}
	if err := c.ctx.Err(); err != nil {
		<-c.sendGate
		return err
	}
	select {
	case <-c.done:
		<-c.sendGate
		return c.err
	default:
		return nil
	}
}

func (c *Client) exchange(ctx context.Context, id, method string, params any) commandReply {
	if err := ctx.Err(); err != nil {
		return commandReply{err: err}
	}
	if err := c.ctx.Err(); err != nil {
		return commandReply{err: err}
	}
	waiter := make(chan frameAt, 1)
	c.mu.Lock()
	if c.err != nil {
		reply := commandReply{at: Receipt{c, c.position}, err: c.err}
		c.mu.Unlock()
		return reply
	}
	c.waiters[id] = waiter
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiters, id)
		c.mu.Unlock()
	}()

	sent, interrupted := c.send(ctx, id, method, params)
	if sent && interrupted != nil && !transportError(interrupted) {
		return commandReply{err: interrupted}
	}
	if interrupted == nil {
		select {
		case entry := <-waiter:
			return commandReply{frame: entry.frame, at: Receipt{c, entry.position}}
		case <-ctx.Done():
			interrupted = ctx.Err()
		case <-c.done:
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	// Preserve a reply that was routed before a concurrent shutdown.
	select {
	case entry := <-waiter:
		return commandReply{frame: entry.frame, at: Receipt{c, entry.position}}
	default:
	}
	if sent && c.err != nil {
		interrupted = c.err
	}
	return commandReply{at: Receipt{c, c.position}, err: interrupted, unknown: sent}
}

func transportError(err error) bool {
	var transport net.Error
	return errors.As(err, &transport) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.ErrShortWrite) || errors.Is(err, net.ErrClosed) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
