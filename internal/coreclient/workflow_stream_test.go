package coreclient_test

import (
	"errors"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestWorkflowStreamAppliesWholeDeltaBeforeAdvancing(t *testing.T) {
	ctx := testContext(t)
	conn, peer := pipePair(t, ctx)
	caps := []string{localipc.GroupWorkflows}
	open := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: caps}, nil)
	})
	readFrame(t, peer)
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, InstanceID: instance, Capabilities: caps})
	opened := wait(t, ctx, open)
	if opened.err != nil {
		t.Fatal(opened.err)
	}
	c := opened.value
	defer c.Close()
	for _, mode := range []string{"expired", "gap", "apply"} {
		subscribe := async(func() (*coreclient.WorkflowSubscription, error) {
			return c.WorkflowSubscribe(ctx, localipc.WorkflowSubscribeParams{Workspace: "/w", TreeID: treeA, AfterStateSeq: 4})
		})
		id := readRequest(t, peer, localipc.WorkflowSubscribe).RequestID
		sendFrame(t, peer, localipc.Result{RequestID: id, Value: localipc.WorkflowSubscribeResult{WorkflowSubscription: localipc.WorkflowSubscription{
			SubscriptionID: id, TreeID: treeA, AfterStateSeq: 4,
		}}})
		d := localipc.WorkflowDelta{TreeID: treeA, PrevStateSeq: 4, StateSeq: 9, Changes: []localipc.WorkflowItem{
			{Key: "pending", Deleted: true}, {Key: "state", State: &localipc.WorkflowState{Terminated: true}},
		}}
		if mode == "gap" {
			d.PrevStateSeq = 5
		}
		sendFrame(t, peer, localipc.WorkflowDeltaFrame{SubscriptionID: id, WorkflowDelta: d})
		if mode == "expired" {
			sendFrame(t, peer, localipc.Error{RequestID: id, Code: "cursor_expired", Detail: "private"})
		}
		got := wait(t, ctx, subscribe)
		if got.err != nil {
			t.Fatal(got.err)
		}
		sub := got.value
		failed := errors.New("apply failed")
		apply := func(d localipc.WorkflowDelta) error {
			if mode == "gap" || sub.LastApplied() != 4 || len(d.Changes) != 2 || !d.Changes[0].Deleted || !d.Changes[1].State.Terminated {
				t.Fatal("partial or discontinuous update")
			}
			if mode == "apply" {
				return failed
			}
			return nil
		}
		err := sub.Next(ctx, apply)
		if mode == "expired" {
			if err != nil || sub.LastApplied() != 9 {
				t.Fatal(err, sub.LastApplied())
			}
			if e := checkCode(t, sub.Next(ctx, apply), "cursor_expired"); e.Detail != "" {
				t.Fatal(e)
			}
		} else if sub.LastApplied() != 4 || mode == "apply" && err != failed {
			t.Fatal("advanced past rejected delta", err)
		} else if mode == "gap" {
			checkCode(t, err, "cursor_expired")
		}
	}
}
