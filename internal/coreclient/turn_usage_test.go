package coreclient_test

import (
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestTurnUsageResponsesStayBoundToTheirQuery(t *testing.T) {
	ctx := testContext(t)
	c, peer := openProfileUsePeer(t, ctx, []string{localipc.GroupCore, localipc.GroupProfiles})
	query := func(head int64) (<-chan outcome[localipc.TurnUsageResult], string) {
		t.Helper()
		p := localipc.TurnUsageParams{Workspace: "/private/project", TreeID: treeA, RunID: runID, HeadSeq: head}
		done := async(func() (localipc.TurnUsageResult, error) { return c.TurnUsage(ctx, p) })
		req := readRequest(t, peer, localipc.TurnUsage)
		if req.Params != p {
			t.Fatalf("unexpected request: %+v", req.Params)
		}
		return done, req.RequestID
	}
	reply := func(head int64) localipc.TurnUsageResult {
		s := localipc.TurnUsageSelection{Driver: "native", ProviderID: "test", ModelRef: "test/key", Role: "general"}
		return localipc.TurnUsageResult{TurnUsage: localipc.TurnUsagePage{
			TreeID: treeA, RunID: runID, StartSeq: 1, HeadSeq: head, State: "running", Selection: s,
			Rows: []localipc.TurnUsageRow{{TaskID: treeA, AdmissionSeq: 1, StartSeq: 1, Selection: &s, Scope: "primary"}},
		}}
	}
	early, first := query(1)
	late, second := query(3)
	sendFrame(t, peer, localipc.Result{RequestID: second, Value: reply(3)})
	sendFrame(t, peer, localipc.Result{RequestID: first, Value: reply(1)})
	for head, done := range map[int64]<-chan outcome[localipc.TurnUsageResult]{1: early, 3: late} {
		if got := wait(t, ctx, done); got.err != nil || got.value.TurnUsage.HeadSeq != head {
			t.Fatalf("reply at %d: %+v %v", head, got.value, got.err)
		}
	}
	for _, value := range []any{reply(2), localipc.Empty{}} {
		done, id := query(3)
		sendFrame(t, peer, localipc.Result{RequestID: id, Value: value})
		checkCode(t, wait(t, ctx, done).err, "protocol_error")
	}
	done, id := query(2)
	sendFrame(t, peer, localipc.Error{RequestID: id, Code: "storage_error", Detail: "PRIVATE"})
	got := wait(t, ctx, done)
	checkCode(t, got.err, "storage_error")
	if strings.Contains(got.err.Error(), "PRIVATE") {
		t.Fatal("peer detail escaped")
	}
}
