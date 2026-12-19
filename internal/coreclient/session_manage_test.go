package coreclient_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

var renameTarget = localipc.RenameRootParams{
	Workspace: "/工作区", TreeID: treeA, BaseHeadSeq: 9007199254740993, Title: " 同名🌟  ",
}

var deleteTarget = localipc.DeleteRootParams{
	Workspace: "/工作区", TreeID: treeA, BaseHeadSeq: 9007199254740993,
}

func TestSessionManageClientGatesAndReceipts(t *testing.T) {
	caps := []string{localipc.GroupCore}
	for _, tc := range []struct {
		name  string
		minor uint32
		grant []string
	}{

		{"missing capability", 7, nil},
		{"negotiated", 7, caps},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testContext(t)
			conn, peer := pipePair(t, ctx)
			h := coreclient.Handshake{OptionalCapabilities: caps}
			opened := async(func() (*coreclient.Client, error) { return coreclient.Open(ctx, conn, h, nil) })
			if hello := readFrame(t, peer).(localipc.Hello); hello.Minor != localipc.ProtocolMinor || !slices.Equal(hello.Capabilities, caps) {
				t.Fatalf("unexpected offer: %+v", hello)
			}
			sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: tc.grant, InstanceID: instance})
			ready := wait(t, ctx, opened)
			if ready.err != nil {
				t.Fatal(ready.err)
			}
			c := ready.value
			defer c.Close()
			if len(tc.grant) == 0 {
				if slices.Contains(c.Negotiated().Capabilities, localipc.GroupCore) {
					t.Fatal("accepted session_manage from a weak peer")
				}
				if next, err := c.RenameRoot(ctx, localipc.RenameRootParams{}); next != nil || checkCode(t, err, "unsupported_command").Detail != "" {
					t.Fatal("ungated rename")
				}
				if next, err := c.DeleteRoot(ctx, localipc.DeleteRootParams{}); next != nil || checkCode(t, err, "unsupported_command").Detail != "" {
					t.Fatal("ungated deletion")
				}
				_ = c.Close()
				expectPipeClosed(t, peer)
				return
			}

			var previous string
			for _, tree := range []string{treeA, treeB} {
				p := renameTarget
				p.TreeID = tree
				done := async(func() (*coreclient.Client, error) { return c.RenameRoot(ctx, p) })
				req := readRequest(t, peer, "rename_root")
				if req.Params != p || req.RequestID == previous {
					t.Fatal("duplicate titles must preserve the target and exact text of each request")
				}
				previous = req.RequestID
				sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
				if got := wait(t, ctx, done); got.err != nil || got.value != c {
					t.Fatalf("rename receipt = %+v", got)
				}
			}
			for _, code := range []string{"run_busy", "run_unresolved", "head_conflict", "delete_incomplete", "invalid_workspace", "not_found",
				"invalid_title", "storage_error", "core_closing", "request_id_conflict", "idempotency_full", "private-marker"} {
				method := "delete_root"
				if code == "invalid_title" {
					method = "rename_root"
				}
				done := async(func() (*coreclient.Client, error) {
					if method == "rename_root" {
						return c.RenameRoot(ctx, renameTarget)
					}
					return c.DeleteRoot(ctx, deleteTarget)
				})
				req := readRequest(t, peer, method)
				if req.RequestID == previous {
					t.Fatal("fresh write reused an ID")
				}
				previous = req.RequestID
				sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code, Detail: renameTarget.Workspace + renameTarget.Title})
				want := code
				if code == "private-marker" {
					want = "command_failed"
				}
				if got := wait(t, ctx, done); got.value != nil || got.err != (localipc.Error{RequestID: req.RequestID, Code: want}) {
					t.Fatalf("unsafe or incorrect %s error: %+v", method, got)
				}
			}
			done := async(func() (*coreclient.Client, error) { return c.DeleteRoot(ctx, deleteTarget) })
			req := readRequest(t, peer, "delete_root")
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.StatusResult{State: "private-marker"}})
			if got := wait(t, ctx, done); got.value != nil || got.err != (localipc.Error{RequestID: req.RequestID, Code: "protocol_error"}) {
				t.Fatalf("accepted a non-empty receipt: %+v", got)
			}
		})
	}
}

type sessionReceiptHost struct{ receiptHost }

func (h *sessionReceiptHost) RenameRoot(context.Context, localipc.RenameRootParams) error {
	return h.execute()
}

func (h *sessionReceiptHost) DeleteRoot(context.Context, localipc.DeleteRootParams) error {
	return h.execute()
}

func TestSessionManageRecoversOnlyOriginalReceipt(t *testing.T) {
	for _, method := range []string{localipc.RenameRoot, localipc.DeleteRoot} {
		for _, tc := range []struct {
			name, retryID, code string
			sends               int
		}{
			{"same instance", instance, "", 2},
			{"changed instance", nextInstance, "instance_changed", 1},
			{"redial failed", "", "run_unresolved", 1},
			{"both receipts lost", instance, "run_unresolved", 2},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				ctx := testContext(t)
				host := &sessionReceiptHost{}
				caps := []string{localipc.GroupCore}
				server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
				if err != nil {
					t.Fatal(err)
				}
				capture := &capturedWrites{}
				handshake := coreclient.Handshake{OptionalCapabilities: caps}
				c, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), handshake, func(ctx context.Context) (net.Conn, error) {
					if tc.retryID == "" {
						return nil, errors.New("dial failure " + renameTarget.Workspace + renameTarget.Title)
					}
					retry := server
					if tc.retryID != instance {
						var err error
						retry, err = localipc.NewServer(tc.retryID, localipc.ModePersistent, caps, host, ipcTestStore(t))
						if err != nil {
							return nil, err
						}
					}
					return receiptPipe(t, ctx, retry, capture, tc.sends == 2 && tc.code != ""), nil
				})
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				var next *coreclient.Client
				var params any
				if method == localipc.RenameRoot {
					params = renameTarget
					next, err = c.RenameRoot(ctx, renameTarget)
				} else {
					params = deleteTarget
					next, err = c.DeleteRoot(ctx, deleteTarget)
				}
				if next != nil {
					defer next.Close()
				}
				if host.executions.Load() != 1 || len(capture.requests) != tc.sends {
					t.Fatalf("executions = %d, sends = %d", host.executions.Load(), len(capture.requests))
				}
				if tc.retryID != "" && (len(capture.hellos) != 2 || !bytes.Equal(capture.hellos[0], capture.hellos[1])) {
					t.Fatal("recovery changed the original handshake")
				}
				req := mustSessionRequest(t, capture.requests[0])
				if req.Method != method || req.Params != params || req.InstanceID != instance ||
					tc.sends == 2 && !bytes.Equal(capture.requests[0], capture.requests[1]) {
					t.Fatal("recovery changed the original request")
				}
				if tc.code != "" {
					if next != nil || err != (localipc.Error{RequestID: req.RequestID, Code: tc.code}) {
						t.Fatalf("recovery failure = %v", err)
					}
				} else if err != nil || next == nil || next == c || next.Negotiated().InstanceID != instance {
					t.Fatalf("missing recovered client: %v", err)
				}
			})
		}
	}
}

func mustSessionRequest(t *testing.T, raw []byte) localipc.Request {
	t.Helper()
	frame, err := localipc.ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return frame.(localipc.Request)
}
