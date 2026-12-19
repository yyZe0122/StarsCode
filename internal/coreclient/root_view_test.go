package coreclient_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestRootViewForwardsQuery(t *testing.T) {
	ctx := testContext(t)
	conn, peer := pipePair(t, ctx)
	caps := []string{localipc.GroupCore}
	h := coreclient.Handshake{Capabilities: caps}
	opened := async(func() (*coreclient.Client, error) { return coreclient.Open(ctx, conn, h, nil) })
	if got := readFrame(t, peer); !reflect.DeepEqual(got, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps}) {
		t.Fatalf("hello = %+v", got)
	}
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps, InstanceID: instance})
	ready := wait(t, ctx, opened)
	if ready.err != nil {
		t.Fatal(ready.err)
	}
	client := ready.value
	defer client.Close()

	params := localipc.RootViewParams{Workspace: "/workspace", TreeID: treeA}
	start := func() <-chan outcome[localipc.RootViewResult] {
		return async(func() (localipc.RootViewResult, error) { return client.RootView(ctx, params) })
	}
	result := start()
	req := readRequest(t, peer, localipc.RootView)
	if req.Params != params {
		t.Fatalf("root_view params = %+v, want %+v", req.Params, params)
	}
	want := localipc.RootViewResult{RootView: localipc.RootViewSnapshot{
		TreeID: treeA, TreeKind: localipc.TreeKindAgent, RunID: runID, StartSeq: 4, HeadSeq: 8, State: "completed",
		Selection: localipc.HandoffSelection{
			Driver: "native", Provider: "fixture", Model: "fixture/model", Role: "general",
			RequestedMode: "plan", Mode: "plan", PermissionTier: "plan", PermissionRules: driver.PermissionRuleSummary{SHA256: strings.Repeat("a", 64)}, BackendRef: treeA,
		},
		TreeState: []localipc.TreeNode{{TaskID: treeA, State: "completed"}}, Pending: []localipc.Pending{},
		RootReply: localipc.RootReply{Text: "已完成"},
	}}
	sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: want})
	if got := wait(t, ctx, result); got.err != nil || !reflect.DeepEqual(got.value, want) {
		t.Fatalf("RootView = %+v, %v", got.value, got.err)
	}
	result = start()
	req = readRequest(t, peer, localipc.RootView)
	sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: "run_unresolved"})
	checkCode(t, wait(t, ctx, result).err, "run_unresolved")
}

func TestRootViewClientRequiresCoreBeforeBusinessFrames(t *testing.T) {
	ctx := testContext(t)
	conn, peer := pipePair(t, ctx)
	h := coreclient.Handshake{Capabilities: []string{localipc.GroupCore}}
	done := async(func() (*coreclient.Client, error) { return coreclient.Open(ctx, conn, h, nil) })
	if got := readFrame(t, peer); !reflect.DeepEqual(got, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: h.Capabilities}) {
		t.Fatalf("hello = %+v", got)
	}
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, InstanceID: instance})
	result := wait(t, ctx, done)
	if result.value != nil {
		_ = result.value.Close()
		t.Fatalf("accepted a peer without core: %v", result.err)
	}
	checkCode(t, result.err, "unsupported_command")
	expectPipeClosed(t, peer)
}
