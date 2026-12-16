package localipc

import (
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
)

func TestBasicHandoffPreviewWriteBoundary(t *testing.T) {
	for _, change := range []string{"unchanged", "withdraw", "exclude", "delete"} {
		t.Run(change, func(t *testing.T) {
			s := testServer(t, &handoffTestHost{}, TurnSelection, TurnHandoff)
			seedAt(t, s, 1)
			gate := &treeDeadlineGate{arm: make(chan struct{}, 1), entered: make(chan struct{}), release: make(chan struct{})}
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			peer, _ := startPeer(t, s, func(conn net.Conn) net.Conn {
				gate.Conn = conn
				return gate
			})
			c, err := NewClient(peer, Hello{Major: 1, Minor: 7, Capabilities: []string{TurnSelection, TurnHandoff}})
			if err != nil {
				t.Fatal(err)
			}
			p := PrepareHandoffParams{Workspace: "work", TreeID: testTree, Driver: "native", Model: "desk/model", Body: new("private preview")}
			gate.arm <- struct{}{}
			sendClient(t, c, "preview", PrepareHandoff, p)
			awaitValue(t, gate.entered) // encoded and dequeued, before send admission
			switch change {
			case "withdraw", "exclude":
				// Both operations publish only this public placeholder.
				e := eventAt(2)
				e.Type, e.Payload = "context.changed", json.RawMessage("{}")
				if err := s.Publish(testTree, e, viewAt(2)); err != nil {
					t.Fatal(err)
				}
			case "delete":
				moveWhileBlocked(t, s, true)
				seedAt(t, s, 1)
			}
			release()
			got := mustClientRead(t, c)
			if change == "unchanged" {
				v := got.(Result).Value.(PrepareHandoffResult)
				if v.Plan != nil || v.Body != *p.Body || v.BaseSeq != 1 {
					t.Fatal("wrong basic preview")
				}
			} else {
				mustError(t, got, "preview", "invalid_handoff")
			}
			mustPing(t, c)
		})
	}
}

func TestBasicHandoffPreviewRejectsSharedPlan(t *testing.T) {
	s := testServer(t, &sharedTestHost{}, sharedTestCaps...)
	seedAt(t, s, 5)
	c, _ := inspectionClient(t, s, sharedTestCaps...)
	sendClient(t, c, "basic", PrepareHandoff, PrepareHandoffParams{
		Workspace: "work", TreeID: testTree, Driver: "codex", Model: "desk/model",
	})
	mustError(t, mustClientRead(t, c), "basic", "invalid_result")
}

type coldPreviewHost struct {
	sharedTestHost
	sessionManageHost
	entered chan PrepareHandoffParams
	release chan struct{}
}

func (h *coldPreviewHost) PrepareHandoff(p PrepareHandoffParams) (PrepareHandoffResult, error) {
	h.entered <- p
	<-h.release
	v := sharedTestPreview()
	if p.Context == nil {
		v.Plan = nil
	}
	return v, nil
}

func TestHandoffPreviewColdGeneration(t *testing.T) {
	for _, mode := range []string{"basic", "shared"} {
		t.Run(mode, func(t *testing.T) {
			h := &coldPreviewHost{entered: make(chan PrepareHandoffParams, 1), release: make(chan struct{})}
			release := sync.OnceFunc(func() { close(h.release) })
			defer release()
			s := testServer(t, h, append(sharedTestCaps, SessionManage)...)
			c, _ := inspectionClient(t, s, sharedTestCaps...)
			p := PrepareHandoffParams{Workspace: "work", TreeID: testTree, Driver: "codex", Model: "desk/model"}
			if mode == "shared" {
				p.Context = &HandoffContext{InputBytes: 1, InputSHA256: strings.Repeat("a", 64)}
			}
			sendClient(t, c, "cold", PrepareHandoff, p)
			req := awaitValue(t, h.entered)
			seedAt(t, s, 5)
			if !s.BindHandoffTree(req) {
				t.Fatal("cold tree was not bound")
			}
			// Delete and reseed after the host unlocks but before it returns.
			moveWhileBlocked(t, s, true)
			seedAt(t, s, 5)
			release()
			mustError(t, mustClientRead(t, c), "cold", "invalid_handoff")
		})
	}
}
