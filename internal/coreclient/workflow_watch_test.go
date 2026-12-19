package coreclient_test

import (
	"context"
	"net"
	"reflect"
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
		sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowViewResult{WorkflowView: watchPage()}})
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
			page := watchPage()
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
