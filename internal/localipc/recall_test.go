package localipc

import (
	"context"
	"slices"
	"testing"
)

type recallHost struct {
	sharedTestHost
	steeringHost
	grants chan bool
}

func (h *recallHost) StartTurn(p StartTurnParams) (StartTurnResult, error) {
	h.grants <- p.AllowRecall
	return StartTurnResult{TreeID: testTree, RunID: testInstance}, nil
}

func (h *recallHost) SteerTurn(id string, p SteerTurnParams) (SteerTurnResult, error) {
	h.grants <- p.Grants.AllowRecall
	return SteerTurnResult{SteerID: id, QueuedSeq: 2}, nil
}

func (h *recallHost) PrepareHandoff(p PrepareHandoffParams) (PrepareHandoffResult, error) {
	h.grants <- p.AllowRecall
	v := sharedTestPreview()
	v.Plan = nil
	return v, nil
}

func (h *recallHost) ReadSharedContext(_ context.Context, p ReadSharedContextParams) (ReadSharedContextResult, error) {
	h.grants <- p.AllowRecall
	return ReadSharedContextResult{SharedContext: SharedContextPage{HeadSeq: p.HeadSeq, Items: []SharedContextItem{}}}, nil
}

func TestRecallGrantsAndReceiptDrift(t *testing.T) {
	h := &recallHost{grants: make(chan bool, 8)}
	caps := append(slices.Clone(sharedTestCaps), TurnSteering)
	s := testServer(t, h, caps...)
	client := func(allow bool) *Client {
		t.Helper()
		offer := slices.Clone(caps)
		if !allow {
			offer = slices.DeleteFunc(offer, func(name string) bool { return name == SharedContext })
		}
		conn, _ := startPeer(t, s, nil)
		peer, err := NewClient(conn, Hello{Major: 1, Minor: 7, Capabilities: offer})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
		return peer
	}
	for _, allow := range []bool{true, false} {
		peer, other := client(allow), client(!allow)
		prefix := "denied-"
		if allow {
			prefix = "allowed-"
		}
		for method, p := range map[string]any{
			methodStartTurn:   StartTurnParams{Workspace: "work", Input: "plain text", AllowRecall: !allow},
			SteerTurn:         SteerTurnParams{Workspace: "work", TreeID: testTree, RunID: testInstance, StartSeq: 1, BindingSeq: 1, Input: "more", Grants: StartTurnParams{AllowRecall: !allow}},
			PrepareHandoff:    PrepareHandoffParams{Workspace: "work", TreeID: testTree, Driver: "codex", Model: "desk/model", AllowRecall: !allow},
			ReadSharedContext: ReadSharedContextParams{Workspace: "work", TreeID: testTree, HeadSeq: 5, AllowRecall: !allow},
		} {
			if method == ReadSharedContext && !allow {
				continue
			}
			id := prefix + method
			sendClient(t, peer, id, method, p)
			if v, ok := mustClientRead(t, peer).(Result); !ok || v.RequestID != id || len(h.grants) != 1 || <-h.grants != allow {
				t.Fatal("grant did not follow negotiated connection", id)
			}
			if method == PrepareHandoff || method == ReadSharedContext {
				continue
			}
			sendClient(t, other, id, method, p)
			mustError(t, mustClientRead(t, other), id, "unsupported_command")
			sendClient(t, peer, id, method, p)
			if _, ok := mustClientRead(t, peer).(Result); !ok || len(h.grants) != 0 {
				t.Fatal("retrieval changed original write", id)
			}
		}
	}
}
