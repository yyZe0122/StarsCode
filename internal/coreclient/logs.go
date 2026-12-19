package coreclient

import (
	"cmp"
	"context"
	"io"
	"net"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Logs owns a dedicated connection. Serialize all calls except Close. A
// cancelled in-flight operation closes this connection to interrupt I/O.
type Logs struct {
	wire   *localipc.Client
	ctx    context.Context
	cancel context.CancelCauseFunc
	stream *logStream
}

// OpenLogs dials a fresh transport to the same Core. As with Reconnect, ctx
// bounds setup only. The new connection shares the main client's lifetime
// context, with its own handshake, reader and Close.
func (c *Client) OpenLogs(ctx context.Context, dial Redial) (*Logs, error) {
	if dial == nil {
		return nil, localipc.Error{Code: "unsupported_command"}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	conn, err := dial(ctx)
	if err != nil {
		return nil, logsError(err)
	}
	transport := &ownedConn{Conn: conn, reader: conn, closeOnce: sync.OnceValue(conn.Close)}
	stop := context.AfterFunc(ctx, func() { _ = transport.Close() })
	wire, err := localipc.NewClient(transport, localipc.Hello{
		Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupDiagnostics},
	})
	stop()
	if ctx.Err() != nil {
		_ = transport.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, logsError(err)
	}
	ack := wire.Negotiated()
	if ack.InstanceID != c.Negotiated().InstanceID {
		_ = wire.Close()
		return nil, localipc.Error{Code: "instance_changed"}
	}
	// NewClient has already checked that the grant is a subset of the offer.
	if ack.Minor != localipc.ProtocolMinor || len(ack.Capabilities) != 1 {
		_ = wire.Close()
		return nil, localipc.Error{Code: "unsupported_command"}
	}
	life, cancel := context.WithCancelCause(c.ctx)
	context.AfterFunc(life, func() { _ = wire.Close() })
	return &Logs{wire: wire, ctx: life, cancel: cancel}, nil
}

func (l *Logs) Close() error {
	l.cancel(net.ErrClosed)
	return logsError(l.wire.Close())
}

func (l *Logs) fail(err error) error {
	l.cancel(logsError(err))
	_ = l.wire.Close()
	return logsError(context.Cause(l.ctx))
}

// Strip peer-controlled codes, IDs and details as well as transport text.
func logsError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	case io.EOF, io.ErrClosedPipe, io.ErrUnexpectedEOF:
		return net.ErrClosed
	}
	if problem, ok := err.(localipc.Error); ok {
		switch problem.Code {
		case "version_mismatch", "unsupported_command", "instance_changed", "protocol_error",
			"diagnostics_connection_required", "diagnostics_unavailable", "cursor_ahead",
			"request_id_conflict", "idempotency_full", "invalid_result", "receipt_too_large":
			return localipc.Error{Code: problem.Code}
		}
	}
	return localipc.Error{Code: "command_failed"}
}

// Query reads one independent page without changing the subscription's scan.
func (l *Logs) Query(ctx context.Context, p localipc.LogsQueryParams) (localipc.LogsPage, error) {
	result, err := logsRequest[localipc.LogsQueryResult](ctx, l, localipc.LogsQuery, p)
	if err != nil {
		return localipc.LogsPage{}, err
	}
	page := result.LogsPage
	if !matchesLogsQuery(page, p) {
		return localipc.LogsPage{}, l.fail(localipc.Error{Code: "protocol_error"})
	}
	return page, nil
}

// The decoder checks ordering and bounds within a page. Check the requested
// window, scan direction and filter here, including progress on empty pages.
func matchesLogsQuery(page localipc.LogsPage, p localipc.LogsQueryParams) bool {
	if p.HeadSeq != nil && *p.HeadSeq != page.HeadSeq || len(page.Entries) > cmp.Or(p.Limit, localipc.LogsDefaultLimit) {
		return false
	}
	after, through := diagnostics.Sequence(0), page.HeadSeq
	if p.AfterSeq != nil {
		after = *p.AfterSeq
		if after > through || page.NextBeforeSeq != nil || page.NextAfterSeq != nil && *page.NextAfterSeq <= after {
			return false
		}
	} else {
		if p.BeforeSeq != nil {
			if *p.BeforeSeq > through {
				return false
			}
			through = max(0, *p.BeforeSeq-1)
		}
		if page.NextAfterSeq != nil || page.NextBeforeSeq != nil && *page.NextBeforeSeq > through {
			return false
		}
	}
	floor := min(through, page.FloorSeq)
	start, end := max(after, floor), through
	if page.NextAfterSeq != nil {
		end = *page.NextAfterSeq
	}
	if page.NextBeforeSeq != nil {
		start = *page.NextBeforeSeq - 1
	}
	// Without a filter every retained sequence in the scan must be present.
	if end-start > localipc.LogsMaxLimit || p.LogsFilter == (localipc.LogsFilter{}) && end-start != diagnostics.Sequence(len(page.Entries)) {
		return false
	}
	for _, e := range page.Entries {
		if e.Seq <= start || e.Seq > end || !p.Matches(e) {
			return false
		}
	}
	if after < floor && (p.AfterSeq != nil || !page.HasMore) {
		return page.Gap != nil && page.Gap.FromSeq == after+1 && page.Gap.ToSeq == floor
	}
	return page.Gap == nil
}

// Only one request can be outstanding. Pushes can precede its receipt, even
// while fetching the first page after a successful subscription.
func logsRequest[T any](ctx context.Context, l *Logs, method string, params any) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if err := context.Cause(l.ctx); err != nil {
		return zero, logsError(err)
	}
	stop := context.AfterFunc(ctx, func() { l.cancel(ctx.Err()) })
	defer stop()
	id := newID()
	if err := l.wire.Send(id, method, params); err != nil {
		return zero, l.fail(err)
	}
	for {
		frame, err := l.read(id)
		if err != nil {
			return zero, err
		}
		if reply, ok := frame.(localipc.Result); ok {
			value, ok := reply.Value.(T)
			if !ok {
				return zero, l.fail(localipc.Error{Code: "protocol_error"})
			}
			return value, nil
		}
		if len(l.stream.pending) == maxBufferedFrames {
			return zero, l.fail(ErrSlowConsumer)
		}
		l.stream.pending = append(l.stream.pending, frame)
	}
}

// read accepts a matching receipt or a strictly newer push on this stream.
// Empty requestID means only a live push or terminal error may arrive.
func (l *Logs) read(requestID string) (localipc.Frame, error) {
	frame, err := l.wire.Read()
	if err != nil {
		return nil, l.fail(err)
	}
	s := l.stream
	switch f := frame.(type) {
	case localipc.Result:
		if f.RequestID == requestID {
			return f, nil
		}
	case localipc.Error:
		if f.RequestID == requestID {
			return nil, logsError(f)
		}
		if s != nil && f.RequestID == s.id && f.Code == "diagnostics_unavailable" {
			return nil, l.fail(f)
		}
	case localipc.LogEntry:
		if s != nil && s.follows(f.SubscriptionID, f.Entry.Seq) && s.filter.Matches(f.Entry) {
			s.live = f.Entry.Seq
			return f, nil
		}
	case localipc.LogGap:
		if s != nil && s.follows(f.SubscriptionID, f.FromSeq) {
			s.live = f.ToSeq
			return f, nil
		}
	}
	return nil, l.fail(localipc.Error{Code: "protocol_error"})
}
