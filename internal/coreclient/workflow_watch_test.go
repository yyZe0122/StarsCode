package coreclient_test

import (
	"context"
	"net"
	"reflect"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func watchPage() localipc.WorkflowPage {
	n := driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: "n", Revision: treeA + treeA}
	s := driver.ProfileRef{Scope: driver.GlobalScope, ProfileID: "s", Revision: treeB + treeB}
	g := workflow.ExecutionGraph{
		Nodes: []workflow.Node{
			{NodeID: "n", Kind: workflow.Planet, ProfileRef: &n, Required: new(true), MaxRetries: new(0)},
			{NodeID: "s", Kind: workflow.Star, ProfileRef: &s},
		},
		Profiles: []workflow.ExecutionProfile{
			{Ref: n, Kind: workflow.Planet, Role: "general", Mode: driver.Agent, Worktree: "inherit"},
			{Ref: s, Kind: workflow.Star, Role: "general", Mode: driver.Agent, Worktree: "inherit"},
		},
		Edges:       []workflow.Edge{{EdgeID: "e", Kind: workflow.Delegate, From: "s", To: "n"}},
		TerminalIDs: []string{"n"}, Limits: workflow.Limits{MaxTotalAttempts: 4},
	}
	return localipc.WorkflowPage{TreeID: treeA, HeadSeq: 6, StateSeq: 4, Items: []localipc.WorkflowItem{
		{Key: "edge/e", Edge: &localipc.WorkflowEdge{EdgeID: "e", Traversed: true}},
		{Key: "graph", Graph: &g},
		{Key: "node/n", Node: &localipc.WorkflowNode{NodeID: "n", Status: workflow.NodeCompleted, Valid: true, AttemptNo: 1,
			OutputAttemptNo: 1, Outputs: []workflow.Output{{PortID: "out", TypeID: "doc", Modality: "text", SHA256: treeA + treeA}}}},
		{Key: "node/s", Node: &localipc.WorkflowNode{NodeID: "s", Status: workflow.NodeCompleted, Valid: true, AttemptNo: 1}},
		{Key: "pending", Pending: &localipc.WorkflowPending{Kind: "needs_decision", PendingID: treeB, RunID: runID,
			Reason: workflow.NoProgress, Actions: []string{"terminate"}}},
		{Key: "state", State: &localipc.WorkflowState{TotalAttempts: 2, RemainingAttempts: 2}},
	}}
}

func watchSeedPage(published int) localipc.WorkflowPage {
	page := watchPage()
	g, planet, star := page.Items[1].Graph, page.Items[2].Node, page.Items[3].Node
	ports := []workflow.Port{{PortID: "seed", TypeID: "doc", Modality: "text"}}
	g.Nodes[0].Inputs, g.Nodes[1].Outputs = ports, ports
	g.Nodes[0].Outputs = []workflow.Port{{PortID: "out", TypeID: "doc", Modality: "text"}}
	g.Edges = append(g.Edges, workflow.Edge{EdgeID: "seed", Kind: workflow.Artifact, From: "s", To: "n", OutputPort: "seed", InputPort: "seed"})
	star.TaskID, star.AttemptNo, star.OutputAttemptNo = treeA, 2, published
	star.Outputs = []workflow.Output{{PortID: "seed", TypeID: "doc", Modality: "text", SHA256: treeB + treeB}}
	planet.Inputs = []workflow.Input{{NodeID: "s", AttemptNo: published, OutputPort: "seed", InputPort: "seed",
		TypeID: "doc", Modality: "text", SHA256: treeB + treeB}}
	page.Items[5].State = &localipc.WorkflowState{TotalAttempts: 3, RemainingAttempts: 1}
	page.Items = slices.Insert(page.Items, 1, localipc.WorkflowItem{Key: "edge/seed", Edge: &localipc.WorkflowEdge{EdgeID: "seed", Traversed: true}})
	return page
}

func watchHello(t *testing.T, peer net.Conn, generation string) {
	t.Helper()
	if _, ok := readFrame(t, peer).(localipc.Hello); !ok {
		t.Fatal("missing hello")
	}
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, InstanceID: generation, Capabilities: []string{localipc.GroupCore, localipc.GroupWorkflows}})
}

func watchClient(t *testing.T, ctx context.Context, redial coreclient.Redial) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	open := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: []string{localipc.GroupCore, localipc.GroupWorkflows}}, redial)
	})
	watchHello(t, peer, instance)
	c := wait(t, ctx, open)
	if c.err != nil {
		t.Fatal(c.err)
	}
	t.Cleanup(func() { _ = c.value.Close() })
	return c.value, peer
}

func watchRequest(t *testing.T, peer net.Conn, generation, method string, params any) string {
	t.Helper()
	r := readFrame(t, peer).(localipc.Request)
	if r.InstanceID != generation || r.Method != method || r.Params != params {
		t.Fatalf("got %+v, want %s %s %+v", r, generation, method, params)
	}
	return r.RequestID
}

func watchSubscribe(t *testing.T, peer net.Conn, generation string, seq int64) string {
	t.Helper()
	return watchRequest(t, peer, generation, localipc.WorkflowSubscribe, localipc.WorkflowSubscribeParams{
		Workspace: "/w", TreeID: treeA, AfterStateSeq: seq,
	})
}

func TestWatchWorkflowPagesAndRecovery(t *testing.T) {
	for _, mode := range []string{"gap", "expired", "callback", "cancel", "page drift"} {
		t.Run(mode, func(t *testing.T) {
			ctx := testContext(t)
			c, peer := watchClient(t, ctx, nil)
			watch, cancel := context.WithCancel(ctx)
			defer cancel()
			rejected := localipc.Error{Code: "cursor_expired", RequestID: "callback"}
			var views []coreclient.WorkflowSnapshot
			done := async(func() (int, error) {
				err := c.WatchWorkflow(watch, "/w", treeA, func(v coreclient.WorkflowSnapshot) error {
					views = append(views, v)
					if mode == "callback" && v.StateSeq == 9 {
						return rejected
					}
					if mode == "cancel" && v.StateSeq == 9 {
						cancel()
					}
					return nil
				})
				return len(views), err
			})
			first := localipc.WorkflowViewParams{Workspace: "/w", TreeID: treeA}
			id := watchRequest(t, peer, instance, localipc.WorkflowView, first)
			page := watchPage()
			left := page
			left.Items, left.NextAfterKey = page.Items[:3], "node/n"
			sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: left}})

			// The graph changes while the client still needs the second page at 6.
			delta := localipc.WorkflowDelta{TreeID: treeA, PrevStateSeq: 4, StateSeq: 9, Changes: []localipc.WorkflowItem{
				{Key: "node/n", Node: &localipc.WorkflowNode{NodeID: "n", Status: workflow.NodeInvalidated, AttemptNo: 1}},
				{Key: "pending", Deleted: true},
				{Key: "state", State: &localipc.WorkflowState{TotalAttempts: 3, RemainingAttempts: 1}},
			}}
			second := first
			second.HeadSeq, second.AfterKey = 6, "node/n"
			id = watchRequest(t, peer, instance, localipc.WorkflowView, second)
			right := page
			right.Items = page.Items[3:]
			if mode == "page drift" {
				right.StateSeq++
			}
			sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: right}})
			if mode == "page drift" {
				got := wait(t, ctx, done)
				checkCode(t, got.err, "protocol_error")
				if got.value != 0 {
					t.Fatal("exposed mixed pages")
				}
				return
			}
			id = watchSubscribe(t, peer, instance, 4)
			sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowSubscribeResult{WorkflowSubscription: localipc.WorkflowSubscription{
				SubscriptionID: id, TreeID: treeA, AfterStateSeq: 4,
			}}})
			sendFrame(t, peer, localipc.WorkflowDeltaFrame{SubscriptionID: id, WorkflowDelta: delta})
			switch mode {
			case "gap":
				delta.PrevStateSeq, delta.StateSeq = 10, 12
				sendFrame(t, peer, localipc.WorkflowDeltaFrame{SubscriptionID: id, WorkflowDelta: delta})
			case "expired":
				sendFrame(t, peer, localipc.Error{RequestID: id, Code: "cursor_expired"})
			}
			unsub := watchRequest(t, peer, instance, "unsubscribe", localipc.UnsubscribeParams{SubscriptionID: id})
			sendFrame(t, peer, localipc.Result{RequestID: unsub, Value: localipc.Empty{}})
			if mode == "callback" || mode == "cancel" {
				var want error = rejected
				if mode == "cancel" {
					want = context.Canceled
				}
				if got := wait(t, ctx, done); got.err != want || got.value != 2 {
					t.Fatal(got)
				}
				// The caller still owns a usable connection.
				read := async(func() (localipc.WorkflowViewResult, error) { return c.WorkflowView(ctx, first) })
				id = watchRequest(t, peer, instance, localipc.WorkflowView, first)
				sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: page}})
				if got := wait(t, ctx, read); got.err != nil {
					t.Fatal(got.err)
				}
				return
			}
			id = watchRequest(t, peer, instance, localipc.WorkflowView, first)
			page.HeadSeq, page.StateSeq = 13, 12
			sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: page}})
			id = watchSubscribe(t, peer, instance, 12)
			sendFrame(t, peer, localipc.Error{RequestID: id, Code: "cursor_expired"})
			got := wait(t, ctx, done)
			checkCode(t, got.err, "cursor_expired")
			if got.value != 3 || views[0].HeadSeq != 6 || views[0].StateSeq != 4 || len(views[0].Items) != 6 ||
				len(views[0].Items["node/n"].Node.Outputs) != 1 || views[0].Items["pending"].Pending == nil ||
				views[1].HeadSeq != 9 || views[1].StateSeq != 9 || views[2].StateSeq != 12 || len(views[2].Items) != 6 {
				t.Fatalf("views = %+v", views)
			}
			want := map[string]localipc.WorkflowItem{"edge/e": page.Items[0], "graph": page.Items[1], "node/s": page.Items[3],
				"node/n": delta.Changes[0], "state": delta.Changes[2]}
			if !reflect.DeepEqual(views[1].Items, want) {
				t.Fatalf("partial or stale delta: %+v", views[1])
			}
		})
	}
}

func TestWatchWorkflowSeedAttempts(t *testing.T) {
	for _, mode := range []string{"wrong page", "wrong digest", "invalidated input", "wrong port", "wrong size", "renumber", "overwrite", "clear", "remove", "refresh"} {
		t.Run(mode, func(t *testing.T) {
			ctx := testContext(t)
			c, peer := watchClient(t, ctx, nil)
			page := watchSeedPage(2)
			planet, star, state := page.Items[3], page.Items[4], page.Items[6]
			want := 2
			switch mode {
			case "wrong page":
				planet.Node.Inputs[0].AttemptNo = 1
				want = 0
			case "wrong digest":
				planet.Node.Inputs[0].SHA256 = treeA + treeA
				want = 0
			}
			done := async(func() (int, error) {
				calls := 0
				err := c.WatchWorkflow(ctx, "/w", treeA, func(v coreclient.WorkflowSnapshot) error {
					calls++
					if calls > want {
						return context.Canceled
					}
					s := v.Items["node/s"].Node
					if s.AttemptNo != calls+1 || s.OutputAttemptNo != 2 || v.Items["node/n"].Node.Inputs[0].AttemptNo != 2 {
						t.Errorf("unexpected seed at %d: %+v", v.StateSeq, s)
					}
					return nil
				})
				return calls, err
			})
			first := localipc.WorkflowViewParams{Workspace: "/w", TreeID: treeA}
			sendPage := func(params localipc.WorkflowViewParams, p localipc.WorkflowPage) {
				id := watchRequest(t, peer, instance, localipc.WorkflowView, params)
				sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: p}})
			}
			left, right := page, page
			left.Items, left.NextAfterKey, right.Items = page.Items[:4], planet.Key, page.Items[4:]
			sendPage(first, left)
			sendPage(localipc.WorkflowViewParams{Workspace: "/w", TreeID: treeA, HeadSeq: page.HeadSeq, AfterKey: left.NextAfterKey}, right)
			if want != 0 {
				id := watchSubscribe(t, peer, instance, 4)
				sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowSubscribeResult{WorkflowSubscription: localipc.WorkflowSubscription{
					SubscriptionID: id, TreeID: treeA, AfterStateSeq: 4,
				}}})
				delta := func(prev, seq int64, changes ...localipc.WorkflowItem) {
					sendFrame(t, peer, localipc.WorkflowDeltaFrame{SubscriptionID: id, WorkflowDelta: localipc.WorkflowDelta{
						TreeID: treeA, PrevStateSeq: prev, StateSeq: seq, Changes: changes,
					}})
				}
				star.Node.AttemptNo = 3
				state.State.TotalAttempts, state.State.RemainingAttempts = 4, 0
				delta(4, 9, star, state)
				switch mode {
				case "invalidated input":
					planet.Node.Status, planet.Node.Valid, planet.Node.Inputs[0].AttemptNo = workflow.NodeInvalidated, false, 3
					delta(9, 10, planet)
				case "wrong port":
					planet.Node.Inputs[0].OutputPort = "other"
					delta(9, 10, planet)
				case "wrong size":
					planet.Node.Inputs[0].Bytes++
					delta(9, 10, planet)
				case "renumber":
					star.Node.OutputAttemptNo, planet.Node.Inputs[0].AttemptNo = 3, 3
					delta(9, 10, planet, star)
				case "overwrite":
					star.Node.Outputs[0].SHA256 = treeA + treeA
					delta(9, 10, star)
				case "clear":
					star.Node.OutputAttemptNo, star.Node.Outputs, planet.Node.Inputs = 0, nil, nil
					delta(9, 10, planet, star)
				case "remove":
					delta(9, 10, localipc.WorkflowItem{Key: star.Key, Deleted: true})
				case "refresh":
					sendFrame(t, peer, localipc.Error{RequestID: id, Code: "cursor_expired"})
				}
				unsub := watchRequest(t, peer, instance, "unsubscribe", localipc.UnsubscribeParams{SubscriptionID: id})
				sendFrame(t, peer, localipc.Result{RequestID: unsub, Value: localipc.Empty{}})
				if mode == "refresh" {
					page.HeadSeq, page.StateSeq = 11, 10
					star.Node.Outputs[0].SHA256, planet.Node.Inputs[0].SHA256 = treeA+treeA, treeA+treeA
					sendPage(first, page)
				}
			}
			got := wait(t, ctx, done)
			checkCode(t, got.err, "protocol_error")
			if got.value != want {
				t.Fatalf("apply called %d times, want %d", got.value, want)
			}
		})
	}
}

func TestWatchWorkflowFirstSeed(t *testing.T) {
	// Each page is valid in isolation, including when the producer predates
	// the current attempt. Only the previous view limits a first publication.
	page := func(attempt int, status string, producer int) localipc.WorkflowPage {
		p := watchSeedPage(2)
		p.Items[0].Edge.Traversed, p.Items[1].Edge.Traversed = false, false
		p.Items[3].Node = &localipc.WorkflowNode{NodeID: "n", Status: workflow.NodePending, Unmet: true}
		star, state := p.Items[4].Node, p.Items[6].State
		star.AttemptNo, star.Status, star.OutputAttemptNo = attempt, status, producer
		star.RunID = []string{runID, treeB, "dddddddddddddddddddddddddddddddd"}[attempt-1]
		star.AdmissionSeq = []int64{1, 3, 7}[attempt-1]
		if producer == 0 {
			star.Outputs = nil
		}
		state.TotalAttempts, state.RemainingAttempts = attempt, 4-attempt
		if status == workflow.NodeRunning {
			state.RunID, state.CanSeed = star.RunID, producer == 0
			p.Items = slices.Delete(p.Items, 5, 6)
		} else {
			p.Items[5].Pending.RunID = star.RunID
		}
		return p
	}
	for _, tc := range []struct {
		name            string
		before          int
		status          string
		after, producer int
		refresh, accept bool
	}{
		{"earlier producer", 2, workflow.NodeRunning, 2, 1, false, false},
		{"earlier producer on refresh", 2, workflow.NodeRunning, 3, 1, true, false},
		{"failed producer", 2, workflow.NodeFailed, 3, 2, false, false},
		{"settled producer on refresh", 2, workflow.NodeCompleted, 3, 2, true, false},
		{"older empty attempt", 2, workflow.NodeRunning, 1, 0, true, false},
		{"reopened empty attempt", 2, workflow.NodeCancelled, 2, 0, false, false},
		{"current producer", 2, workflow.NodeRunning, 2, 2, false, true},
		{"published during gap", 2, workflow.NodeRunning, 3, 2, true, true},
		{"manual recovery", 1, workflow.NodeFailed, 2, 2, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testContext(t)
			c, peer := watchClient(t, ctx, nil)
			done := async(func() (int, error) {
				calls := 0
				err := c.WatchWorkflow(ctx, "/w", treeA, func(v coreclient.WorkflowSnapshot) error {
					calls++
					if calls == 2 {
						if got := v.Items["node/s"].Node.OutputAttemptNo; got != tc.producer {
							t.Errorf("producer = %d, want %d", got, tc.producer)
						}
						return context.Canceled
					}
					return nil
				})
				return calls, err
			})
			sendPage := func(p localipc.WorkflowPage) {
				id := watchRequest(t, peer, instance, localipc.WorkflowView, localipc.WorkflowViewParams{Workspace: "/w", TreeID: treeA})
				sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: p}})
			}
			sendPage(page(tc.before, tc.status, 0))
			id := watchSubscribe(t, peer, instance, 4)
			next := page(tc.after, workflow.NodeRunning, tc.producer)
			next.HeadSeq, next.StateSeq = 10, 9
			if tc.refresh {
				sendFrame(t, peer, localipc.Error{RequestID: id, Code: "cursor_expired"})
				sendPage(next)
			} else {
				sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowSubscribeResult{WorkflowSubscription: localipc.WorkflowSubscription{
					SubscriptionID: id, TreeID: treeA, AfterStateSeq: 4,
				}}})
				changes := next.Items[4:]
				if tc.status != workflow.NodeRunning {
					changes = slices.Insert(changes, 1, localipc.WorkflowItem{Key: "pending", Deleted: true})
				}
				sendFrame(t, peer, localipc.WorkflowDeltaFrame{SubscriptionID: id, WorkflowDelta: localipc.WorkflowDelta{
					TreeID: treeA, PrevStateSeq: 4, StateSeq: 9, Changes: changes,
				}})
				unsub := watchRequest(t, peer, instance, "unsubscribe", localipc.UnsubscribeParams{SubscriptionID: id})
				sendFrame(t, peer, localipc.Result{RequestID: unsub, Value: localipc.Empty{}})
			}
			got := wait(t, ctx, done)
			if tc.accept {
				if got.value != 2 || got.err != context.Canceled {
					t.Fatal(got)
				}
			} else {
				if got.value != 1 {
					t.Fatalf("applied invalid transition, calls = %d", got.value)
				}
				checkCode(t, got.err, "protocol_error")
			}
		})
	}
}

func TestWatchWorkflowReconnect(t *testing.T) {
	for _, generation := range []string{instance, nextInstance} {
		ctx := testContext(t)
		conn, retry := pipePair(t, ctx)
		c, peer := watchClient(t, ctx, func(context.Context) (net.Conn, error) { return conn, nil })
		done := async(func() ([]coreclient.WorkflowSnapshot, error) {
			var views []coreclient.WorkflowSnapshot
			err := c.WatchWorkflow(ctx, "/w", treeA, func(v coreclient.WorkflowSnapshot) error {
				views = append(views, v)
				return nil
			})
			return views, err
		})
		first := localipc.WorkflowViewParams{Workspace: "/w", TreeID: treeA}
		id := watchRequest(t, peer, instance, localipc.WorkflowView, first)
		sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: watchSeedPage(2)}})
		id = watchSubscribe(t, peer, instance, 4)
		sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowSubscribeResult{WorkflowSubscription: localipc.WorkflowSubscription{
			SubscriptionID: id, TreeID: treeA, AfterStateSeq: 4,
		}}})
		sendFrame(t, peer, localipc.WorkflowDeltaFrame{SubscriptionID: id, WorkflowDelta: localipc.WorkflowDelta{
			TreeID: treeA, PrevStateSeq: 4, StateSeq: 9, Changes: []localipc.WorkflowItem{{Key: "pending", Deleted: true}},
		}})
		_ = peer.Close()
		watchHello(t, retry, generation)
		after, count := int64(9), 2
		if generation != instance {
			id = watchRequest(t, retry, generation, localipc.WorkflowView, first)
			page := watchSeedPage(1)
			page.HeadSeq, page.StateSeq = 14, 11
			sendFrame(t, retry, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: page}})
			after, count = 11, 3
		}
		id = watchSubscribe(t, retry, generation, after)
		sendFrame(t, retry, localipc.Error{RequestID: id, Code: "cursor_ahead"})
		got := wait(t, ctx, done)
		checkCode(t, got.err, "cursor_ahead")
		if len(got.value) != count || got.value[count-1].InstanceID != generation || got.value[count-1].StateSeq != after {
			t.Fatal(got.value)
		}
		expectPipeClosed(t, retry)
	}
}
