package coreclient_test

import (
	"context"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestStarsSessionWriteOnceAndReceipt(t *testing.T) {
	for _, tc := range []struct {
		method string
		params any
	}{
		{localipc.SetRootPinned, localipc.SetRootPinnedParams{Workspace: "/w", TreeID: treeA, BaseHeadSeq: 3, Pinned: true}},
		{localipc.SetRootArchived, localipc.SetRootArchivedParams{Workspace: "/w", TreeID: treeA, BaseHeadSeq: 4, Archived: true}},
		{localipc.DeleteRoot, localipc.DeleteRootParams{Workspace: "/w", TreeID: treeA, BaseHeadSeq: 5}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			ctx := testContext(t)
			c, peer := watchClient(t, ctx, func(context.Context) (net.Conn, error) {
				t.Error("lost write triggered an implicit redial")
				return nil, net.ErrClosed
			})
			done := async(func() (localipc.GetCommandReceiptParams, error) { return c.ManageStarsSessionOnce(ctx, tc.params) })
			id := watchRequest(t, peer, instance, tc.method, tc.params)
			_ = peer.Close()
			got := wait(t, ctx, done)
			want := localipc.GetCommandReceiptParams{OriginInstance: instance, Method: tc.method, RequestID: id}
			if got.value != want || checkCode(t, got.err, "run_unresolved").RequestID != id {
				t.Fatal("lost write identity", got)
			}

			next, replacement := watchClient(t, ctx, nil)
			for _, kind := range []string{"pending", "wrong result", "wrong id", "wrong error", "unknown", "done"} {
				check := async(func() (bool, error) { return true, next.CheckStarsSessionWrite(ctx, want) })
				req := watchRequest(t, replacement, instance, localipc.GetCommandReceipt, want)
				r := localipc.CommandReceipt{State: kind}
				if kind != "pending" && kind != "unknown" {
					var frame localipc.Frame = localipc.Result{RequestID: id, Value: localipc.Empty{}}
					switch kind {
					case "wrong result":
						frame = localipc.Result{RequestID: id, Value: localipc.StatusResult{State: "completed"}}
					case "wrong id":
						frame = localipc.Result{RequestID: req, Value: localipc.Empty{}}
					case "wrong error":
						frame = localipc.Error{RequestID: id, Code: "invalid_result"}
					}
					raw, err := localipc.EncodeFrame(frame)
					if err != nil {
						t.Fatal(err)
					}
					r = localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}
				}
				sendFrame(t, replacement, localipc.Result{RequestID: req, Value: localipc.GetCommandReceiptResult{CommandReceipt: r}})
				result := wait(t, ctx, check)
				if kind == "done" {
					if result.err != nil {
						t.Fatal(result.err)
					}
				} else if checkCode(t, result.err, "run_unresolved").RequestID != id {
					t.Fatal("accepted mismatched receipt", result)
				}
			}
		})
	}
}

func TestStarsSessionGateAndRefusal(t *testing.T) {
	ctx := testContext(t)
	c, peer := openWorkspaceIndexPeer(t, ctx, localipc.ProtocolMinor, []string{localipc.GroupCore}, nil)
	if _, err := c.ManageStarsSessionOnce(ctx, deleteTarget); checkCode(t, err, "unsupported_command").Detail != "" {
		t.Fatal("exposed diagnostic")
	}
	_ = c.Close()
	expectPipeClosed(t, peer)
	c, peer = watchClient(t, ctx, nil)
	got := async(func() (localipc.GetCommandReceiptParams, error) { return c.ManageStarsSessionOnce(ctx, deleteTarget) })
	id := watchRequest(t, peer, instance, localipc.DeleteRoot, deleteTarget)
	sendFrame(t, peer, localipc.Error{RequestID: id, Code: "head_conflict", Detail: "private-marker"})
	if r := wait(t, ctx, got); r.err != (localipc.Error{RequestID: id, Code: "head_conflict"}) {
		t.Fatal("unsafe reply", r)
	}
}
