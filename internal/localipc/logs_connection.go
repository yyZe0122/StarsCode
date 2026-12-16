package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
)

type logsHost interface {
	LogsQuery(context.Context, string, LogsQueryParams) (LogsQueryResult, error)
	LogsLive(diagnostics.Sequence) (diagnostics.LiveView, error)
}

type logsMode uint8

const (
	logsDisabled logsMode = iota
	logsMixed
	logsDedicated
)

func (h HelloAck) logsMode() logsMode {
	if h.Minor < 7 || !slices.Contains(h.Capabilities, DiagnosticsLogs) {
		return logsDisabled
	}
	if len(h.Capabilities) != 1 {
		return logsMixed
	}
	return logsDedicated
}

func (m logsMode) gate(method string) string {
	if logsMethod(method) {
		switch m {
		case logsDisabled:
			return "unsupported_command"
		case logsMixed:
			return "diagnostics_connection_required"
		}
	} else if m == logsDedicated && method != methodPing {
		return "unsupported_command"
	}
	return ""
}

// Shared frames such as ping and cursor_ahead follow the negotiated connection.
func (c frameConn) frameLimit(payloadBytes int) int {
	if c.logs == logsDedicated {
		return LogsFrameBytes
	}
	return max(MaxPayloadBytes, payloadBytes) + frameHeaderSize
}

// Matches applies the same exact filters to historical and live records.
func (f LogsFilter) Matches(entry diagnostics.Entry) bool {
	return (f.Level == "" || f.Level == entry.Level) &&
		(f.Component == "" || f.Component == entry.Component) &&
		(f.TreeID == "" || f.TreeID == entry.TreeID)
}

func (c *serverConn) dispatchLogs(ctx context.Context, req Request) error {
	params, err := decodeLogsParams(req.Method, req.Params.(json.RawMessage))
	if err != nil {
		return err
	}
	if p, ok := params.(LogsQueryParams); ok {
		id := req.RequestID
		c.readCommand(id, func() (any, error) {
			result, err := c.server.logs.LogsQuery(ctx, id, p)
			switch {
			case err == nil:
				return result, nil
			case errors.Is(err, CommandError("cursor_ahead")):
				return nil, CommandError("cursor_ahead")
			default:
				return nil, CommandError("diagnostics_unavailable")
			}
		})
	} else {
		// Only the writer activates and retires streams, in control frame order.
		req.Params = params
		c.enqueueControl(outbound{logControl: &req})
	}
	return nil
}

type logsStream struct {
	id      string
	filter  LogsFilter
	cursor  diagnostics.Sequence
	changed <-chan struct{} // nil while catching up
}

func (c *serverConn) logsControl(req Request) []byte {
	id := req.RequestID
	if p, ok := req.Params.(LogsUnsubscribeParams); ok {
		if c.logStream != nil && c.logStream.id == p.SubscriptionID {
			c.logStream = nil
		}
		return fixedFrame(Result{RequestID: id, Value: Empty{}})
	}

	// Remember only accepted subscriptions. A retry may recover H but must
	// never reactivate an ID after its unsubscribe or terminal error.
	key := signature(req)
	if r, ok := c.requests[id]; ok {
		if r.signature != key {
			return errorReply(id, "request_id_conflict")
		}
		return r.reply
	}
	if c.logStream != nil {
		return errorReply(id, "request_id_conflict")
	}
	if len(c.requests) == maxWriteIDs {
		return errorReply(id, "idempotency_full")
	}
	view, err := c.server.logs.LogsLive(0)
	if err != nil || view.Head < 0 {
		return errorReply(id, "diagnostics_unavailable")
	}
	if view.Changed != nil {
		c.logStream = &logsStream{
			id: id, filter: req.Params.(LogsSubscribeParams).LogsFilter, cursor: view.Head, changed: view.Changed,
		}
	}
	reply := fixedFrame(Result{RequestID: id, Value: LogsSubscribeResult{LogsSubscription{id, view.Head}}})
	c.requests[id] = localReceipt{signature: key, reply: reply}
	return reply
}

// nextLog consumes at most one physical record per writer iteration. Only
// the current frame can be in flight when a control reply becomes ready.
func (c *serverConn) nextLog() []byte {
	s := c.logStream
	next := s.cursor
	if next < math.MaxInt64 {
		next++
	}
	view, err := c.server.logs.LogsLive(next)
	if err != nil || view.Head < s.cursor || view.Floor > view.Head {
		c.logStream = nil
		return errorReply(s.id, "diagnostics_unavailable")
	}
	if s.cursor < view.Floor {
		s.cursor = view.Floor
		return fixedFrame(LogGap{SubscriptionID: s.id, LogGapRange: LogGapRange{
			Code: "slow_consumer", FromSeq: next, ToSeq: view.Floor,
		}})
	}
	// At the head, wait on the signal captured with this exact record.
	if next >= view.Head {
		s.changed = view.Changed
		if s.changed == nil {
			c.logStream = nil // clean shutdown
		}
	}
	if s.cursor == view.Head {
		return nil
	}
	if view.Entry.Seq != next {
		c.logStream = nil
		return errorReply(s.id, "diagnostics_unavailable")
	}
	s.cursor = next
	if !s.filter.Matches(view.Entry) {
		return nil
	}
	raw, err := EncodeFrame(LogEntry{SubscriptionID: s.id, Entry: view.Entry})
	if err != nil {
		c.logStream = nil
		return errorReply(s.id, "diagnostics_unavailable")
	}
	return raw
}
