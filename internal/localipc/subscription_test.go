package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func viewAt(seq int64) TreeView {
	return TreeView{
		TreeID: testTree, Seq: seq,
		TreeState:   []TreeNode{{TaskID: "root", State: "running"}},
		PartialText: []PartialText{{TaskID: "root", Text: fmt.Sprintf("projection-%d", seq)}},
	}
}

func eventAt(seq int64) TreeEvent {
	return TreeEvent{TreeID: testTree, Seq: seq, At: testAt, Type: "delta", Payload: json.RawMessage("null")}
}

func seedAt(t *testing.T, server *Server, seq int64) {
	t.Helper()
	if err := server.Seed(testTree, seq, viewAt(seq)); err != nil {
		t.Fatal(err)
	}
}

func publishAt(t *testing.T, server *Server, seq int64) {
	t.Helper()
	if err := server.Publish(testTree, eventAt(seq), viewAt(seq)); err != nil {
		t.Fatal(err)
	}
}

func subscribeClient(t *testing.T, c *Client, id, treeID string, after int64) *Cursor {
	t.Helper()
	cursor, err := c.Subscribe(id, treeID, after)
	if err != nil {
		t.Fatal(err)
	}
	return cursor
}

func applyFrame(t *testing.T, c *Cursor, frame Frame) {
	t.Helper()
	if err := c.Apply(frame, func(Frame) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func mustSubscribeResult(t *testing.T, client *Client, cursor *Cursor, mode string, head int64) {
	t.Helper()
	reply := mustClientRead(t, client)
	if reply != (Result{RequestID: cursor.id, Value: SubscribeResult{Mode: mode, HeadSeq: head}}) {
		t.Fatalf("subscribe receipt = %#v", reply)
	}
	applyFrame(t, cursor, reply)
}

func mustEvent(t *testing.T, client *Client, cursor *Cursor, seq int64) {
	t.Helper()
	frame := mustClientRead(t, client)
	if event, ok := frame.(Event); !ok || event.Event.Seq != seq {
		t.Fatalf("expected event %d, got %#v", seq, frame)
	}
	applyFrame(t, cursor, frame)
	if err := client.SubscribeApplied(cursor.id, cursor.LastApplied()); err != nil {
		t.Fatal(err)
	}
	if cursor.LastApplied() != seq {
		t.Fatalf("applied cursor = %d, want %d", cursor.LastApplied(), seq)
	}
}

func mustPing(t *testing.T, client *Client) {
	t.Helper()
	sendClient(t, client, "barrier", methodPing, Empty{})
	if got := mustClientRead(t, client); got != (Result{RequestID: "barrier", Value: Empty{}}) {
		t.Fatalf("unexpected frame before ping receipt: %#v", got)
	}
}

type gatedConn struct {
	net.Conn
	gateWrite int
	writes    int
	entered   chan struct{}
	release   chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

func gatePeer(t *testing.T, server *Server, writeNumber int) (net.Conn, *gatedConn, <-chan error) {
	t.Helper()
	gate := &gatedConn{gateWrite: writeNumber, entered: make(chan struct{}),
		release: make(chan struct{}), closed: make(chan struct{})}
	c, done := startPeer(t, server, func(conn net.Conn) net.Conn {
		gate.Conn = conn
		return gate
	})
	return c, gate, done
}

func (c *gatedConn) Write(b []byte) (int, error) {
	c.writes++
	if c.writes == c.gateWrite {
		close(c.entered)
		select {
		case <-c.release:
		case <-c.closed:
			return 0, net.ErrClosed
		}
	}
	return c.Conn.Write(b)
}

func (c *gatedConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return c.Conn.Close()
}

// Publish has finished enqueueing and the gated writer cannot drain the
// queue. Observe its state while holding the same locks as publication.
func mustHaveLiveQueue(t *testing.T, server *Server, id string, frames, bytes int) {
	t.Helper()
	value, _ := server.trees.Load(testTree)
	tree := value.(*tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	for sub := range tree.subscribers {
		if sub.id != id {
			continue
		}
		conn := sub.conn
		conn.mu.Lock()
		defer conn.mu.Unlock()
		stream := conn.subscriptions[id]
		if conn.endErr != nil || len(stream.frames) != frames || stream.bytes != bytes {
			t.Fatalf("live queue = %d frames, %d bytes, closing error %v, want %d frames, %d bytes",
				len(stream.frames), stream.bytes, conn.endErr, frames, bytes)
		}
		return
	}
	t.Fatalf("subscription %q was detached before overflow", id)
}

func TestSubscribeBoundaryIsAtomicWithPublish(t *testing.T) {
	cases := []struct {
		after int64
		mode  string
		live  []int64
	}{
		{6, "snapshot", []int64{11}},
		{7, "replay", []int64{8, 9, 10, 11}},
		{10, "replay", []int64{11}},
		{11, "", nil},
	}
	for _, tc := range cases {
		t.Run(strconv.FormatInt(tc.after, 10), func(t *testing.T) {
			host := &fakeHost{}
			server := testServer(t, host, GroupCore)
			seedAt(t, server, 7)
			for seq := int64(8); seq <= 9; seq++ {
				publishAt(t, server, seq)
			}
			view := viewAt(10)
			if err := server.Publish(testTree, eventAt(10), view); err != nil {
				t.Fatal(err)
			}
			view.PartialText[0].Text = "mutated after publication"

			peer, gate, _ := gatePeer(t, server, 2)
			c := connectClient(t, peer)
			cursor := subscribeClient(t, c, "boundary", testTree, tc.after)
			awaitValue(t, gate.entered)
			published := make(chan error, 1)
			go func() { published <- server.Publish(testTree, eventAt(11), viewAt(11)) }()
			if err := awaitValue(t, published); err != nil {
				t.Fatal(err)
			}
			close(gate.release)

			if tc.after == 11 {
				mustError(t, mustClientRead(t, c), "boundary", "cursor_ahead")
				// Failed subscription receipts remain stable on this connection.
				sendClient(t, c, "boundary", methodSubscribe, SubscribeParams{TreeID: testTree, AfterSeq: 11})
				mustError(t, mustClientRead(t, c), "boundary", "cursor_ahead")
				mustPing(t, c)
				return
			}
			mustSubscribeResult(t, c, cursor, tc.mode, 10)
			if tc.mode == "snapshot" {
				frame := mustClientRead(t, c)
				s, ok := frame.(Snapshot)
				if !ok || s.View.Seq != 10 || len(s.View.PartialText) != 1 || s.View.PartialText[0].Text != "projection-10" {
					t.Fatalf("snapshot boundary drifted: %#v", frame)
				}
				applyFrame(t, cursor, frame)
			}
			var seqs []int64
			for _, seq := range tc.live {
				mustEvent(t, c, cursor, seq)
				seqs = append(seqs, cursor.LastApplied())
			}
			if !slices.Equal(seqs, tc.live) {
				t.Fatalf("applied %v, want %v", seqs, tc.live)
			}
			mustPing(t, c)
			if host.calls.Load() != 0 {
				t.Fatalf("IPC subscription called the host %d times", host.calls.Load())
			}
		})
	}
}

func TestPublicationRejectsInvalidViewsWithoutAdvancing(t *testing.T) {
	server := testServer(t, &fakeHost{}, GroupCore)
	tooBig := viewAt(8)
	tooBig.PartialText[0].Text = strings.Repeat("x", MaxPayloadBytes)
	wrongTree := viewAt(8)
	wrongTree.TreeID = otherTree
	for _, bad := range []struct {
		id   string
		head int64
		view TreeView
	}{
		{"bad", 8, TreeView{TreeID: "bad", Seq: 8}},
		{testTree, -1, viewAt(-1)},
		{testTree, 8, viewAt(7)},
		{testTree, 8, wrongTree},
		{testTree, 8, tooBig},
	} {
		if err := server.Seed(bad.id, bad.head, bad.view); err == nil {
			t.Fatalf("accepted invalid seed tree %q at %d", bad.id, bad.head)
		}
	}
	seedAt(t, server, 7)
	if err := server.Seed(testTree, 8, viewAt(8)); err == nil {
		t.Fatal("second seed replaced the known tree")
	}

	badTime := eventAt(8)
	badTime.At = "2026-12-04T01:02:03+00:00"
	badValue := eventAt(8)
	badValue.Payload = json.RawMessage("true false")
	wrongEventTree := eventAt(8)
	wrongEventTree.TreeID = otherTree
	oversized := eventAt(8)
	oversized.Payload = json.RawMessage(strconv.Quote(strings.Repeat("e", MaxPayloadBytes-10)))
	for _, bad := range []struct {
		event TreeEvent
		view  TreeView
	}{
		{eventAt(0), viewAt(0)},
		{eventAt(6), viewAt(6)},
		{eventAt(9), viewAt(9)},
		{wrongEventTree, viewAt(8)},
		{eventAt(8), wrongTree},
		{eventAt(8), viewAt(9)},
		{eventAt(8), tooBig},
		{badTime, viewAt(8)},
		{badValue, viewAt(8)},
		{oversized, viewAt(8)},
	} {
		if err := server.Publish(testTree, bad.event, bad.view); err == nil {
			t.Fatalf("accepted invalid publication at %d", bad.event.Seq)
		}
	}
	if err := server.Publish(otherTree, wrongEventTree, wrongTree); err == nil {
		t.Fatal("publication created an unknown tree")
	}
	peer, _ := startPeer(t, server, nil)
	c := connectClient(t, peer)
	missing := subscribeClient(t, c, "missing", otherTree, 0)
	mustError(t, mustClientRead(t, c), missing.id, "tree_not_found")
	cursor := subscribeClient(t, c, "unchanged", testTree, 7)
	mustSubscribeResult(t, c, cursor, "replay", 7)
	publishAt(t, server, 8)
	mustEvent(t, c, cursor, 8)

	negative := `{"kind":"request","instance_id":"` + testInstance +
		`","request_id":"negative","method":"subscribe","params":{"tree_id":"` + testTree + `","after_seq":"-1"}}`
	badPeer, done := startPeer(t, server, nil)
	handshakePeer(t, badPeer)
	writePeer(t, badPeer, framedPayload([]byte(negative)))
	if err := awaitValue(t, done); err == nil {
		t.Fatal("negative cursor was accepted")
	}
	mustPing(t, c)

	maxView := viewAt(math.MaxInt64)
	maxView.TreeID = otherTree
	if err := server.Seed(otherTree, math.MaxInt64, maxView); err != nil {
		t.Fatal(err)
	}
	maxEvent := eventAt(math.MaxInt64)
	maxEvent.TreeID = otherTree
	if err := server.Publish(otherTree, maxEvent, maxView); err == nil {
		t.Fatal("publication at MaxInt64 advanced or reused the sequence")
	}
	maxCursor := subscribeClient(t, c, "max", otherTree, math.MaxInt64)
	mustSubscribeResult(t, c, maxCursor, "replay", math.MaxInt64)
}

func TestHistoryUsesIndependentFrameAndWireByteLimits(t *testing.T) {
	t.Run("64-frame prefix", func(t *testing.T) {
		s := testServer(t, &fakeHost{}, GroupCore)
		seedAt(t, s, 0)
		for seq := int64(1); seq <= 70; seq++ {
			publishAt(t, s, seq)
		}
		peer, _ := startPeer(t, s, nil)
		c := connectClient(t, peer)
		old := subscribeClient(t, c, "old", testTree, 5)
		mustSubscribeResult(t, c, old, "snapshot", 70)
		applyFrame(t, old, mustClientRead(t, c))
		prefix := subscribeClient(t, c, "prefix", testTree, 6)
		mustSubscribeResult(t, c, prefix, "replay", 70)
		for seq := int64(7); seq <= 70; seq++ {
			mustEvent(t, c, prefix, seq)
		}
		mustPing(t, c)
	})
	t.Run("4 MiB", func(t *testing.T) {
		s := testServer(t, &fakeHost{}, GroupCore)
		seedAt(t, s, 0)
		payload := json.RawMessage(strconv.Quote(strings.Repeat("b", 850<<10)))
		for seq := int64(1); seq <= 5; seq++ {
			event := eventAt(seq)
			event.Payload = payload
			if err := s.Publish(testTree, event, viewAt(seq)); err != nil {
				t.Fatal(err)
			}
		}
		peer, _ := startPeer(t, s, nil)
		c := connectClient(t, peer)
		old := subscribeClient(t, c, "old", testTree, 0)
		mustSubscribeResult(t, c, old, "snapshot", 5)
		applyFrame(t, old, mustClientRead(t, c))
		replay := subscribeClient(t, c, "replay", testTree, 1)
		mustSubscribeResult(t, c, replay, "replay", 5)
		for seq := int64(2); seq <= 5; seq++ {
			mustEvent(t, c, replay, seq)
		}
		mustPing(t, c)
	})
}

func TestSlowStreamRetiresAndResumesOnSameConnection(t *testing.T) {
	server := testServer(t, &fakeHost{}, GroupCore)
	var pins atomic.Int32
	server.SetTreePin(func(context.Context, string, func() bool) func() {
		pins.Add(1)
		return func() { pins.Add(-1) }
	})
	seedAt(t, server, 0)
	if err := server.Seed(otherTree, 0, TreeView{TreeID: otherTree}); err != nil {
		t.Fatal(err)
	}
	peer, _ := startPeer(t, server, nil)
	c := connectClient(t, peer)
	slow := subscribeClient(t, c, "slow", testTree, 0)
	mustSubscribeResult(t, c, slow, "replay", 0)
	fast := subscribeClient(t, c, "fast", otherTree, 0)
	mustSubscribeResult(t, c, fast, "replay", 0)
	// Two already delivered but unapplied frames must stay charged.
	for seq := int64(1); seq <= 2; seq++ {
		publishAt(t, server, seq)
		if got := mustClientRead(t, c).(Event); got.Event.Seq != seq {
			t.Fatal(got)
		}
	}
	for seq := int64(3); seq <= MaxStreamFrames; seq++ {
		publishAt(t, server, seq)
	}
	checkSibling := func(seq int64) {
		e, v := eventAt(seq), viewAt(seq)
		e.TreeID, v.TreeID = otherTree, otherTree
		if err := server.Publish(otherTree, e, v); err != nil {
			t.Fatal(err)
		}
		mustEvent(t, c, fast, seq)
		mustPing(t, c)
	}
	checkSibling(1)
	publishAt(t, server, MaxStreamFrames+1)
	mustError(t, mustClientRead(t, c), "slow", "slow_consumer")
	if pins.Load() != 1 {
		t.Fatal("retired stream kept its pin")
	}
	checkSibling(2)
	fresh := subscribeClient(t, c, "fresh", testTree, slow.LastApplied())
	mustSubscribeResult(t, c, fresh, "snapshot", 97)
	applyFrame(t, fresh, mustClientRead(t, c))
	if fresh.LastApplied() != 97 {
		t.Fatal(fresh.LastApplied())
	}
	// Deliver a newer event before acknowledging the snapshot. A newer
	// root_view may include this event but cannot confirm it for us.
	publishAt(t, server, 98)
	live := mustClientRead(t, c)
	for _, ack := range []SubscribeApplied{{"slow", 97}, {"fresh", 96}, {"fresh", 98}, {"fresh", 99}} {
		if err := c.SubscribeApplied(ack.SubscriptionID, ack.Seq); err != nil {
			t.Fatal(err)
		}
	}
	mustPing(t, c)
	value, _ := server.trees.Load(testTree)
	tree := value.(*tree)
	tree.mu.Lock()
	for sub := range tree.subscribers {
		sub.conn.mu.Lock()
		stream := sub.conn.subscriptions["fresh"]
		if stream.applied != 0 || stream.delivered != 98 || stream.received != 98 || len(stream.frames) != 2 {
			t.Error("invalid acknowledgement freed the snapshot")
		}
		sub.conn.mu.Unlock()
	}
	tree.mu.Unlock()
	if err := c.SubscribeApplied("fresh", 97); err != nil {
		t.Fatal(err)
	}
	applyFrame(t, fresh, live)
	if err := c.SubscribeApplied("fresh", 98); err != nil {
		t.Fatal(err)
	}
	checkSibling(3)
	if pins.Load() != 2 {
		t.Fatal("late acknowledgements changed active pins")
	}
}

func TestSubscribeAppliedRejectsInvalidSequence(t *testing.T) {
	for _, seq := range []string{"0", "1", "null", `"0"`, `"-1"`, `"01"`, `"9223372036854775808"`} {
		raw := []byte(`{"kind":"subscribe_applied","subscription_id":"sub","seq":` + seq + "}")
		if _, err := decodeFrame(raw); err == nil {
			t.Errorf("accepted invalid sequence %s", seq)
		}
		if got, err := decodeServerFrame(raw); err != nil || got != (SubscribeApplied{}) {
			t.Errorf("invalid ack %s affected the connection: %v %v", seq, got, err)
		}
	}
}

func TestStreamByteLimitIncludesInFlight(t *testing.T) {
	server := testServer(t, &fakeHost{}, GroupCore)
	seedAt(t, server, 0)
	peer, _ := startPeer(t, server, nil)
	c := connectClient(t, peer)
	cursor := subscribeClient(t, c, "slow", testTree, 0)
	mustSubscribeResult(t, c, cursor, "replay", 0)
	const chunk = MaxStreamBytes / 8
	for seq := int64(1); seq <= 8; seq++ {
		ev := eventAt(seq)
		ev.Payload = json.RawMessage(`""`)
		base := len(mustEncode(t, Event{SubscriptionID: cursor.id, Event: ev}))
		ev.Payload = json.RawMessage(strconv.Quote(strings.Repeat("b", chunk-base)))
		if err := server.Publish(testTree, ev, viewAt(seq)); err != nil {
			t.Fatal(err)
		}
		if seq <= 2 {
			if got := mustClientRead(t, c).(Event); got.Event.Seq != seq {
				t.Fatal(got.Event.Seq)
			}
		}
	}
	mustHaveLiveQueue(t, server, cursor.id, 8, MaxStreamBytes)
	publishAt(t, server, 9)
	mustError(t, mustClientRead(t, c), cursor.id, "slow_consumer")
	mustPing(t, c)
}

func TestEventsBatchExactWireLimit(t *testing.T) {
	e := eventAt(1)
	e.Payload = json.RawMessage(`""`)
	batch := EventsBatch{SubscriptionID: "sub", TreeID: testTree, Events: []TreeEvent{e}}
	space := MaxBatchBytes - len(mustEncode(t, batch))
	batch.Events[0].Payload = json.RawMessage(strconv.Quote(strings.Repeat("a", space)))
	if raw := mustEncode(t, batch); len(raw) != MaxBatchBytes {
		t.Fatalf("batch size = %d", len(raw))
	}
	batch.Events[0].Payload = json.RawMessage(strconv.Quote(strings.Repeat("a", space+1)))
	if _, err := EncodeFrame(batch); !errors.Is(err, ErrFrameSize) {
		t.Fatalf("accepted oversized batch: %v", err)
	}
	single := mustEncode(t, Event{SubscriptionID: batch.SubscriptionID, Event: batch.Events[0]})
	if len(single) > MaxBatchBytes || !StandaloneEvent(len(single)) {
		t.Fatal("event at the envelope boundary must be sent and confirmed alone")
	}
}

func TestEventsBatchLimitsAndCumulativeWindow(t *testing.T) {
	server := testServer(t, &fakeHost{}, GroupCore)
	seedAt(t, server, 0)
	for seq := int64(1); seq <= 40; seq++ {
		e := eventAt(seq)
		switch seq {
		case 33, 34:
			e.Payload = json.RawMessage(strconv.Quote(strings.Repeat("b", 130<<10)))
		case 35:
			e.Payload = json.RawMessage(strconv.Quote(strings.Repeat("c", 600<<10)))
		}
		if err := server.Publish(testTree, e, viewAt(seq)); err != nil {
			t.Fatal(err)
		}
	}
	peer, _ := startPeer(t, server, nil)
	c := connectClient(t, peer)
	cursor := subscribeClient(t, c, "batch", testTree, 0)
	mustSubscribeResult(t, c, cursor, "replay", 40)
	batch := func(first int64, n int) {
		t.Helper()
		frame, err := c.Read()
		got, ok := frame.(EventsBatch)
		if err != nil || !ok || got.SubscriptionID != cursor.id || got.TreeID != testTree || len(got.Events) != n || got.Events[0].Seq != first || c.FrameBytes() > MaxBatchBytes {
			t.Fatalf("batch %d: %T %v, len=%d", first, frame, err, len(got.Events))
		}
		applyFrame(t, cursor, got)
	}
	batch(1, 16)
	batch(17, 16)
	ack := func(seq int64) {
		if err := c.SubscribeApplied(cursor.id, seq); err != nil {
			t.Fatal(err)
		}
	}
	ack(40) // received but never delivered
	ack(8)  // partial prefix keeps both batches outstanding
	mustPing(t, c)
	ack(32)
	batch(33, 1)
	batch(34, 1)
	ack(32)
	ack(31)
	mustPing(t, c)
	ack(34)
	single, err := c.Read()
	if err != nil || single.(Event).Event.Seq != 35 || c.FrameBytes() <= MaxBatchBytes {
		t.Fatal("lost legal oversized event", err)
	}
	applyFrame(t, cursor, single)
	batch(36, 5)
	ack(40)
	mustPing(t, c)
}

func TestUnsubscribeReceiptEndsTheStream(t *testing.T) {
	host := &fakeHost{}
	server := testServer(t, host, GroupCore)
	seedAt(t, server, 0)
	peer, gate, done := gatePeer(t, server, 3)
	c := connectClient(t, peer)
	cursor := subscribeClient(t, c, "sub", testTree, 0)
	mustSubscribeResult(t, c, cursor, "replay", 0)
	publishAt(t, server, 1)
	awaitValue(t, gate.entered)
	publishAt(t, server, 2)

	unsub := UnsubscribeParams{SubscriptionID: "sub"}
	sendClient(t, c, "unsub", methodUnsubscribe, unsub)
	// Reading the next request proves the server processed unsubscribe,
	// while the first event is still blocked in the writer.
	sendClient(t, c, "barrier", methodPing, Empty{})
	publishAt(t, server, 3)
	close(gate.release)
	mustEvent(t, c, cursor, 1) // The unsent second event was retired.
	if got := mustClientRead(t, c); got != (Result{RequestID: "unsub", Value: Empty{}}) {
		t.Fatalf("unsubscribe receipt = %#v", got)
	}
	if got := mustClientRead(t, c); got != (Result{RequestID: "barrier", Value: Empty{}}) {
		t.Fatalf("tail after unsubscribe: %#v", got)
	}
	sendClient(t, c, "unsub", methodUnsubscribe, unsub)
	if got := mustClientRead(t, c); got != (Result{RequestID: "unsub", Value: Empty{}}) {
		t.Fatalf("unsubscribe retry = %#v", got)
	}
	sendClient(t, c, "unsub", methodUnsubscribe, UnsubscribeParams{SubscriptionID: "different"})
	mustError(t, mustClientRead(t, c), "unsub", "request_id_conflict")
	sendClient(t, c, "sub", methodSubscribe, SubscribeParams{TreeID: testTree, AfterSeq: 1})
	mustError(t, mustClientRead(t, c), "sub", "request_id_conflict")
	sendClient(t, c, "sub", methodUnsubscribe, unsub)
	mustError(t, mustClientRead(t, c), "sub", "request_id_conflict")
	sendClient(t, c, "sub", methodSubscribe, SubscribeParams{TreeID: testTree, AfterSeq: 0})
	mustSubscribeResult(t, c, cursor, "replay", 0)
	publishAt(t, server, 4)
	mustPing(t, c)
	_ = c.Close()
	_ = awaitValue(t, done)
	if host.calls.Load() != 0 || host.cancels.Load() != 0 {
		t.Fatal("unsubscription called the host")
	}
}

type cutSnapshotConn struct {
	net.Conn
	writes int
}

func (c *cutSnapshotConn) Write(p []byte) (int, error) {
	c.writes++
	if c.writes == 3 {
		p = p[:len(p)/2]
	}
	return c.Conn.Write(p)
}

func TestPartialSnapshotNeverAdvancesCursor(t *testing.T) {
	server := testServer(t, &fakeHost{}, GroupCore)
	seedAt(t, server, 10)
	peer, done := startPeer(t, server, func(conn net.Conn) net.Conn {
		return &cutSnapshotConn{Conn: conn}
	})
	c := connectClient(t, peer)
	cursor := subscribeClient(t, c, "sub", testTree, 4)
	mustSubscribeResult(t, c, cursor, "snapshot", 10)
	if frame, err := clientRead(t, c); frame != nil || !errors.Is(err, io.ErrUnexpectedEOF) || cursor.LastApplied() != 4 {
		t.Fatalf("partial snapshot delivered: %#v, %v, seq %d", frame, err, cursor.LastApplied())
	}
	if err := awaitValue(t, done); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("server did not report partial write: %v", err)
	}
	retryPeer, _ := startPeer(t, server, nil)
	retry := connectClient(t, retryPeer)
	cursor = subscribeClient(t, retry, "retry", testTree, cursor.LastApplied())
	mustSubscribeResult(t, retry, cursor, "snapshot", 10)
	applyFrame(t, cursor, mustClientRead(t, retry))
	publishAt(t, server, 11)
	mustEvent(t, retry, cursor, 11)
}

func TestCursorRejectsMismatchesAndTracksApplication(t *testing.T) {
	if _, err := NewCursor("sub", testTree, -1); err == nil {
		t.Fatal("negative cursor accepted")
	}
	c, err := NewCursor("sub", testTree, 6)
	if err != nil {
		t.Fatal(err)
	}
	snap := Snapshot{SubscriptionID: "sub", View: viewAt(10)}
	next := Event{SubscriptionID: "sub", Event: eventAt(11)}
	unexpected := func(Frame) error {
		t.Error("mismatched frame reached the application")
		return nil
	}
	if err := c.Apply(snap, unexpected); err == nil || c.LastApplied() != 6 {
		t.Fatal("snapshot applied before subscribe result")
	}
	boundary := Result{RequestID: "sub", Value: SubscribeResult{Mode: "snapshot", HeadSeq: 10}}
	applyFrame(t, c, boundary)
	badTree := viewAt(10)
	badTree.TreeID = otherTree
	for _, wrong := range []Frame{
		next,
		Snapshot{SubscriptionID: "sub", View: badTree},
		Snapshot{SubscriptionID: "other", View: viewAt(10)},
		Snapshot{SubscriptionID: "sub", View: viewAt(9)},
	} {
		if err := c.Apply(wrong, unexpected); err == nil || c.LastApplied() != 6 {
			t.Fatalf("cursor accepted %#v", wrong)
		}
	}
	applyErr := errors.New("projection application failed")
	reject := func(Frame) error { return applyErr }
	if err := c.Apply(snap, reject); err != applyErr || c.LastApplied() != 6 {
		t.Fatalf("failed snapshot moved cursor: %v", err)
	}
	applyFrame(t, c, snap)
	applyFrame(t, c, boundary)
	wrongTreeEvent := eventAt(11)
	wrongTreeEvent.TreeID = otherTree
	for _, wrong := range []Frame{
		snap,
		Event{SubscriptionID: "sub", Event: wrongTreeEvent},
		Event{SubscriptionID: "other", Event: eventAt(11)},
		Event{SubscriptionID: "sub", Event: eventAt(12)},
		Event{SubscriptionID: "sub", Event: eventAt(10)},
	} {
		if err := c.Apply(wrong, unexpected); err == nil || c.LastApplied() != 10 {
			t.Fatalf("cursor accepted %#v", wrong)
		}
	}
	if err := c.Apply(next, reject); err != applyErr || c.LastApplied() != 10 {
		t.Fatalf("failed event moved cursor: %v", err)
	}
	applyFrame(t, c, next)
	if c.LastApplied() != 11 {
		t.Fatalf("applied sequence = %d", c.LastApplied())
	}
}
