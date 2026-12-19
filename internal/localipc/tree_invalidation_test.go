package localipc

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestInvalidateTreeFollowsMoveAndPreservesWriteReceipts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		moved bool
		err   error
	}{
		{"success", true, nil},
		{"before move", false, CommandError("storage_error")},
		{"after move", true, CommandError("delete_incomplete")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := &sessionManageTestHost{}
			s := testServer(t, host, GroupCore)
			seedAt(t, s, 7)
			publishAt(t, s, 8)
			value, _ := s.trees.Load(testTree)
			old := value.(*tree)
			host.write = func(_ context.Context, params any) error {
				moved, err := s.InvalidateTree(params.(DeleteRootParams).TreeID, func() (bool, error) {
					return tc.moved, tc.err
				})
				if moved != tc.moved || err != tc.err {
					return errors.New("changed move result")
				}
				return err
			}
			connect := func() *Client {
				peer, _ := startPeer(t, s, nil)
				c, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: []string{GroupCore}})
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
			c := connect()
			sub := subscribeClient(t, c, "sub", testTree, 7)
			mustSubscribeResult(t, c, sub, "replay", 8)
			mustEvent(t, c, sub, 8)

			retry := connect()
			for _, peer := range []*Client{c, retry} {
				sendClient(t, peer, "delete", DeleteRoot, DeleteRootParams{"workspace", testTree, 8})
				reply := mustClientRead(t, peer)
				if tc.err != nil {
					mustError(t, reply, "delete", tc.err.Error())
				} else if reply != (Result{RequestID: "delete", Value: Empty{}}) {
					t.Fatalf("delete receipt = %#v", reply)
				}
			}
			if host.calls.Load() != 1 {
				t.Fatalf("delete called %d times", host.calls.Load())
			}
			sendClient(t, c, "sub", methodSubscribe, SubscribeParams{testTree, 7})
			fresh := subscribeClient(t, retry, "sub", testTree, 7)
			if !tc.moved {
				mustSubscribeResult(t, c, sub, "replay", 8)
				mustSubscribeResult(t, retry, fresh, "replay", 8)
				mustEvent(t, retry, fresh, 8)
				publishAt(t, s, 9)
				mustEvent(t, c, sub, 9)
				mustEvent(t, retry, fresh, 9)
				return
			}
			mustError(t, mustClientRead(t, c), "sub", "tree_not_found")
			mustError(t, mustClientRead(t, retry), "sub", "tree_not_found")
			subscribeClient(t, c, "new", testTree, 0)
			mustError(t, mustClientRead(t, c), "new", "tree_not_found")
			if _, ok := s.trees.Load(testTree); ok || old.snapshot.tail != nil ||
				old.history != nil || old.historySize != 0 || old.subscribers != nil {
				t.Fatal("removed tree retained its mapping or stream state")
			}
			if err := s.Publish(testTree, eventAt(9), viewAt(9)); err == nil {
				t.Fatal("publication revived the removed tree")
			}
			for range 2 {
				sendClient(t, c, "off", methodUnsubscribe, UnsubscribeParams{"sub"})
				if got := mustClientRead(t, c); got != (Result{RequestID: "off", Value: Empty{}}) {
					t.Fatalf("unsubscribe = %#v", got)
				}
			}
			sendClient(t, c, "sub", methodSubscribe, SubscribeParams{testTree, 8})
			mustError(t, mustClientRead(t, c), "sub", "request_id_conflict")
			mustPing(t, c)
		})
	}
}

func TestInvalidateTreeColdAndStaleLookups(t *testing.T) {
	s := testServer(t, &fakeHost{}, GroupCore)
	failure := errors.New("after move")
	if moved, err := s.InvalidateTree(testTree, func() (bool, error) { return true, failure }); !moved || err != failure {
		t.Fatalf("cold move = %v, %v", moved, err)
	}
	seedAt(t, s, 0)
	// Pin a lookup from before the move, independently of whether the two
	// contenders below reach the mutex before or after the move completes.
	value, _ := s.trees.Load(testTree)
	old := value.(*tree)
	stale := testServer(t, &fakeHost{}, GroupCore)
	stale.trees.Store(testTree, old)
	peer, _ := startPeer(t, stale, nil)
	c := connectClient(t, peer)
	entered, release := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finish)
	done := make(chan bool, 1)
	go func() {
		moved, err := s.InvalidateTree(testTree, func() (bool, error) {
			close(entered)
			<-release
			return true, nil
		})
		done <- moved && err == nil
	}()
	awaitValue(t, entered)
	if old.mu.TryLock() {
		old.mu.Unlock()
		t.Fatal("move does not hold the original tree lock")
	}
	subscribeClient(t, c, "stale", testTree, 0)
	published := make(chan error, 1)
	go func() { published <- stale.Publish(testTree, eventAt(1), viewAt(1)) }()
	other := make(chan error, 1)
	go func() { other <- s.Seed(otherTree, 0, TreeView{TreeID: otherTree}) }()
	if err := awaitValue(t, other); err != nil {
		t.Fatal(err)
	}
	finish()
	if !awaitValue(t, done) || awaitValue(t, published) == nil {
		t.Fatal("publication through the old tree succeeded")
	}
	mustError(t, mustClientRead(t, c), "stale", "tree_not_found")
	mustPing(t, c)
}

func moveWhileBlocked(t *testing.T, s *Server, wantMoved bool) {
	t.Helper()
	done := make(chan bool, 1)
	go func() {
		var failure error
		if !wantMoved {
			failure = CommandError("storage_error")
		}
		moved, err := s.InvalidateTree(testTree, func() (bool, error) { return wantMoved, failure })
		done <- moved == wantMoved && err == failure
	}()
	if !awaitValue(t, done) {
		t.Fatal("unexpected move result")
	}
}

func TestInvalidateTreeStopsDequeuedPrefixAndQueuedLive(t *testing.T) {
	for _, tc := range []struct {
		mode        string
		after       int64
		gateWrite   int
		unsubscribe bool
	}{
		{"snapshot", 6, 2, false},
		{"replay", 7, 3, false},
		{"replay", 7, 3, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			t.Cleanup(finish)
			started := StartTurnResult{TreeID: otherTree, RunID: "run"}
			s := testServer(t, &fakeHost{start: func(StartTurnParams) (StartTurnResult, error) {
				close(entered)
				<-release
				return started, nil
			}}, GroupCore)
			seedAt(t, s, 7)
			publishAt(t, s, 8)
			publishAt(t, s, 9)
			if err := s.Seed(otherTree, 0, TreeView{TreeID: otherTree}); err != nil {
				t.Fatal(err)
			}
			peer, gate, _ := gatePeer(t, s, tc.gateWrite)
			c := connectClient(t, peer)
			first := subscribeClient(t, c, "first", testTree, tc.after)
			if tc.gateWrite == 3 {
				mustSubscribeResult(t, c, first, tc.mode, 9)
			}
			awaitValue(t, gate.entered)
			// The first job is in the writer. Queue a snapshot, a receipt
			// retry and an independent subscription behind it.
			subscribeClient(t, c, "queued", testTree, 0)
			sendClient(t, c, "first", methodSubscribe, SubscribeParams{testTree, tc.after})
			sibling := subscribeClient(t, c, "sibling", otherTree, 0)
			// Both IDs receive each event. Fill the entire live budget.
			for seq := int64(10); seq < 10+MaxStreamFrames/2; seq++ {
				publishAt(t, s, seq)
			}
			if tc.unsubscribe {
				for _, id := range []string{"first", "queued"} {
					sendClient(t, c, "off-"+id, methodUnsubscribe, UnsubscribeParams{id})
				}
			}
			// Entering this write proves the reader finished all prior controls.
			sendClient(t, c, "write", methodStartTurn, StartTurnParams{Workspace: ".", Input: "task"})
			awaitValue(t, entered)
			moveWhileBlocked(t, s, true)
			// Fill all 96 slots and exactly 6 MiB, even if only the outbox
			// still knew about the removed tree when the move happened.
			for seq := int64(1); seq <= MaxStreamFrames; seq++ {
				e, v := eventAt(seq), viewAt(seq)
				e.TreeID, v.TreeID = otherTree, otherTree
				e.Payload = []byte(`""`)
				base := len(mustEncode(t, EventsBatch{SubscriptionID: sibling.id, TreeID: otherTree, Events: []TreeEvent{e}}))
				e.Payload = []byte(`"` + strings.Repeat("x", MaxStreamBytes/MaxStreamFrames-base) + `"`)
				if err := s.Publish(otherTree, e, v); err != nil {
					t.Fatal(err)
				}
			}
			close(gate.release)
			// Exactly the frame already handed to Write may still arrive.
			if tc.gateWrite == 2 {
				mustSubscribeResult(t, c, first, tc.mode, 9)
			} else {
				mustEvent(t, c, first, 8)
				mustEvent(t, c, first, 9) // part of the same physical batch
			}
			mustError(t, mustClientRead(t, c), "queued", "tree_not_found")
			mustError(t, mustClientRead(t, c), "first", "tree_not_found")
			mustSubscribeResult(t, c, sibling, "replay", 0)
			if tc.unsubscribe {
				for _, id := range []string{"off-first", "off-queued"} {
					if got := mustClientRead(t, c); got != (Result{RequestID: id, Value: Empty{}}) {
						t.Fatalf("expected control %s, got %#v", id, got)
					}
				}
			}
			for seq := int64(1); seq <= MaxStreamFrames; seq++ {
				mustEvent(t, c, sibling, seq)
			}
			finish()
			if got := mustClientRead(t, c); got != (Result{RequestID: "write", Value: started}) {
				t.Fatalf("pending write receipt = %#v", got)
			}
			mustPing(t, c)
		})
	}
}

type treeDeadlineGate struct {
	net.Conn
	arm     chan struct{}
	entered chan struct{}
	release chan struct{}
}

func (g *treeDeadlineGate) SetWriteDeadline(d time.Time) error {
	select {
	case <-g.arm: // live event dequeued, but not yet handed to Write
		close(g.entered)
		<-g.release
	default:
	}
	return g.Conn.SetWriteDeadline(d)
}

func TestInvalidateTreeChecksLiveBeforeTransport(t *testing.T) {
	for _, moved := range []bool{false, true} {
		s := testServer(t, &fakeHost{}, GroupCore)
		seedAt(t, s, 0)
		gate := &treeDeadlineGate{arm: make(chan struct{}, 1), entered: make(chan struct{}), release: make(chan struct{})}
		release := sync.OnceFunc(func() { close(gate.release) })
		t.Cleanup(release)
		peer, _ := startPeer(t, s, func(conn net.Conn) net.Conn {
			gate.Conn = conn
			return gate
		})
		c := connectClient(t, peer)
		cursor := subscribeClient(t, c, "live", testTree, 0)
		mustSubscribeResult(t, c, cursor, "replay", 0)
		gate.arm <- struct{}{}
		publishAt(t, s, 1)
		awaitValue(t, gate.entered)
		publishAt(t, s, 2)
		moveWhileBlocked(t, s, moved)
		release()
		if !moved {
			mustEvent(t, c, cursor, 1)
			mustEvent(t, c, cursor, 2)
		}
		mustPing(t, c)
	}
}
