package coreclient_test

import (
	"context"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestToolCallNegotiationAndReconnect(t *testing.T) {
	const old = localipc.CodeUnsupportedCommand
	for _, tc := range []struct{ name, handoff, tool string }{
		{"both", "", ""}, {"old", old, old}, {"handoff only", "", old}, {"tools only", old, ""}, {"invalid reply", "", "protocol_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testContext(t)
			h := coreclient.Handshake{Capabilities: []string{localipc.GroupCore}, OptionalCapabilities: []string{localipc.GroupProfiles},
				NegotiateHandoff: true, NegotiateToolCalls: true}
			var client *coreclient.Client
			for iteration := range 2 {
				conn, peer := pipePair(t, ctx)
				done := async(func() (*coreclient.Client, error) {
					if iteration == 0 {
						return coreclient.Open(ctx, conn, h, nil)
					}
					return client.Reconnect(ctx, func(context.Context) (net.Conn, error) { return conn, nil })
				})
				handoffProbe(t, peer, tc.handoff, true)
				req := readRequest(t, peer, localipc.ToolCallCapabilities)
				if req.Params != (localipc.ToolCallCapabilitiesParams{Version: 1}) {
					t.Fatalf("unexpected tool probe %+v", req)
				}
				code := tc.tool
				if iteration == 1 {
					if code == "" {
						code = old
					} else {
						code = ""
					}
				}
				if code != "" {
					sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code})
				} else {
					sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.ToolCallCapabilitiesResult{Version: 1}})
				}
				r := wait(t, ctx, done)
				if code == "protocol_error" {
					if r.err == nil || r.value != nil {
						t.Fatal("unexpected probe error was treated as a downgrade")
					}
					expectPipeClosed(t, peer)
					return
				}
				if r.err != nil || r.value.ToolCallsNegotiated() != (code == "") || r.value.HandoffNegotiated() != (tc.handoff == "") {
					t.Fatalf("wrong connection grants, iteration %d, err %v", iteration, r.err)
				}
				client = r.value
				t.Cleanup(func() { _ = r.value.Close() })
				checkToolHistoryGrant(t, ctx, client, peer, code == "")
			}
		})
	}
}

func checkToolHistoryGrant(t *testing.T, ctx context.Context, c *coreclient.Client, peer net.Conn, enabled bool) {
	t.Helper()
	for _, linked := range []bool{false, true} {
		p := localipc.RootHistoryParams{Workspace: "/work", TreeID: treeA, HeadSeq: 2, AfterSeq: new(int64), ToolCalls: !enabled}
		done := async(func() (localipc.RootHistoryResult, error) { return c.RootHistory(ctx, p) })
		req := readRequest(t, peer, localipc.RootHistory)
		if req.Params.(localipc.RootHistoryParams).ToolCalls {
			t.Fatal("grant sent as a request parameter")
		}
		record := localipc.RootHistoryRecord{Seq: 2, At: "2026-01-01T00:00:00Z", RunID: treeA, Type: "tool_start", Tool: "read"}
		if linked {
			record.ToolCallSeq = 2
		}
		sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.RootHistoryResult{RootHistory: localipc.RootHistoryPage{
			TreeID: treeA, HeadSeq: 2, NextBeforeSeq: 1, NextAfterSeq: 2, Records: []localipc.RootHistoryRecord{record},
		}}})
		got := wait(t, ctx, done)
		if linked && !enabled {
			checkCode(t, got.err, "protocol_error")
		} else if got.err != nil || got.value.RootHistory.Records[0].ToolCallSeq != record.ToolCallSeq {
			t.Fatalf("history grant=%v linked=%v, err %v", enabled, linked, got.err)
		}
	}
}
