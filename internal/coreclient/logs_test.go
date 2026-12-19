package coreclient_test

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func dialLogs(t *testing.T, ctx context.Context, main *coreclient.Client) (net.Conn, <-chan outcome[*coreclient.Logs]) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	done := async(func() (*coreclient.Logs, error) {
		return main.OpenLogs(ctx, func(context.Context) (net.Conn, error) { return conn, nil })
	})
	want := localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupDiagnostics}}
	if hello := readFrame(t, peer); !reflect.DeepEqual(hello, want) {
		t.Fatalf("logs hello = %+v", hello)
	}
	return peer, done
}

type logsPeer struct {
	*coreclient.Logs
	peer     net.Conn
	instance string
}

func openLogsPeer(t *testing.T, ctx context.Context, main *coreclient.Client) logsPeer {
	t.Helper()
	peer, done := dialLogs(t, ctx, main)
	id := main.Negotiated().InstanceID
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupDiagnostics}, InstanceID: id})
	result := wait(t, ctx, done)
	if result.err != nil {
		t.Fatal(result.err)
	}
	t.Cleanup(func() { _ = result.value.Close() })
	return logsPeer{result.value, peer, id}
}

func (p logsPeer) request(t *testing.T, method string, params any) string {
	t.Helper()
	frame := readFrame(t, p.peer)
	req, ok := frame.(localipc.Request)
	if !ok || req.InstanceID != p.instance || req.Method != method || !reflect.DeepEqual(req.Params, params) {
		t.Fatalf("got %#v, want %s %+v on %s", frame, method, params, p.instance)
	}
	return req.RequestID
}

func (p logsPeer) subscribe(t *testing.T, ctx context.Context, filter localipc.LogsFilter, after coreclient.LogCursor, head diagnostics.Sequence) string {
	t.Helper()
	done := async(func() (localipc.LogsSubscription, error) { return p.Subscribe(ctx, filter, after) })
	id := p.request(t, localipc.LogsSubscribe, localipc.LogsSubscribeParams{LogsFilter: filter})
	sub := localipc.LogsSubscription{SubscriptionID: id, HeadSeq: head}
	sendFrame(t, p.peer, localipc.Result{RequestID: id, Value: localipc.LogsSubscribeResult{LogsSubscription: sub}})
	if got := wait(t, ctx, done); got.err != nil || got.value != sub {
		t.Fatalf("subscription = %+v, want %+v", got, sub)
	}
	return id
}

func (p logsPeer) history(t *testing.T, ctx context.Context, filter localipc.LogsFilter, after, head diagnostics.Sequence) (string, <-chan outcome[coreclient.LogItem]) {
	t.Helper()
	done := async(func() (coreclient.LogItem, error) { return p.Next(ctx) })
	id := p.request(t, localipc.LogsQuery, localipc.LogsQueryParams{
		LogsFilter: filter, AfterSeq: &after, HeadSeq: &head, Limit: localipc.LogsDefaultLimit,
	})
	return id, done
}

func logEntry(t *testing.T, seq int64, generation string) diagnostics.Entry {
	t.Helper()
	r, err := diagnostics.NewRecord(diagnostics.Warn, diagnostics.TreeCommit, diagnostics.OK, diagnostics.Fields{TreeID: treeA, InstanceID: generation})
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Entry(seq, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestOpenLogsRequiresSameCoreAndDedicatedGrant(t *testing.T) {
	ctx := testContext(t)
	main, primary := openPeer(t, ctx)
	for _, tc := range []struct {
		id    string
		minor uint32
		caps  []string
		code  string
	}{
		{instance, 7, nil, "unsupported_command"},
		{nextInstance, 7, []string{localipc.GroupDiagnostics}, "instance_changed"},
	} {
		peer, done := dialLogs(t, ctx, main)
		sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: tc.caps, InstanceID: tc.id})
		got := wait(t, ctx, done)
		if got.value != nil || got.err != (localipc.Error{Code: tc.code}) {
			t.Fatalf("unexpected handshake: %+v", got)
		}
		expectPipeClosed(t, peer)
	}
	_, err := main.OpenLogs(ctx, func(context.Context) (net.Conn, error) {
		return nil, errors.New("SECRET endpoint")
	})
	if err != (localipc.Error{Code: "command_failed"}) {
		t.Fatalf("unsafe dial error: %v", err)
	}
	setup, cancel := context.WithCancel(ctx)
	peer, done := dialLogs(t, setup, main)
	cancel()
	if got := wait(t, ctx, done); got.err != context.Canceled || got.value != nil {
		t.Fatalf("cancelled handshake: %+v", got)
	}
	expectPipeClosed(t, peer)
	statusReceipt(t, ctx, main, primary)
}

func TestLogsHistoryBeforeLiveAndUnsubscribe(t *testing.T) {
	ctx := testContext(t)
	main, primary := openPeer(t, ctx)
	p := openLogsPeer(t, ctx, main)
	filter := localipc.LogsFilter{Level: diagnostics.Warn, Component: "core", TreeID: treeA}
	id := p.subscribe(t, ctx, filter, coreclient.LogCursor{InstanceID: instance, Seq: 39}, 300)
	q, done := p.history(t, ctx, filter, 39, 300)
	sendFrame(t, p.peer, localipc.LogEntry{SubscriptionID: id, Entry: logEntry(t, 302, instance)})
	expired := localipc.LogGapRange{Code: "cursor_expired", FromSeq: 40, ToSeq: 40}
	sendFrame(t, p.peer, localipc.Result{RequestID: q, Value: localipc.LogsQueryResult{LogsPage: localipc.LogsPage{
		HeadSeq: 300, FloorSeq: 40, Gap: &expired, HasMore: true, NextAfterSeq: new(diagnostics.Sequence(296)),
	}}})
	wantGap := func(gap localipc.LogGapRange) coreclient.LogItem {
		return coreclient.LogItem{Cursor: coreclient.LogCursor{InstanceID: instance, Seq: gap.ToSeq}, Gap: &gap}
	}
	wantEntry := func(seq int64) coreclient.LogItem {
		return coreclient.LogItem{Cursor: coreclient.LogCursor{InstanceID: instance, Seq: diagnostics.Sequence(seq)}, Entry: logEntry(t, seq, instance)}
	}
	if got := wait(t, ctx, done); got.err != nil || !reflect.DeepEqual(got.value, wantGap(expired)) {
		t.Fatalf("expired history: %+v", got)
	}
	q, done = p.history(t, ctx, filter, 296, 300)
	slow := localipc.LogGapRange{Code: "slow_consumer", FromSeq: 305, ToSeq: 307}
	sendFrame(t, p.peer, localipc.LogGap{SubscriptionID: id, LogGapRange: slow})
	sendFrame(t, p.peer, localipc.LogEntry{SubscriptionID: id, Entry: logEntry(t, 309, instance)})
	sendFrame(t, p.peer, localipc.Result{RequestID: q, Value: localipc.LogsQueryResult{LogsPage: localipc.LogsPage{
		HeadSeq: 300, FloorSeq: 40, NextAfterSeq: new(diagnostics.Sequence(300)),
		Entries: []diagnostics.Entry{logEntry(t, 297, instance), logEntry(t, 299, instance)},
	}}})
	if got := wait(t, ctx, done); got.err != nil || !reflect.DeepEqual(got.value, wantEntry(297)) {
		t.Fatalf("first retained entry: %+v", got)
	}
	for _, want := range []coreclient.LogItem{wantEntry(299), wantEntry(302), wantGap(slow), wantEntry(309)} {
		if got, err := p.Next(ctx); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, %v, want %+v", got, err, want)
		}
	}

	stop := async(func() (struct{}, error) { return struct{}{}, p.Unsubscribe(ctx) })
	unsub := p.request(t, localipc.LogsUnsubscribe, localipc.LogsUnsubscribeParams{SubscriptionID: id})
	sendFrame(t, p.peer, localipc.LogEntry{SubscriptionID: id, Entry: logEntry(t, 310, instance)})
	sendFrame(t, p.peer, localipc.Result{RequestID: unsub, Value: localipc.Empty{}})
	if err := wait(t, ctx, stop).err; err != nil {
		t.Fatal(err)
	}
	if err := p.Unsubscribe(ctx); err != nil {
		t.Fatal(err)
	}
	fresh := p.subscribe(t, ctx, filter, wantEntry(309).Cursor, 310)
	if fresh == id || fresh == unsub {
		t.Fatal("subscription ID reused")
	}
	q, done = p.history(t, ctx, filter, 309, 310)
	sendFrame(t, p.peer, localipc.Result{RequestID: q, Value: localipc.LogsQueryResult{LogsPage: localipc.LogsPage{
		HeadSeq: 310, Entries: []diagnostics.Entry{logEntry(t, 310, instance)},
	}}})
	if got := wait(t, ctx, done); got.err != nil || !reflect.DeepEqual(got.value, wantEntry(310)) {
		t.Fatalf("missed in-flight entry on resubscribe: %+v", got)
	}
	done = async(func() (coreclient.LogItem, error) { return p.Next(ctx) })
	sendFrame(t, p.peer, localipc.LogEntry{SubscriptionID: fresh, Entry: logEntry(t, 312, instance)})
	if got := wait(t, ctx, done); got.err != nil || !reflect.DeepEqual(got.value, wantEntry(312)) {
		t.Fatalf("retired stream leaked: %+v", got)
	}
	statusReceipt(t, ctx, main, primary)
}

func TestLogsResumeFromAppliedCursorAcrossConnectionsAndGenerations(t *testing.T) {
	ctx := testContext(t)
	main, _ := openPeer(t, ctx)
	filter := localipc.LogsFilter{}
	p := openLogsPeer(t, ctx, main)
	id := p.subscribe(t, ctx, filter, coreclient.LogCursor{}, 0)
	var applied coreclient.LogCursor
	for _, seq := range []int64{1, 2} {
		done := async(func() (coreclient.LogItem, error) { return p.Next(ctx) })
		sendFrame(t, p.peer, localipc.LogEntry{SubscriptionID: id, Entry: logEntry(t, seq, instance)})
		got := wait(t, ctx, done)
		if got.err != nil || got.value.Entry.Seq != diagnostics.Sequence(seq) {
			t.Fatalf("live item: %+v", got)
		}
		if seq == 1 {
			applied = got.value.Cursor // delivery of 2 was never applied
		}
	}
	_ = p.peer.Close()
	if _, err := p.Next(ctx); err != net.ErrClosed {
		t.Fatalf("disconnect: %v", err)
	}
	resume := func(client *coreclient.Client, cursor coreclient.LogCursor, after diagnostics.Sequence, owner string) coreclient.LogCursor {
		t.Helper()
		reopened := openLogsPeer(t, ctx, client)
		defer reopened.Close()
		head := after + 1
		reopened.subscribe(t, ctx, filter, cursor, head)
		q, done := reopened.history(t, ctx, filter, after, head)
		entry := logEntry(t, int64(head), owner)
		sendFrame(t, reopened.peer, localipc.Result{RequestID: q, Value: localipc.LogsQueryResult{LogsPage: localipc.LogsPage{
			HeadSeq: head, Entries: []diagnostics.Entry{entry}, NextAfterSeq: &head,
		}}})
		want := coreclient.LogCursor{InstanceID: reopened.instance, Seq: head, Ephemeral: cursor.Ephemeral}
		got := wait(t, ctx, done)
		if got.err != nil || got.value.Cursor != want || !reflect.DeepEqual(got.value.Entry, entry) {
			t.Fatalf("resume: %+v, want %+v owned by %s", got, want, owner)
		}
		return got.value.Cursor
	}
	persistent := resume(main, applied, 1, instance)
	applied.Ephemeral = true
	ephemeral := resume(main, applied, 1, instance)

	conn, peer := pipePair(t, ctx)
	done := async(func() (*coreclient.Client, error) {
		return main.Reconnect(ctx, func(context.Context) (net.Conn, error) { return conn, nil })
	})
	hello := readFrame(t, peer).(localipc.Hello)
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: hello.Minor, Capabilities: hello.Capabilities, InstanceID: nextInstance})
	next := wait(t, ctx, done)
	if next.err != nil {
		t.Fatal(next.err)
	}
	defer next.value.Close()
	resume(next.value, persistent, 2, instance)
	resume(next.value, ephemeral, 0, nextInstance)
}

func TestLogsQueryKeepsPageMetadataAndOnlySafeErrors(t *testing.T) {
	ctx := testContext(t)
	main, _ := openPeer(t, ctx)
	p := openLogsPeer(t, ctx, main)
	params := localipc.LogsQueryParams{BeforeSeq: new(diagnostics.Sequence(43)), Limit: 2}
	query := func() (localipc.LogsPage, error) { return p.Query(ctx, params) }
	done := async(query)
	id := p.request(t, localipc.LogsQuery, params)
	want := localipc.LogsPage{
		HeadSeq: 60, FloorSeq: 40, Entries: []diagnostics.Entry{logEntry(t, 41, instance), logEntry(t, 42, instance)},
		NextBeforeSeq: new(diagnostics.Sequence(41)), IngressDropped: 5,
		Gap: &localipc.LogGapRange{Code: "cursor_expired", FromSeq: 1, ToSeq: 40},
	}
	sendFrame(t, p.peer, localipc.Result{RequestID: id, Value: localipc.LogsQueryResult{LogsPage: want}})
	if got := wait(t, ctx, done); got.err != nil || !reflect.DeepEqual(got.value, want) {
		t.Fatalf("query page: %+v", got)
	}
	for code, allowed := range map[string]string{"cursor_ahead": "cursor_ahead", "secret_payload": "command_failed"} {
		done = async(query)
		id = p.request(t, localipc.LogsQuery, params)
		sendFrame(t, p.peer, localipc.Error{RequestID: id, Code: code})
		if got := wait(t, ctx, done); got.err != (localipc.Error{Code: allowed}) {
			t.Fatalf("unsafe command error: %v", got.err)
		}
	}
}

func TestLogsBoundedLiveBacklog(t *testing.T) {
	ctx := testContext(t)
	main, primary := openPeer(t, ctx)
	p := openLogsPeer(t, ctx, main)
	filter := localipc.LogsFilter{Level: diagnostics.Warn}
	id := p.subscribe(t, ctx, filter, coreclient.LogCursor{}, 257)
	q, done := p.history(t, ctx, filter, 0, 257)
	for seq := int64(258); seq <= 353; seq++ {
		sendFrame(t, p.peer, localipc.LogEntry{SubscriptionID: id, Entry: logEntry(t, seq, instance)})
	}
	sendFrame(t, p.peer, localipc.Result{RequestID: q, Value: localipc.LogsQueryResult{LogsPage: localipc.LogsPage{
		HeadSeq: 257, HasMore: true, NextAfterSeq: new(diagnostics.Sequence(256)),
	}}})
	// A full queue still admits the receipt and advances past the empty page.
	p.request(t, localipc.LogsQuery, localipc.LogsQueryParams{
		LogsFilter: filter, AfterSeq: new(diagnostics.Sequence(256)), HeadSeq: new(diagnostics.Sequence(257)), Limit: localipc.LogsDefaultLimit,
	})
	sendFrame(t, p.peer, localipc.LogEntry{SubscriptionID: id, Entry: logEntry(t, 354, instance)})
	if got := wait(t, ctx, done); got.err != coreclient.ErrSlowConsumer {
		t.Fatalf("97th frame: %+v", got)
	}
	expectPipeClosed(t, p.peer)
	if _, err := p.Next(ctx); err != coreclient.ErrSlowConsumer {
		t.Fatalf("buffer delivered after overflow: %v", err)
	}
	statusReceipt(t, ctx, main, primary)
}

func TestLogsRequireExplicitGapWithoutFilter(t *testing.T) {
	ctx := testContext(t)
	main, _ := openPeer(t, ctx)
	for _, live := range []bool{false, true} {
		p := openLogsPeer(t, ctx, main)
		id := p.subscribe(t, ctx, localipc.LogsFilter{}, coreclient.LogCursor{}, 2)
		q, done := p.history(t, ctx, localipc.LogsFilter{}, 0, 2)
		if live {
			sendFrame(t, p.peer, localipc.LogEntry{SubscriptionID: id, Entry: logEntry(t, 4, instance)})
		} else {
			sendFrame(t, p.peer, localipc.Result{RequestID: q, Value: localipc.LogsQueryResult{LogsPage: localipc.LogsPage{
				HeadSeq: 2, Entries: []diagnostics.Entry{logEntry(t, 2, instance)},
			}}})
		}
		checkCode(t, wait(t, ctx, done).err, "protocol_error")
		expectPipeClosed(t, p.peer)
	}
}

func TestLogsRejectBrokenResumeOrTerminalFailure(t *testing.T) {
	ctx := testContext(t)
	main, _ := openPeer(t, ctx)
	filter := localipc.LogsFilter{TreeID: treeA}
	for _, tc := range []struct {
		name  string
		frame func(string, string) localipc.Frame
		code  string
	}{
		{"wrong subscription", func(_, _ string) localipc.Frame {
			return localipc.LogEntry{SubscriptionID: "other", Entry: logEntry(t, 11, instance)}
		}, "protocol_error"},
		{"at boundary", func(id, _ string) localipc.Frame {
			return localipc.LogEntry{SubscriptionID: id, Entry: logEntry(t, 10, instance)}
		}, "protocol_error"},
		{"wrong filter", func(id, _ string) localipc.Frame {
			e := logEntry(t, 11, instance)
			e.TreeID = treeB
			return localipc.LogEntry{SubscriptionID: id, Entry: e}
		}, "protocol_error"},
		{"moving head", func(_, q string) localipc.Frame {
			return localipc.Result{RequestID: q, Value: localipc.LogsQueryResult{LogsPage: localipc.LogsPage{HeadSeq: 11}}}
		}, "protocol_error"},
		{"stalled cursor", func(_, q string) localipc.Frame {
			return localipc.Result{RequestID: q, Value: localipc.LogsQueryResult{LogsPage: localipc.LogsPage{
				HeadSeq: 10, HasMore: true, NextAfterSeq: new(diagnostics.Sequence(4)),
			}}}
		}, "protocol_error"},
		{"terminal while querying", func(id, _ string) localipc.Frame {
			return localipc.Error{RequestID: id, Code: "diagnostics_unavailable"}
		}, "diagnostics_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := openLogsPeer(t, ctx, main)
			id := p.subscribe(t, ctx, filter, coreclient.LogCursor{InstanceID: instance, Seq: 4}, 10)
			q, done := p.history(t, ctx, filter, 4, 10)
			sendFrame(t, p.peer, tc.frame(id, q))
			if got := wait(t, ctx, done); got.err != (localipc.Error{Code: tc.code}) {
				t.Fatalf("unexpected item or error: %+v", got)
			}
			expectPipeClosed(t, p.peer)
		})
	}
}

func TestLogsCancelOrCloseDoesNotInterruptMain(t *testing.T) {
	ctx := testContext(t)
	main, primary := openPeer(t, ctx)
	sub, id := subscribe(t, ctx, main, primary, treeA)
	sendFrame(t, primary, boundary(id, "replay", 0))
	p := openLogsPeer(t, ctx, main)
	p.subscribe(t, ctx, localipc.LogsFilter{}, coreclient.LogCursor{}, 3)
	readCtx, cancel := context.WithCancel(ctx)
	_, done := p.history(t, readCtx, localipc.LogsFilter{}, 0, 3)
	cancel()
	if got := wait(t, ctx, done); got.err != context.Canceled {
		t.Fatalf("cancelled history: %+v", got)
	}
	expectPipeClosed(t, p.peer)
	p = openLogsPeer(t, ctx, main)
	p.subscribe(t, ctx, localipc.LogsFilter{}, coreclient.LogCursor{}, 0)
	waiting := &waitContext{Context: ctx, waiting: make(chan struct{}, 1)}
	done = async(func() (coreclient.LogItem, error) { return p.Next(waiting) })
	waitForSignal(t, ctx, waiting.waiting)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if got := wait(t, ctx, done); got.err != net.ErrClosed {
		t.Fatalf("closed live reader: %+v", got)
	}
	expectPipeClosed(t, p.peer)
	sendFrame(t, primary, event(id, treeA, 1))
	if applied, err := sub.Next(ctx, nil, noOp); err != nil || !applied || sub.LastApplied() != 1 {
		t.Fatalf("main subscription: %v, %v", applied, err)
	}
	statusReceipt(t, ctx, main, primary)
}
