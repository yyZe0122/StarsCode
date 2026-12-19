package coreclient_test

import (
	"bytes"
	"context"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type mediaOutputReceiptHost struct{ receiptHost }

func TestMediaOutputRejectsUnrelatedStartReceipts(t *testing.T) {
	ctx := testContext(t)
	conn, peer := pipePair(t, ctx)
	caps := []string{localipc.GroupCore, localipc.GroupMedia}
	opening := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: caps}, nil)
	})
	readFrame(t, peer)
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps, InstanceID: instance})
	opened := wait(t, ctx, opening)
	if opened.err != nil {
		t.Fatal(opened.err)
	}
	defer opened.value.Close()
	start := func() (*coreclient.Client, error) {
		_, next, err := opened.value.StartTurn(ctx, localipc.StartTurnParams{Workspace: "/w", Input: "hello", SessionID: new(treeA)})
		return next, err
	}
	done := async(start)
	id := readRequest(t, peer, "start_turn").RequestID
	rejection := localipc.Error{RequestID: id, Code: localipc.CodeInvalidMedia}
	sendFrame(t, peer, rejection)
	if got := wait(t, ctx, done); got.value != nil || got.err != rejection {
		t.Fatalf("lost start_turn rejection: %v", got.err)
	}
	for _, value := range []any{localipc.StartTurnResult{TreeID: treeB, RunID: runID},
		localipc.StartTurnResult{TreeID: treeA, RunID: "invalid"}, localipc.Empty{},
		localipc.Error{Code: "rules_error", Detail: "private"},
		localipc.Error{Code: "invalid_media", Detail: "private"},
		localipc.Error{Code: "credential_invalid"}, localipc.Error{Code: "steer_full"},
		localipc.Error{Code: "invalid_path"}, localipc.Error{Code: "permission_denied"},
		localipc.Error{Code: "export_conflict"}, localipc.Error{Code: "invalid_offset"},
		localipc.Error{Code: "interaction_not_pending"}, localipc.Error{Code: "media_quota_exceeded"},
		localipc.ConfigCatalogResult{Catalog: localipc.CatalogPage{View: "saved", Basis: "saved", Main: "work/m",
			Items: []localipc.CatalogItem{{ProviderID: "work", Driver: "claude", Model: "work/m", Efforts: []string{"high"}}}}},
	} {
		done := async(start)
		id := readRequest(t, peer, "start_turn").RequestID
		if rejection, ok := value.(localipc.Error); ok {
			rejection.RequestID = id
			sendFrame(t, peer, rejection)
		} else {
			sendFrame(t, peer, localipc.Result{RequestID: id, Value: value})
		}
		if got := wait(t, ctx, done); got.value != nil || got.err != (localipc.Error{RequestID: id, Code: "run_unresolved"}) {
			t.Errorf("accepted unrelated or unsafe start receipt %+v: %v", value, got.err)
		}
	}
}

func TestMediaOutputStartRecovery(t *testing.T) {
	for _, name := range []string{"same", "lost", "gained", "restarted", "second loss"} {
		t.Run(name, func(t *testing.T) {
			ctx := testContext(t)
			host, captured := &receiptHost{}, &capturedWrites{}
			caps := []string{localipc.GroupCore, localipc.GroupMedia}
			offered := coreclient.Handshake{OptionalCapabilities: caps}
			firstCaps := caps
			if name == "gained" {
				firstCaps = caps[:1]
			}
			first := newReceiptServer(t, instance, host, firstCaps)
			c, err := coreclient.Open(ctx, receiptPipe(t, ctx, first, captured, true), offered, func(ctx context.Context) (net.Conn, error) {
				retry := first
				switch name {
				case "lost":
					retry = newReceiptServer(t, instance, host, caps[:1])
				case "gained":
					retry = newReceiptServer(t, instance, host, caps)
				case "restarted":
					retry = newReceiptServer(t, nextInstance, host, caps)
				}
				return receiptPipe(t, ctx, retry, captured, name == "second loss"), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			got, next, err := c.StartTurn(ctx, localipc.StartTurnParams{Workspace: "/w", Input: "hello"})
			if host.executions.Load() != 1 || len(captured.hellos) != 2 || !bytes.Equal(captured.hellos[0], captured.hellos[1]) {
				t.Fatal("changed handshake or repeated execution")
			}
			req := mustSessionRequest(t, captured.requests[0])
			if name == "same" || name == "second loss" {
				if len(captured.requests) != 2 || !bytes.Equal(captured.requests[0], captured.requests[1]) {
					t.Fatal("recovery changed the request")
				}
			} else if len(captured.requests) != 1 {
				t.Fatal("retried with a different instance or permission")
			}
			if name == "same" {
				if next == nil || err != nil || got.RunID != runID {
					t.Fatal("missing start receipt", err)
				}
				_ = next.Close()
			} else if e := checkCode(t, err, "run_unresolved"); next != nil || e.RequestID != req.RequestID || name != "gained" && e.Detail != "" {
				t.Fatal("unsafe recovery failure", err)
			}
		})
	}
}

func (h *mediaOutputReceiptHost) MediaRead(context.Context, localipc.MediaReadParams) (localipc.MediaReadResult, error) {
	return localipc.MediaReadResult{}, h.execute()
}

func (h *mediaOutputReceiptHost) MediaExport(p localipc.MediaExportParams) (localipc.MediaExportResult, error) {
	return localipc.MediaExportResult{MediaID: p.MediaID, Bytes: 12, SHA256: treeB + treeB}, h.execute()
}

func TestMediaReadDisconnectAndExportRecovery(t *testing.T) {
	for _, tc := range []struct{ method, generation string }{
		{localipc.MediaRead, instance}, {localipc.MediaExport, instance}, {localipc.MediaExport, nextInstance},
	} {
		ctx := testContext(t)
		host := &mediaOutputReceiptHost{}
		caps := []string{localipc.GroupMedia}
		server := func(id string) *localipc.Server {
			s, err := localipc.NewServer(id, localipc.ModePersistent, caps, host, ipcTestStore(t))
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		first := server(instance)
		capture := &capturedWrites{}
		c, err := coreclient.Open(ctx, receiptPipe(t, ctx, first, capture, true),
			coreclient.Handshake{Capabilities: caps}, func(ctx context.Context) (net.Conn, error) {
				next := first
				if tc.generation != instance {
					next = server(tc.generation)
				}
				return receiptPipe(t, ctx, next, capture, false), nil
			})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if tc.method == localipc.MediaRead {
			_, err := c.MediaRead(ctx, localipc.MediaReadParams{Workspace: "/w", TreeID: treeA, MediaID: treeB, Length: 1})
			if err == nil || len(capture.hellos) != 1 || len(capture.requests) != 1 {
				t.Fatal("disconnected preview was retried")
			}
			continue
		}
		v, next, err := c.MediaExport(ctx, localipc.MediaExportParams{Workspace: "/w", TreeID: treeA, MediaID: treeB, RelativePath: "art.webp"})
		if host.executions.Load() != 1 || len(capture.hellos) != 2 {
			t.Fatal("unexpected export or retry count")
		}
		if tc.generation != instance {
			if next != nil || len(capture.requests) != 1 || checkCode(t, err, "instance_changed").Detail != "" {
				t.Fatal("replayed across generations")
			}
		} else if err != nil || next == nil || next == c || v.MediaID != treeB ||
			len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
			t.Fatalf("export recovery changed the request: %v", err)
		} else {
			_ = next.Close()
		}
	}
}
