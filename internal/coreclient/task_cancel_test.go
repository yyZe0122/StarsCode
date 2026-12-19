package coreclient_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

var taskTarget = localipc.CancelTaskParams{
	Workspace: "/工作区", TreeID: treeA, RunID: runID, TaskID: treeB, AdmissionSeq: 9007199254740993,
}

func TestCancelTaskNegotiationAndReceipts(t *testing.T) {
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
			readFrame(t, peer)
			sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: tc.grant, InstanceID: instance})
			ready := wait(t, ctx, opened)
			if ready.err != nil {
				t.Fatal(ready.err)
			}
			client := ready.value
			defer client.Close()
			cancel := func() (*coreclient.Client, error) { return client.CancelTask(ctx, taskTarget) }
			if len(tc.grant) == 0 {
				next, err := cancel()
				if next != nil || checkCode(t, err, "unsupported_command").Detail != "" {
					t.Fatal("unexpected client or diagnostic on missing task_cancel")
				}
				_ = client.Close()
				expectPipeClosed(t, peer)
				return
			}

			done := async(cancel)
			req := readRequest(t, peer, localipc.CancelTask)
			if req.Params != taskTarget {
				t.Fatal("cancel_task changed the admission identity")
			}
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
			if got := wait(t, ctx, done); got.err != nil || got.value != client {
				t.Fatalf("accepted cancellation = %+v", got)
			}
			for code, want := range map[string]string{"not_found": "not_found", "private-marker": "command_failed"} {
				done = async(cancel)
				retry := readRequest(t, peer, localipc.CancelTask)
				if retry.RequestID == req.RequestID {
					t.Fatal("new cancellation reused the accepted request ID")
				}
				sendFrame(t, peer, localipc.Error{RequestID: retry.RequestID, Code: code, Detail: "private diagnostic " + taskTarget.Workspace})
				if got := wait(t, ctx, done); got.value != nil || got.err != (localipc.Error{RequestID: retry.RequestID, Code: want}) {
					t.Fatalf("explicit rejection = %+v", got)
				}
			}
		})
	}
}

type taskCancelReceiptHost struct{ receiptHost }

func (h *taskCancelReceiptHost) CancelTask(localipc.CancelTaskParams) error { return h.execute() }

func TestCancelTaskRecoversOnlyTheOriginalReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, retryID, code string
	}{
		{"same instance", instance, ""},
		{"changed instance", nextInstance, "instance_changed"},
		{"redial failed", "", "run_unresolved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testContext(t)
			host := &taskCancelReceiptHost{}
			caps := []string{localipc.GroupCore}
			server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
			if err != nil {
				t.Fatal(err)
			}
			capture := &capturedWrites{}
			h := coreclient.Handshake{OptionalCapabilities: caps}
			client, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), h, func(ctx context.Context) (net.Conn, error) {
				if tc.retryID == "" {
					return nil, errors.New("private dial diagnostic " + taskTarget.Workspace)
				}
				retry := server
				if tc.retryID != instance {
					var err error
					retry, err = localipc.NewServer(tc.retryID, localipc.ModePersistent, caps, host, ipcTestStore(t))
					if err != nil {
						return nil, err
					}
				}
				return receiptPipe(t, ctx, retry, capture, false), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			next, err := client.CancelTask(ctx, taskTarget)
			if next != nil {
				defer next.Close()
			}
			if host.executions.Load() != 1 || len(capture.requests) == 0 {
				t.Fatal("expected exactly one execution")
			}
			if tc.retryID != "" && (len(capture.hellos) != 2 || !bytes.Equal(capture.hellos[0], capture.hellos[1])) {
				t.Fatal("recovery failed to repeat the original handshake")
			}
			frame, decodeErr := localipc.ReadFrame(bytes.NewReader(capture.requests[0]))
			req, ok := frame.(localipc.Request)
			if decodeErr != nil || !ok || req.Method != localipc.CancelTask || req.Params != taskTarget {
				t.Fatal("expected the original cancellation request")
			}
			if tc.code != "" {
				if next != nil || err != (localipc.Error{RequestID: req.RequestID, Code: tc.code}) || len(capture.requests) != 1 {
					t.Fatalf("unexpected replay or recovery error: %v", err)
				}
				return
			}
			if err != nil || next == nil || next == client || len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
				t.Fatalf("expected the same request and a recovered client: %v", err)
			}
		})
	}
}
