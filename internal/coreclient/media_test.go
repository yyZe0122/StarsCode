package coreclient_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type mediaReceiptHost struct{ receiptHost }

func (h *mediaReceiptHost) MediaUpload(p localipc.MediaUploadParams) (localipc.MediaUploadResult, error) {
	sum := sha256.Sum256(p.Data)
	return localipc.MediaUploadResult{MediaID: treeA, MIME: p.MIME, Bytes: len(p.Data), SHA256: hex.EncodeToString(sum[:])}, h.execute()
}

func (h *mediaReceiptHost) MediaStat(context.Context, localipc.MediaStatParams) (localipc.MediaStatResult, error) {
	return localipc.MediaStatResult{}, h.execute()
}

func TestMediaUploadRecoveryAndStatDisconnect(t *testing.T) {
	for _, tc := range []struct{ method, generation string }{
		{localipc.MediaUpload, instance}, {localipc.MediaUpload, nextInstance}, {localipc.MediaStat, instance},
	} {
		ctx := testContext(t)
		host := &mediaReceiptHost{}
		h := coreclient.Handshake{Capabilities: []string{localipc.GroupMedia}}
		capture := &capturedWrites{}
		first := newReceiptServerForMedia(t, instance, h.Capabilities, host)
		p := localipc.MediaUploadParams{Workspace: "/work", MIME: "image/jpeg", Data: []byte("\xff\xd8\xff")}
		c, err := coreclient.Open(ctx, receiptPipe(t, ctx, first, capture, true), h, func(ctx context.Context) (net.Conn, error) {
			p.Data[0] = 0 // recovery must use the original, valid image
			retry := first
			if tc.generation != instance {
				retry = newReceiptServerForMedia(t, tc.generation, h.Capabilities, host)
			}
			return receiptPipe(t, ctx, retry, capture, false), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if tc.method == localipc.MediaStat {
			_, err := c.MediaStat(ctx, localipc.MediaStatParams{Workspace: "/work", MediaID: treeA})
			if err == nil || len(capture.hellos) != 1 || len(capture.requests) != 1 {
				t.Fatal("retried a disconnected read")
			}
			continue
		}
		v, next, err := c.MediaUpload(ctx, p)
		if host.executions.Load() != 1 || len(capture.hellos) != 2 {
			t.Fatal("unexpected upload execution or dial count")
		}
		if tc.generation != instance {
			if next != nil || len(capture.requests) != 1 || checkCode(t, err, "instance_changed").Detail != "" {
				t.Fatal("replayed an upload across generations")
			}
		} else if err != nil || next == nil || next == c || v.MediaID != treeA ||
			len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
			t.Fatalf("changed recovered upload: %v", err)
		} else {
			_ = next.Close()
		}
	}
}

func newReceiptServerForMedia(t *testing.T, id string, caps []string, host *mediaReceiptHost) *localipc.Server {
	t.Helper()
	s, err := localipc.NewServer(id, localipc.ModePersistent, caps, host, ipcTestStore(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}
