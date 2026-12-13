package localipc

import (
	"context"
	"net"
	"sync"
	"testing"
)

func TestHistoryInvalidationMissingBinding(t *testing.T) {
	s := testServer(t, &sessionManageTestHost{}, SessionManage, RootHistory)
	reader, peer := inspectionClient(t, s, RootHistory)
	sendClient(t, reader, "plain", RootHistory, RootHistoryParams{Workspace: "/work", TreeID: testTree, HeadSeq: 1})
	if got := readPeer(t, peer); got != (Error{RequestID: "plain", Code: "not_found"}) {
		t.Fatalf("unbound reply on a server supporting deletion: %#v", got)
	}
	mustPing(t, reader)
}

func TestHistoryInvalidationSendBoundary(t *testing.T) {
	for _, stage := range []string{"host return", "deadline", "write"} {
		t.Run(stage, func(t *testing.T) {
			host := &taskHistoryTestHost{}
			s := testServer(t, host, TaskHistory)
			seedAt(t, s, 1)
			entered, release := make(chan struct{}), make(chan struct{})
			arm := make(chan struct{}, 1)
			var peer net.Conn
			switch stage {
			case "host return":
				peer, _ = startPeer(t, s, nil)
			case "deadline":
				gate := &treeDeadlineGate{arm: arm, entered: entered, release: release}
				peer, _ = startPeer(t, s, func(conn net.Conn) net.Conn {
					gate.Conn = conn
					return gate
				})
			case "write":
				var gate *gatedConn
				peer, gate, _ = gatePeer(t, s, 2)
				entered, release = gate.entered, gate.release
			}
			resume := sync.OnceFunc(func() { close(release) })
			defer resume()
			chunk := HistoryInputReadResult{Text: "old", NextOffset: 3, EOF: true}
			host.read = func(_ context.Context, _ HistoryInputReadParams) (HistoryInputReadResult, error) {
				if stage == "host return" {
					close(entered)
					<-release
				}
				return chunk, nil
			}
			reader, err := NewClient(peer, Hello{Major: 1, Minor: 7, Capabilities: []string{TaskHistory}})
			if err != nil {
				t.Fatal(err)
			}
			if stage == "deadline" {
				arm <- struct{}{}
			}
			sendClient(t, reader, "old", HistoryInputRead, HistoryInputReadParams{
				Workspace: "/work", TreeID: testTree, TaskID: testTree, RunID: otherTree, HeadSeq: 1, AdmissionSeq: 1})
			awaitValue(t, entered)
			moveWhileBlocked(t, s, true)
			seedAt(t, s, 1)
			resume()
			var want Frame = Error{RequestID: "old", Code: "not_found"}
			if stage == "write" {
				want = Result{RequestID: "old", Value: chunk}
			}
			if got := readPeer(t, peer); got != want {
				t.Fatalf("got %#v, want %#v", got, want)
			}
			mustPing(t, reader)
		})
	}
}
