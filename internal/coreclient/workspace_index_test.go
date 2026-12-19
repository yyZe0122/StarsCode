package coreclient_test

import (
	"context"
	"net"
	"reflect"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func openWorkspaceIndexPeer(t *testing.T, ctx context.Context, minor uint32, grant []string, redial coreclient.Redial) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	caps := []string{localipc.GroupCore}
	h := coreclient.Handshake{OptionalCapabilities: caps}
	opened := async(func() (*coreclient.Client, error) { return coreclient.Open(ctx, conn, h, redial) })
	if got := readFrame(t, peer); !reflect.DeepEqual(got, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps}) {
		t.Fatalf("unexpected hello: %+v", got)
	}
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: grant, InstanceID: instance})
	ready := wait(t, ctx, opened)
	if ready.err != nil {
		t.Fatal(ready.err)
	}
	t.Cleanup(func() { _ = ready.value.Close() })
	return ready.value, peer
}

func TestWorkspaceIndexMissingCapabilityWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		minor uint32
		grant []string
	}{
		{7, nil},
	} {
		ctx := testContext(t)
		client, peer := openWorkspaceIndexPeer(t, ctx, tc.minor, tc.grant, nil)
		if slices.Contains(client.Negotiated().Capabilities, localipc.GroupCore) {
			t.Fatal("accepted workspace_index from a weak peer")
		}
		_, err := client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{Limit: -1})
		checkCode(t, err, "unsupported_command")
		_, err = client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: "\xff"})
		checkCode(t, err, "unsupported_command")
		_ = client.Close()
		expectPipeClosed(t, peer)
	}
}

func TestWorkspaceIndexTypedPagesAndRequestBounds(t *testing.T) {
	ctx := testContext(t)
	client, peer := openWorkspaceIndexPeer(t, ctx, 7, []string{localipc.GroupCore}, nil)
	const at = "2026-01-01T00:00:00Z"
	wp := localipc.ListWorkspacesParams{AfterKey: treeA + treeA, Limit: 1}
	sp := localipc.ListSessionsParams{Workspace: "/项目", AfterID: treeA, Limit: 1}
	w := localipc.WorkspaceSummary{WorkspaceKey: treeB + treeB, Workspace: sp.Workspace, TreeCount: 52, UpdatedAt: at}
	s := localipc.SessionSummary{TreeID: treeB, TreeKind: localipc.TreeKindWorkflow, Title: "标题", UpdatedAt: at, HeadSeq: 9007199254740993}
	w.ProjectID, w.ProjectRoot = w.WorkspaceKey, w.Workspace
	s.Agent, s.State, s.WorkspaceProject = "native", "completed", w.WorkspaceProject
	workspaces := localipc.ListWorkspacesResult{Workspaces: []localipc.WorkspaceSummary{w}, Partial: true}
	sessions := localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{s}, Truncated: true, NextAfterID: treeB}
	queryWorkspaces := func() (localipc.ListWorkspacesResult, error) { return client.ListWorkspaces(ctx, wp) }
	querySessions := func() (localipc.ListSessionsResult, error) { return client.ListSessions(ctx, sp) }
	wsDone := async(queryWorkspaces)
	wReq := readRequest(t, peer, localipc.ListWorkspaces)
	ssDone := async(querySessions)
	sReq := readRequest(t, peer, localipc.ListSessions)
	if wReq.Params != wp || sReq.Params != sp || wReq.RequestID == sReq.RequestID {
		t.Fatalf("unexpected requests: %+v, %+v", wReq, sReq)
	}
	sendFrame(t, peer, localipc.Result{RequestID: sReq.RequestID, Value: sessions})
	sendFrame(t, peer, localipc.Result{RequestID: wReq.RequestID, Value: workspaces})
	if got := wait(t, ctx, wsDone); got.err != nil || !reflect.DeepEqual(got.value, workspaces) {
		t.Fatalf("ListWorkspaces = %+v", got)
	}
	if got := wait(t, ctx, ssDone); got.err != nil || !reflect.DeepEqual(got.value, sessions) {
		t.Fatalf("ListSessions = %+v", got)
	}

	w.WorkspaceKey, w.ProjectID = wp.AfterKey, wp.AfterKey
	s2 := s
	s2.TreeID = runID
	for _, value := range []any{sessions, localipc.ListWorkspacesResult{Workspaces: []localipc.WorkspaceSummary{w}}} {
		done := async(queryWorkspaces)
		req := readRequest(t, peer, localipc.ListWorkspaces)
		sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: value})
		got := wait(t, ctx, done)
		if checkCode(t, got.err, "protocol_error").Detail != "" || len(got.value.Workspaces) != 0 {
			t.Fatal("returned a wrong-type or repeated page")
		}
	}
	done := async(querySessions)
	req := readRequest(t, peer, localipc.ListSessions)
	sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.ListSessionsResult{Sessions: []localipc.SessionSummary{s, s2}}})
	if got := wait(t, ctx, done); checkCode(t, got.err, "protocol_error").Detail != "" || len(got.value.Sessions) != 0 {
		t.Fatal("returned an over-limit page")
	}
}

func TestWorkspaceIndexPrivateErrorsAndNoRedial(t *testing.T) {
	ctx := testContext(t)
	client, peer := openWorkspaceIndexPeer(t, ctx, 7, []string{localipc.GroupCore}, func(context.Context) (net.Conn, error) {
		t.Error("read-only query attempted recovery")
		return nil, net.ErrClosed
	})
	query := func() (localipc.ListSessionsResult, error) {
		return client.ListSessions(ctx, localipc.ListSessionsParams{Workspace: "/工作区"})
	}
	for code, want := range map[string]string{"private-marker": "command_failed", "storage_error": "storage_error"} {
		done := async(query)
		req := readRequest(t, peer, localipc.ListSessions)
		if req.Params != (localipc.ListSessionsParams{Workspace: "/工作区", Limit: 50}) {
			t.Fatalf("unexpected default params: %#v", req.Params)
		}
		sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code, Detail: "private /工作区"})
		if got := wait(t, ctx, done); got.err != (localipc.Error{RequestID: req.RequestID, Code: want}) {
			t.Fatalf("unsafe error: %v", got.err)
		}
	}
	done := async(query)
	readRequest(t, peer, localipc.ListSessions)
	_ = peer.Close()
	if got := wait(t, ctx, done); got.err == nil || len(got.value.Sessions) != 0 {
		t.Fatal("successful query after disconnect")
	}
}
