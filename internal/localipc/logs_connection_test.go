package localipc

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
)

type logsTestHost struct {
	fakeHost
	query func(context.Context, string, LogsQueryParams) (LogsQueryResult, error)
	live  func(diagnostics.Sequence) (diagnostics.LiveView, error)
}

func (h *logsTestHost) LogsQuery(ctx context.Context, id string, p LogsQueryParams) (LogsQueryResult, error) {
	h.calls.Add(1)
	return h.query(ctx, id, p)
}

func (h *logsTestHost) LogsLive(seq diagnostics.Sequence) (diagnostics.LiveView, error) {
	h.calls.Add(1)
	return h.live(seq)
}

func logsHello() Hello {
	return Hello{Major: 1, Minor: 7, Capabilities: []string{DiagnosticsLogs}}
}

func logsClient(t *testing.T, peer net.Conn) *Client {
	t.Helper()
	c, err := NewClient(peer, logsHello())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func mustLogsBoundary(t *testing.T, c *Client, id string, head diagnostics.Sequence) {
	t.Helper()
	if got := mustClientRead(t, c); got != (Result{id, LogsSubscribeResult{LogsSubscription{id, head}}}) {
		t.Fatalf("expected subscription %q at %d, got %#v", id, head, got)
	}
}

func mustLogEntry(t *testing.T, c *Client, id string, seq diagnostics.Sequence) {
	t.Helper()
	f := mustClientRead(t, c)
	if e, ok := f.(LogEntry); !ok || e.SubscriptionID != id || e.Entry.Seq != seq {
		t.Fatalf("expected log entry %s/%d, got %#v", id, seq, f)
	}
}

func TestLogsConnectionGates(t *testing.T) {
	if s, err := NewServer(testInstance, []string{DiagnosticsLogs}, &fakeHost{}); err == nil || s != nil {
		t.Fatal("advertised logs without a host")
	}
	tree := []string{"tree"}
	all := []string{"tree", DiagnosticsLogs}
	for _, tc := range []struct {
		name                string
		minor               uint32
		server, offer, want []string
		code                string
	}{
		{"old minor", 6, all, all, tree, "unsupported_command"},
		{"old client", 7, all, tree, tree, "unsupported_command"},
		{"old server", 7, tree, all, tree, "unsupported_command"},
		{"mixed", 7, all, all, all, "diagnostics_connection_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &logsTestHost{}
			s := testServer(t, h, tc.server...)
			peer, _ := startPeer(t, s, nil)
			wire := &byteCountingConn{Conn: peer}
			c, err := NewClient(wire, Hello{Major: 1, Minor: tc.minor, Capabilities: tc.offer})
			if err != nil {
				t.Fatal(err)
			}
			if ack := c.Negotiated(); ack.Minor != tc.minor || !slices.Equal(ack.Capabilities, sortedCapabilities(tc.want)) {
				t.Fatalf("negotiated %+v", ack)
			}
			before := wire.written
			for _, method := range []string{LogsQuery, LogsSubscribe, LogsUnsubscribe} {
				if err := c.Send("a", method, nil); err != (Error{RequestID: "a", Code: tc.code}) || wire.written != before {
					t.Fatalf("client gate for %s: %v, wrote %d bytes", method, err, wire.written-before)
				}
				for _, raw := range []string{"", "null", `{"level":"info","level":"warn"}`} {
					writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, raw)))
					mustError(t, readPeer(t, peer), "a", "instance_changed")
					writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, raw)))
					mustError(t, readPeer(t, peer), "a", tc.code)
				}
			}
			if h.calls.Load() != 0 || len(s.writes) != 0 {
				t.Fatal("rejected logs request reached the host or write receipts")
			}
			sendClient(t, c, "a", methodStatus, RunParams{testTree, "run"})
			if got := mustClientRead(t, c); got != (Result{"a", StatusResult{"running"}}) {
				t.Fatalf("ordinary commands lost: %#v", got)
			}
		})
	}
}

func TestLogsDedicatedGatesBeforeParams(t *testing.T) {
	for _, tc := range []struct {
		instance, method, params, code string
	}{
		{otherTree, methodPing, `{"extra":1}`, "instance_changed"},
		{otherTree, methodCancelRun, `null`, "instance_changed"},
		{testInstance, methodStatus, `{}`, "unsupported_command"},
		{testInstance, methodStartTurn, `{"timeout_ms":0}`, "unsupported_command"},
		{testInstance, methodSubscribe, `[]`, "unsupported_command"},
		{testInstance, methodApproval, "", "unsupported_command"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			l := diagnostics.NewMemoryLog()
			defer l.Close(t.Context())
			h := &logsTestHost{live: l.ReadLive}
			s := testServer(t, h, "tree", DiagnosticsLogs)
			peer, _ := startPeer(t, s, nil)
			c := logsClient(t, peer)
			sendClient(t, c, "s", LogsSubscribe, LogsSubscribeParams{})
			mustLogsBoundary(t, c, "s", 0)
			before := h.calls.Load()

			writePeer(t, peer, framedPayload(logsRequestPayload(tc.instance, tc.method, tc.params)))
			mustError(t, mustClientRead(t, c), "a", tc.code)
			mustPing(t, c)
			if h.calls.Load() != before || len(s.writes) != 0 {
				t.Fatal("rejected command reached the host or registered a write")
			}
			if !l.TryRecord(diagnostics.Info, diagnostics.CoreStart, diagnostics.OK, diagnostics.Fields{}) {
				t.Fatal("refused log entry")
			}
			mustLogEntry(t, c, "s", 1)
		})
	}
}

func TestLogsDedicatedPingRequiresEmptyObject(t *testing.T) {
	h := &logsTestHost{}
	s := testServer(t, h, DiagnosticsLogs)
	for _, raw := range []string{"", "null", `[]`, `{"extra":1}`} {
		peer, done := startPeer(t, s, nil)
		c := logsClient(t, peer)
		mustPing(t, c)
		writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, methodPing, raw)))
		mustError(t, readPeer(t, peer), "", "protocol_error")
		if err := awaitValue(t, done); err != (Error{Code: "protocol_error"}) {
			t.Fatalf("invalid ping %q: %v", raw, err)
		}
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("ping reached the host or registered a write")
	}
}

func TestLogsOnlyDedicatedConnectionsDeferAllParams(t *testing.T) {
	h := &logsTestHost{}
	s := testServer(t, h, "tree", DiagnosticsLogs)
	for _, caps := range [][]string{{"tree"}, {"tree", DiagnosticsLogs}} {
		peer, done := startPeer(t, s, nil)
		if _, err := NewClient(peer, Hello{Major: 1, Minor: 7, Capabilities: caps}); err != nil {
			t.Fatal(err)
		}
		writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, methodPing, `{"extra":1}`)))
		mustPeerClosed(t, peer)
		if err := awaitValue(t, done); err == nil {
			t.Fatalf("accepted invalid ping with capabilities %v", caps)
		}
	}
}

func TestLogsDedicatedCommandsAndStrictParams(t *testing.T) {
	h := &logsTestHost{}
	s := testServer(t, h, "tree", DiagnosticsLogs)
	for _, method := range []string{LogsQuery, LogsSubscribe, LogsUnsubscribe} {
		peer, done := startPeer(t, s, nil)
		wire := &byteCountingConn{Conn: peer}
		c := logsClient(t, wire)
		mustPing(t, c)
		before := wire.written
		for _, r := range []Request{
			{testInstance, "a", methodStatus, RunParams{testTree, "run"}},
			{testInstance, "a", methodStartTurn, StartTurnParams{Workspace: ".", Input: "task"}},
			{testInstance, "a", methodSubscribe, SubscribeParams{testTree, 0}},
		} {
			if err := c.Send("a", r.Method, r.Params); err != (Error{RequestID: "a", Code: "unsupported_command"}) || wire.written != before {
				t.Fatalf("client sent %s on the logs connection: %v", r.Method, err)
			}
			writePeer(t, peer, mustEncode(t, r))
			mustError(t, readPeer(t, peer), "a", "unsupported_command")
		}
		writePeer(t, peer, framedPayload(logsRequestPayload(otherTree, method, "null")))
		mustError(t, readPeer(t, peer), "a", "instance_changed")
		writePeer(t, peer, framedPayload(logsRequestPayload(testInstance, method, "null")))
		mustError(t, readPeer(t, peer), "", "protocol_error")
		if err := awaitValue(t, done); err != (Error{Code: "protocol_error"}) {
			t.Fatalf("invalid %s: %v", method, err)
		}
	}
	if h.calls.Load() != 0 || len(s.writes) != 0 {
		t.Fatal("rejected command reached the host or registered a write")
	}
}

func TestLogsQueryPrivacyAndNoReplay(t *testing.T) {
	id := strings.Repeat("a", maxRequestID)
	p := LogsQueryParams{LogsFilter: LogsFilter{Level: diagnostics.Info}, HeadSeq: new(diagnostics.Sequence(41))}
	entry := logsTestEntry(t)
	h := &logsTestHost{query: func(_ context.Context, got string, params LogsQueryParams) (LogsQueryResult, error) {
		switch got {
		case id:
			want := p
			want.Limit = 64
			if !reflect.DeepEqual(params, want) {
				t.Errorf("host params = %+v", params)
			}
			return LogsQueryResult{LogsPage{HeadSeq: 41, Entries: []diagnostics.Entry{entry}}}, nil
		case "ahead":
			return LogsQueryResult{}, testRulesDetail{CommandError("cursor_ahead"), "SECRET"}
		case "other":
			return LogsQueryResult{}, CommandError("secret_sentinel")
		default:
			return LogsQueryResult{}, errors.New("SECRET")
		}
	}}
	s := testServer(t, h, DiagnosticsLogs)
	peer, _ := startPeer(t, s, nil)
	c := logsClient(t, peer)
	for range 2 {
		sendClient(t, c, id, LogsQuery, p)
		want := Result{id, LogsQueryResult{LogsPage{HeadSeq: 41, Entries: []diagnostics.Entry{entry}}}}
		if got := mustClientRead(t, c); !reflect.DeepEqual(got, want) {
			t.Fatalf("query got %#v", got)
		}
	}
	for request, code := range map[string]string{"ahead": "cursor_ahead", "other": "diagnostics_unavailable", "raw": "diagnostics_unavailable"} {
		sendClient(t, c, request, LogsQuery, LogsQueryParams{})
		if e := mustError(t, mustClientRead(t, c), request, code); e.Detail != "" {
			t.Fatalf("leaked diagnostic: %#v", e)
		}
	}
	if h.calls.Load() != 5 || len(s.writes) != 0 {
		t.Fatal("logs query reused or registered a write receipt")
	}
}

func recordLogs(t *testing.T, l *diagnostics.Log, n int, level diagnostics.Level, op diagnostics.Operation, tree string) {
	t.Helper()
	for i := range n {
		if !l.TryRecord(level, op, diagnostics.OK, diagnostics.Fields{TreeID: tree}) {
			t.Fatalf("refused record %d", i)
		}
		if i%128 == 127 {
			synctest.Wait()
		}
	}
	synctest.Wait()
}

func TestLogsAtomicBoundaryFilterAndRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := diagnostics.NewMemoryLog()
		defer l.Close(t.Context())
		recordLogs(t, l, 1, diagnostics.Warn, diagnostics.TurnStart, testTree)
		p := LogsSubscribeParams{LogsFilter{Level: diagnostics.Warn, Component: "core", TreeID: testTree}}
		h := &logsTestHost{live: l.ReadLive, query: func(_ context.Context, _ string, q LogsQueryParams) (LogsQueryResult, error) {
			if q.HeadSeq == nil || *q.HeadSeq != 1 || q.LogsFilter != p.LogsFilter {
				return LogsQueryResult{}, errors.New("wrong boundary or filter")
			}
			v, err := l.ReadLive(1)
			return LogsQueryResult{LogsPage{HeadSeq: 1, Entries: []diagnostics.Entry{v.Entry}}}, err
		}}
		s := testServer(t, h, DiagnosticsLogs)
		peer, gate, _ := gatePeer(t, s, 2)
		c := logsClient(t, peer)
		sendClient(t, c, "s", LogsSubscribe, p)
		awaitValue(t, gate.entered)
		recordLogs(t, l, 1, diagnostics.Info, diagnostics.TurnStart, testTree)
		recordLogs(t, l, 1, diagnostics.Warn, diagnostics.WorktreeGit, testTree)
		recordLogs(t, l, 1, diagnostics.Warn, diagnostics.TurnStart, otherTree)
		recordLogs(t, l, 1, diagnostics.Warn, diagnostics.TurnFinish, testTree)
		if h.calls.Load() != 1 {
			t.Fatal("read ahead of the subscription receipt")
		}
		close(gate.release)
		mustLogsBoundary(t, c, "s", 1)
		synctest.Wait() // The first matching live record is already in flight.
		sendClient(t, c, "q", LogsQuery, LogsQueryParams{LogsFilter: p.LogsFilter, HeadSeq: new(diagnostics.Sequence(1))})
		mustLogEntry(t, c, "s", 5)
		page := mustClientRead(t, c).(Result).Value.(LogsQueryResult).LogsPage
		if page.HeadSeq != 1 || len(page.Entries) != 1 || page.Entries[0].Seq != 1 {
			t.Fatalf("history crossed the subscription boundary: %+v", page)
		}
		sendClient(t, c, "s", LogsSubscribe, p)
		mustLogsBoundary(t, c, "s", 1)
		sendClient(t, c, "s", LogsSubscribe, LogsSubscribeParams{})
		mustError(t, mustClientRead(t, c), "s", "request_id_conflict")
		sendClient(t, c, "new", LogsSubscribe, p)
		mustError(t, mustClientRead(t, c), "new", "request_id_conflict")

		unsub := func(client *Client, target string) {
			t.Helper()
			id := "remove-" + target
			sendClient(t, client, id, LogsUnsubscribe, LogsUnsubscribeParams{target})
			if got := mustClientRead(t, client); got != (Result{id, Empty{}}) {
				t.Fatalf("unsubscribe %s: %#v", target, got)
			}
		}
		other, _ := startPeer(t, s, nil)
		unsub(logsClient(t, other), "s")
		unsub(c, "unrelated")
		recordLogs(t, l, 1, diagnostics.Warn, diagnostics.TurnFinish, testTree)
		mustLogEntry(t, c, "s", 6)
		unsub(c, "s")
		unsub(c, "s")
		sendClient(t, c, "s", LogsSubscribe, p)
		mustLogsBoundary(t, c, "s", 1)
		recordLogs(t, l, 1, diagnostics.Warn, diagnostics.TurnStart, testTree)
		mustPing(t, c)
		sendClient(t, c, "new", LogsSubscribe, LogsSubscribeParams{})
		mustLogsBoundary(t, c, "new", 7)
		recordLogs(t, l, 1, diagnostics.Info, diagnostics.CoreStop, "")
		mustLogEntry(t, c, "new", 8)
		if len(s.writes) != 0 {
			t.Fatal("logs subscription added a global write receipt")
		}
	})
}

func TestLogsSlowConsumerAndControlPriority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := diagnostics.NewMemoryLog()
		defer l.Close(t.Context())
		h := &logsTestHost{live: l.ReadLive, query: func(context.Context, string, LogsQueryParams) (LogsQueryResult, error) {
			return LogsQueryResult{LogsPage{HeadSeq: 1064, FloorSeq: 40}}, nil
		}}
		s := testServer(t, h, DiagnosticsLogs, "tree")
		seedAt(t, s, 0)
		mainPeer, _ := startPeer(t, s, nil)
		main := connectClient(t, mainPeer)
		cursor := subscribeClient(t, main, "s", testTree, 0)
		mustSubscribeResult(t, main, cursor, "replay", 0)

		peer, _ := startPeer(t, s, nil)
		c := logsClient(t, peer)
		sendClient(t, c, "s", LogsSubscribe, LogsSubscribeParams{})
		synctest.Wait() // The acknowledgement is blocked in net.Pipe.Write.
		recordLogs(t, l, 1064, diagnostics.Info, diagnostics.TreeCommit, testTree)
		publishAt(t, s, 1)
		mustEvent(t, main, cursor, 1)
		mustLogsBoundary(t, c, "s", 0)
		if got := mustClientRead(t, c); got != (LogGap{"s", LogGapRange{"slow_consumer", 1, 40}}) {
			t.Fatalf("expected gap before retained entries, got %#v", got)
		}
		mustLogEntry(t, c, "s", 41)
		synctest.Wait() // Only 42 is in flight. Controls must precede 43.
		sendClient(t, c, "q", LogsQuery, LogsQueryParams{})
		synctest.Wait()
		sendClient(t, c, "u", LogsUnsubscribe, LogsUnsubscribeParams{"s"})
		synctest.Wait()
		mustLogEntry(t, c, "s", 42)
		want := Result{"q", LogsQueryResult{LogsPage{HeadSeq: 1064, FloorSeq: 40, Entries: []diagnostics.Entry{}}}}
		if got := mustClientRead(t, c); !reflect.DeepEqual(got, want) {
			t.Fatalf("query behind live backlog: %#v", got)
		}
		if got := mustClientRead(t, c); got != (Result{"u", Empty{}}) {
			t.Fatalf("unsubscribe behind live backlog: %#v", got)
		}
		recordLogs(t, l, 2, diagnostics.Info, diagnostics.CoreStop, "")
		mustPing(t, c)
		publishAt(t, s, 2)
		mustEvent(t, main, cursor, 2)
	})
}

func TestLogsFailureTerminatesOnlySubscription(t *testing.T) {
	changed := make(chan struct{})
	h := &logsTestHost{live: func(diagnostics.Sequence) (diagnostics.LiveView, error) {
		select {
		case <-changed:
			return diagnostics.LiveView{}, errors.New("SECRET")
		default:
			return diagnostics.LiveView{Head: 9, Changed: changed}, nil
		}
	}}
	s := testServer(t, h, DiagnosticsLogs)
	peer, _ := startPeer(t, s, nil)
	c := logsClient(t, peer)
	sendClient(t, c, "s", LogsSubscribe, LogsSubscribeParams{})
	mustLogsBoundary(t, c, "s", 9)
	close(changed)
	mustError(t, mustClientRead(t, c), "s", "diagnostics_unavailable")
	mustPing(t, c)
	sendClient(t, c, "other", LogsSubscribe, LogsSubscribeParams{})
	mustError(t, mustClientRead(t, c), "other", "diagnostics_unavailable")
	mustPing(t, c)
}

func TestLogsDisconnectCancelsPendingRead(t *testing.T) {
	changed, started, cancelled := make(chan struct{}), make(chan struct{}), make(chan struct{})
	h := &logsTestHost{
		live: func(diagnostics.Sequence) (diagnostics.LiveView, error) {
			return diagnostics.LiveView{Changed: changed}, nil
		},
		query: func(ctx context.Context, _ string, _ LogsQueryParams) (LogsQueryResult, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return LogsQueryResult{}, ctx.Err()
		},
	}
	s := testServer(t, h, DiagnosticsLogs)
	peer, done := startPeer(t, s, nil)
	c := logsClient(t, peer)
	sendClient(t, c, "s", LogsSubscribe, LogsSubscribeParams{})
	mustLogsBoundary(t, c, "s", 0)
	sendClient(t, c, "q", LogsQuery, LogsQueryParams{})
	awaitValue(t, started)
	mustPing(t, c)
	_ = c.Close()
	_ = awaitValue(t, done)
	awaitValue(t, cancelled)
	close(changed)
	if h.calls.Load() != 2 || len(s.writes) != 0 {
		t.Fatal("unexpected work on disconnected logs connection")
	}
}

func TestLogsWriteTimeoutIsolated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := diagnostics.NewMemoryLog()
		defer l.Close(t.Context())
		s := testServer(t, &logsTestHost{live: l.ReadLive}, DiagnosticsLogs)
		healthy, _ := startPeer(t, s, nil)
		main := connectClient(t, healthy)
		peer, done := startPeer(t, s, nil)
		c := logsClient(t, peer)
		sendClient(t, c, "s", LogsSubscribe, LogsSubscribeParams{})
		mustLogsBoundary(t, c, "s", 0)
		recordLogs(t, l, 1, diagnostics.Info, diagnostics.CoreStart, "")
		mustPing(t, main)
		time.Sleep(frameTimeout + time.Millisecond)
		if err := awaitValue(t, done); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("blocked log write: %v", err)
		}
		mustPeerClosed(t, peer)
		mustPing(t, main)
		retry, _ := startPeer(t, s, nil)
		c = logsClient(t, retry)
		sendClient(t, c, "s", LogsSubscribe, LogsSubscribeParams{})
		mustLogsBoundary(t, c, "s", 1)
	})
}

func readInjectedFrame(t *testing.T, peer net.Conn, client *Client, raw []byte) (Frame, error) {
	t.Helper()
	written := make(chan error, 1)
	go func() { written <- writeBytes(peer, raw) }()
	frame, err := clientRead(t, client)
	if err := awaitValue(t, written); err != nil {
		t.Fatal(err)
	}
	return frame, err
}

func TestLogsClientRejectsCrossConnectionFrames(t *testing.T) {
	hello := logsHello()
	hello.Capabilities = append(hello.Capabilities, "tree")
	push := []Frame{
		LogEntry{"s", logsTestEntry(t)}, LogGap{"s", LogGapRange{"slow_consumer", 1, 2}},
		Result{"s", LogsSubscribeResult{LogsSubscription{"s", 1}}}, Result{"q", LogsQueryResult{}},
	}
	for _, tc := range []struct {
		minor  uint32
		caps   []string
		frames []Frame
	}{
		{7, []string{"tree"}, push},
		{7, hello.Capabilities, push},
		{6, []string{DiagnosticsLogs}, push}, // Faulty reply from a low-minor peer.
		{7, []string{DiagnosticsLogs}, []Frame{
			Event{"s", eventAt(1)}, Snapshot{"s", viewAt(1)}, Result{"s", StatusResult{"running"}},
			Error{RequestID: "s", Code: "cursor_ahead", Detail: "SECRET"},
		}},
	} {
		for _, f := range tc.frames {
			ack := HelloAck{1, tc.minor, tc.caps, testInstance}
			peer, c, err := handshakeWithTestPeer(t, hello, mustEncode(t, ack))
			if err != nil {
				t.Fatal(err)
			}
			if tc.minor == 6 {
				if slices.Contains(c.Negotiated().Capabilities, DiagnosticsLogs) {
					t.Fatal("low minor exposed diagnostics_logs")
				}
				if err := c.Send("s", LogsSubscribe, LogsSubscribeParams{}); err != (Error{RequestID: "s", Code: "unsupported_command"}) {
					t.Fatalf("low minor allowed subscription: %v", err)
				}
			}
			if got, err := readInjectedFrame(t, peer, c, mustEncode(t, f)); got != nil || err != (Error{Code: "protocol_error"}) {
				t.Fatalf("%+v allowed %T: %#v, %v", ack, f, got, err)
			}
			mustPeerClosed(t, peer)
		}
	}
}

func TestLogsSharedFrameLimits(t *testing.T) {
	padded := func(f Frame, size int) []byte {
		raw := mustEncode(t, f)
		return framedPayload(append(raw[frameHeaderSize:], bytes.Repeat([]byte(" "), size-len(raw))...))
	}
	s := testServer(t, &logsTestHost{}, DiagnosticsLogs)
	ping := Request{testInstance, "p", methodPing, Empty{}}
	for _, tc := range []struct {
		hello Hello
		limit int
	}{
		{logsHello(), 1 << 20},
		{testHello(), (1 << 20) + 4},
	} {
		peer, done := startPeer(t, s, nil)
		writePeer(t, peer, mustEncode(t, tc.hello))
		ack := readPeer(t, peer).(HelloAck)
		writePeer(t, peer, padded(ping, tc.limit))
		if got := readPeer(t, peer); got != (Result{"p", Empty{}}) {
			t.Fatalf("ping at limit: %#v", got)
		}
		if tc.hello.Minor == 7 {
			writePeer(t, peer, padded(ping, tc.limit+1))
			if err := awaitValue(t, done); !errors.Is(err, ErrFrameSize) {
				t.Fatalf("accepted oversized logs ping: %v", err)
			}
		}
		for _, f := range []Frame{Result{"u", Empty{}}, Error{RequestID: "q", Code: "cursor_ahead"}} {
			peer, c, err := handshakeWithTestPeer(t, tc.hello, mustEncode(t, ack))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := readInjectedFrame(t, peer, c, padded(f, tc.limit)); err != nil || got != f {
				t.Fatalf("shared frame at limit: %#v, %v", got, err)
			}
			if tc.hello.Minor == 7 {
				if got, err := readInjectedFrame(t, peer, c, padded(f, tc.limit+1)); got != nil || !errors.Is(err, ErrFrameSize) {
					t.Fatalf("oversized shared frame: %#v, %v", got, err)
				}
				mustPeerClosed(t, peer)
			}
		}
	}
}
