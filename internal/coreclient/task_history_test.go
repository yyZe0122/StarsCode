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

func openHistoryPeer(t *testing.T, ctx context.Context, minor uint32, granted ...string) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	caps := []string{localipc.ModelFallbackNotice, localipc.RootHistory, localipc.TaskHistory}
	open := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, coreclient.Handshake{MinMinor: 6, MaxMinor: 7, OptionalCapabilities: caps},
			func(context.Context) (net.Conn, error) {
				t.Error("history query attempted recovery")
				return nil, net.ErrClosed
			})
	})
	if hello := readFrame(t, peer); !reflect.DeepEqual(hello, localipc.Hello{Major: 1, Minor: 7, Capabilities: caps}) {
		t.Fatalf("unexpected hello: %#v", hello)
	}
	sendFrame(t, peer, localipc.HelloAck{Major: 1, Minor: minor, InstanceID: instance, Capabilities: granted})
	ready := wait(t, ctx, open)
	if ready.err != nil {
		t.Fatal(ready.err)
	}
	t.Cleanup(func() { _ = ready.value.Close() })
	return ready.value, peer
}

func TestHistoryClientGatesBeforeWriting(t *testing.T) {
	for _, tc := range []struct {
		minor uint32
		grant []string
	}{
		{6, []string{localipc.TaskHistory, localipc.RootHistory, localipc.ModelFallbackNotice}},
		{7, []string{localipc.RootHistory}},
		{7, []string{localipc.TaskHistory}},
	} {
		ctx := testContext(t)
		client, peer := openHistoryPeer(t, ctx, tc.minor, tc.grant...)
		if slices.Contains(client.Negotiated().Capabilities, localipc.ModelFallbackNotice) {
			t.Fatal("unexpected model_fallback_notice grant")
		}
		_, err := client.RootHistory(ctx, localipc.RootHistoryParams{IncludeInput: true, Workspace: "\xff"})
		checkCode(t, err, "unsupported_command")
		if tc.minor < 7 || !slices.Contains(tc.grant, localipc.TaskHistory) {
			if slices.Contains(client.Negotiated().Capabilities, localipc.TaskHistory) {
				t.Fatal("weak peer granted task_history")
			}
			_, err = client.TaskHistory(ctx, localipc.TaskHistoryParams{Workspace: "\xff"})
			checkCode(t, err, "unsupported_command")
			_, err = client.HistoryInputRead(ctx, localipc.HistoryInputReadParams{Offset: -1})
			checkCode(t, err, "unsupported_command")
		}
		_ = client.Close()
		expectPipeClosed(t, peer)
	}
}

func TestHistoryClientConcurrentQueriesAndResponseBinding(t *testing.T) {
	ctx := testContext(t)
	client, peer := openHistoryPeer(t, ctx, 7, localipc.TaskHistory, localipc.RootHistory, localipc.ModelFallbackNotice)
	const at = "2026-01-01T00:00:00Z"
	tp := localipc.TaskHistoryParams{Workspace: "/work", TreeID: treeA, TaskID: treeB, HeadSeq: 12,
		AdmissionSeq: new(int64(3)), AfterSeq: new(int64(2))}
	ip := localipc.HistoryInputReadParams{Workspace: "/work", TreeID: treeA, RunID: runID, TaskID: treeB,
		HeadSeq: 12, AdmissionSeq: 3, Offset: 42}
	rp := localipc.RootHistoryParams{Workspace: "/work", TreeID: treeA, HeadSeq: 12, IncludeInput: true}
	task := localipc.TaskHistoryResult{TaskHistory: localipc.TaskHistoryPage{
		TreeID: treeA, TaskID: treeB, HeadSeq: 12, AdmissionSeq: new(int64(3)), NextBeforeSeq: 3, NextAfterSeq: 12,
		Records: []localipc.TaskHistoryRecord{{Seq: 3, At: at, RunID: runID, AdmissionSeq: 3, Type: "task.admitted",
			Input: &localipc.HistoryInput{Kind: "delegation", State: "recorded", Bytes: 9000}}},
	}}
	chunk := localipc.HistoryInputReadResult{Text: "界", NextOffset: 45}
	root := localipc.RootHistoryResult{RootHistory: localipc.RootHistoryPage{
		TreeID: treeA, HeadSeq: 12, NextBeforeSeq: 1, NextAfterSeq: 12,
		Records: []localipc.RootHistoryRecord{{Seq: 1, At: at, RunID: runID, Type: "run.started",
			Input: &localipc.HistoryInput{Kind: "user", State: "recorded", Bytes: 3, Text: "问"}}},
	}}
	task.TaskHistory.Records = append(task.TaskHistory.Records, localipc.TaskHistoryRecord{
		Seq: 4, At: at, RunID: runID, AdmissionSeq: 3, Type: "model_fallback", Text: "local",
	})
	root.RootHistory.Records = append(root.RootHistory.Records, localipc.RootHistoryRecord{
		Seq: 2, At: at, RunID: runID, Type: "model_fallback", Text: "session",
	})
	taskQuery := func() (localipc.TaskHistoryResult, error) { return client.TaskHistory(ctx, tp) }
	inputQuery := func() (localipc.HistoryInputReadResult, error) { return client.HistoryInputRead(ctx, ip) }
	rootQuery := func() (localipc.RootHistoryResult, error) { return client.RootHistory(ctx, rp) }
	taskDone := async(taskQuery)
	tr := readRequest(t, peer, localipc.TaskHistory)
	inputDone := async(inputQuery)
	ir := readRequest(t, peer, localipc.HistoryInputRead)
	rootDone := async(rootQuery)
	rr := readRequest(t, peer, localipc.RootHistory)
	if !reflect.DeepEqual(tr.Params, tp) || ir.Params != ip || !reflect.DeepEqual(rr.Params, rp) {
		t.Fatal("wrong typed history requests")
	}
	sendFrame(t, peer, localipc.Result{RequestID: rr.RequestID, Value: root})
	sendFrame(t, peer, localipc.Result{RequestID: ir.RequestID, Value: chunk})
	sendFrame(t, peer, localipc.Result{RequestID: tr.RequestID, Value: task})
	if got := wait(t, ctx, taskDone); got.err != nil || !reflect.DeepEqual(got.value, task) {
		t.Fatalf("task history = %+v", got)
	}
	if got := wait(t, ctx, inputDone); got.err != nil || got.value != chunk {
		t.Fatalf("input chunk = %+v", got)
	}
	if got := wait(t, ctx, rootDone); got.err != nil || !reflect.DeepEqual(got.value, root) {
		t.Fatalf("enhanced root history = %+v", got)
	}

	task.TaskHistory.AdmissionSeq = nil
	taskDone = async(taskQuery)
	tr = readRequest(t, peer, localipc.TaskHistory)
	sendFrame(t, peer, localipc.Result{RequestID: tr.RequestID, Value: task})
	if bad := wait(t, ctx, taskDone); checkCode(t, bad.err, "protocol_error").Detail != "" || len(bad.value.TaskHistory.Records) != 0 {
		t.Fatal("accepted a mismatched admission filter")
	}
	chunk.NextOffset++
	inputDone = async(inputQuery)
	ir = readRequest(t, peer, localipc.HistoryInputRead)
	sendFrame(t, peer, localipc.Result{RequestID: ir.RequestID, Value: chunk})
	if bad := wait(t, ctx, inputDone); checkCode(t, bad.err, "protocol_error").Detail != "" || bad.value.Text != "" {
		t.Fatal("accepted input at the wrong byte offset")
	}
	root.RootHistory.TreeID = treeB
	rootDone = async(rootQuery)
	rr = readRequest(t, peer, localipc.RootHistory)
	sendFrame(t, peer, localipc.Result{RequestID: rr.RequestID, Value: root})
	if bad := wait(t, ctx, rootDone); checkCode(t, bad.err, "protocol_error").Detail != "" || len(bad.value.RootHistory.Records) != 0 {
		t.Fatal("accepted input from another tree")
	}
}

func TestHistoryClientRejectsUnrequestedRootInput(t *testing.T) {
	ctx := testContext(t)
	c, peer := openHistoryPeer(t, ctx, 7, localipc.RootHistory, localipc.TaskHistory)
	done := async(func() (localipc.RootHistoryResult, error) {
		return c.RootHistory(ctx, localipc.RootHistoryParams{Workspace: "/work", TreeID: treeA, HeadSeq: 1})
	})
	req := readRequest(t, peer, localipc.RootHistory)
	sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.RootHistoryResult{
		RootHistory: localipc.RootHistoryPage{TreeID: treeA, HeadSeq: 1, NextBeforeSeq: 1, NextAfterSeq: 1,
			Records: []localipc.RootHistoryRecord{{Seq: 1, At: "2026-01-01T00:00:00Z", RunID: runID, Type: "run.started",
				Input: &localipc.HistoryInput{Kind: "user", State: "recorded", Bytes: 7, Text: "private"}}}},
	}})
	if bad := wait(t, ctx, done); checkCode(t, bad.err, "protocol_error").Detail != "" || len(bad.value.RootHistory.Records) != 0 {
		t.Fatal("unrequested input exposed")
	}
}

func TestHistoryClientPrivateErrorsAndNoReplay(t *testing.T) {
	ctx := testContext(t)
	c, peer := openHistoryPeer(t, ctx, 7, localipc.TaskHistory, localipc.RootHistory)
	rp := localipc.RootHistoryParams{Workspace: "/work", TreeID: treeA, HeadSeq: 2}
	for _, include := range []bool{false, true} {
		rp.IncludeInput = include
		done := async(func() (localipc.RootHistoryResult, error) { return c.RootHistory(ctx, rp) })
		req := readRequest(t, peer, localipc.RootHistory)
		sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: "storage_error", Detail: "detail"})
		got := checkCode(t, wait(t, ctx, done).err, "storage_error")
		if include && got.Detail != "" || !include && got.Detail != "detail" {
			t.Fatal("incorrect root history diagnostic scope")
		}
	}
	query := func() (localipc.HistoryInputReadResult, error) {
		return c.HistoryInputRead(ctx, localipc.HistoryInputReadParams{
			Workspace: "/work", TreeID: treeA, TaskID: treeB, RunID: runID, HeadSeq: 2, AdmissionSeq: 2})
	}
	for code, want := range map[string]string{"private-marker": "command_failed", "invalid_cursor": "invalid_cursor"} {
		done := async(query)
		req := readRequest(t, peer, localipc.HistoryInputRead)
		sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code, Detail: "private"})
		if got := wait(t, ctx, done); got.err != (localipc.Error{RequestID: req.RequestID, Code: want}) {
			t.Fatalf("unsafe error: %v", got.err)
		}
	}
	done := async(query)
	readRequest(t, peer, localipc.HistoryInputRead)
	_ = peer.Close()
	if got := wait(t, ctx, done); got.err == nil || got.value.Text != "" {
		t.Fatal("successful query after disconnect")
	}
}
