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
		caps := []string{tc.method}
		server := func(id string) *localipc.Server {
			s, err := localipc.NewServer(id, caps, host)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		first := server(instance)
		capture := &capturedWrites{}
		c, err := coreclient.Open(ctx, receiptPipe(t, ctx, first, capture, true),
			coreclient.Handshake{MaxMinor: 7, Capabilities: caps}, func(ctx context.Context) (net.Conn, error) {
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
