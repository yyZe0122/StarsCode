package coreclient

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// LogCursor belongs to one configuration root, storage mode and filter.
// Set Ephemeral on the initial cursor for an in-memory Core.
type LogCursor struct {
	InstanceID string
	Seq        diagnostics.Sequence
	Ephemeral  bool
}

// LogItem carries either an entry or an inclusive gap. Save Cursor only
// after applying the item. For a gap it points to the last missing sequence.
type LogItem struct {
	Cursor LogCursor
	Entry  diagnostics.Entry
	Gap    *localipc.LogGapRange
}

type logStream struct {
	id      string
	filter  localipc.LogsFilter
	head    diagnostics.Sequence
	scan    diagnostics.Sequence // physical history cursor, independent of delivery
	live    diagnostics.Sequence // last accepted push, initially head
	page    localipc.LogsPage
	pending []localipc.Frame
	cursor  LogCursor
}

func (s *logStream) follows(id string, first diagnostics.Sequence) bool {
	return id == s.id && first > s.live && (first-s.live == 1 || s.filter != (localipc.LogsFilter{}))
}

// Subscribe confirms the live boundary. Next fetches history through that
// boundary before delivering pushes. After disconnect, explicitly OpenLogs
// and Subscribe again with the last applied cursor and the same filter.
func (l *Logs) Subscribe(ctx context.Context, filter localipc.LogsFilter, after LogCursor) (localipc.LogsSubscription, error) {
	if l.stream != nil {
		return localipc.LogsSubscription{}, localipc.Error{Code: "request_id_conflict"}
	}
	instance := l.wire.Negotiated().InstanceID
	if after.Ephemeral && after.InstanceID != instance {
		after.Seq = 0
	}
	after.InstanceID = instance
	if after.Seq < 0 {
		return localipc.LogsSubscription{}, localipc.Error{Code: "protocol_error"}
	}
	result, err := logsRequest[localipc.LogsSubscribeResult](ctx, l, localipc.LogsSubscribe, localipc.LogsSubscribeParams{LogsFilter: filter})
	if err != nil {
		return localipc.LogsSubscription{}, err
	}
	sub := result.LogsSubscription
	if after.Seq > sub.HeadSeq {
		return localipc.LogsSubscription{}, l.fail(localipc.Error{Code: "cursor_ahead"})
	}
	l.stream = &logStream{
		id: sub.SubscriptionID, filter: filter, head: sub.HeadSeq, scan: after.Seq, live: sub.HeadSeq, cursor: after,
	}
	return sub, nil
}

// Next waits for one item in sequence order. A filtered jump alone has no
// gap. Only cursor_expired (history) and slow_consumer (live) report loss.
func (l *Logs) Next(ctx context.Context) (LogItem, error) {
	if err := ctx.Err(); err != nil {
		return LogItem{}, err
	}
	if err := context.Cause(l.ctx); err != nil {
		return LogItem{}, logsError(err)
	}
	s := l.stream
	if s == nil {
		return LogItem{}, localipc.Error{Code: "protocol_error"}
	}
	for s.page.Gap == nil && len(s.page.Entries) == 0 && s.scan < s.head {
		page, err := l.Query(ctx, localipc.LogsQueryParams{
			LogsFilter: s.filter, HeadSeq: &s.head, AfterSeq: &s.scan,
		})
		if err != nil {
			return LogItem{}, err
		}
		s.page = page
		s.scan = s.head
		if page.HasMore {
			s.scan = *page.NextAfterSeq
		}
	}
	item := LogItem{Cursor: s.cursor}
	switch {
	case s.page.Gap != nil:
		item.Gap, s.page.Gap = s.page.Gap, nil
	case len(s.page.Entries) != 0:
		item.Entry, s.page.Entries = s.page.Entries[0], s.page.Entries[1:]
	default:
		var frame localipc.Frame
		if len(s.pending) > 0 {
			frame = s.pending[0]
			s.pending[0] = nil
			s.pending = s.pending[1:]
		} else {
			stop := context.AfterFunc(ctx, func() { l.cancel(ctx.Err()) })
			defer stop()
			var err error
			frame, err = l.read("")
			if err != nil {
				return LogItem{}, err
			}
		}
		switch f := frame.(type) {
		case localipc.LogEntry:
			item.Entry = f.Entry
		case localipc.LogGap:
			item.Gap = &f.LogGapRange
		}
	}
	item.Cursor.Seq = item.Entry.Seq
	if item.Gap != nil {
		item.Cursor.Seq = item.Gap.ToSeq
	}
	return item, nil
}

// Unsubscribe drops unread items and waits for confirmation. A new
// subscription on this connection will receive a fresh ID.
func (l *Logs) Unsubscribe(ctx context.Context) error {
	if l.stream == nil {
		return nil
	}
	_, err := logsRequest[localipc.Empty](ctx, l, localipc.LogsUnsubscribe, localipc.LogsUnsubscribeParams{SubscriptionID: l.stream.id})
	if err == nil {
		l.stream = nil
	}
	return err
}
