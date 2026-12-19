package coreclient_test

import (
	"bytes"
	"context"
	"net"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type videoReceiptHost struct{ mediaReceiptHost }

func (h *videoReceiptHost) MediaUploadBegin(localipc.MediaUploadBeginParams) (localipc.MediaUploadBeginResult, error) {
	return localipc.MediaUploadBeginResult{UploadID: treeA}, h.execute()
}

func (h *videoReceiptHost) MediaUploadChunk(p localipc.MediaUploadChunkParams) (localipc.MediaUploadChunkResult, error) {
	return localipc.MediaUploadChunkResult{NextOffset: p.Offset + len(p.Data)}, h.execute()
}

func (h *videoReceiptHost) MediaUploadCommit(localipc.MediaUploadCommitParams) (localipc.MediaUploadCommitResult, error) {
	return localipc.MediaUploadCommitResult{MediaID: treeB, MIME: "video/webm", Bytes: 1, SHA256: treeA + treeB, DurationMS: 9}, h.execute()
}

func TestMediaVideoChunkRecovery(t *testing.T) {
	for _, id := range []string{instance, nextInstance} {
		ctx := testContext(t)
		host := &videoReceiptHost{}
		caps := []string{localipc.GroupMedia}
		server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
		if err != nil {
			t.Fatal(err)
		}
		h := coreclient.Handshake{Capabilities: caps}
		first, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, &capturedWrites{}, false), h, nil)
		if err != nil {
			t.Fatal(err)
		}
		begin, _, err := first.MediaUploadBegin(ctx, localipc.MediaUploadBeginParams{Workspace: "/w", MIME: "video/webm", Bytes: 1, SHA256: treeA + treeB})
		_ = first.Close()
		if err != nil || begin.UploadID != treeA || begin.NextOffset != 0 {
			t.Fatal("invalid begin receipt", err)
		}
		capture := &capturedWrites{}
		p := localipc.MediaUploadChunkParams{Workspace: "/w", UploadID: begin.UploadID, Data: []byte{1}}
		c, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), h,
			func(ctx context.Context) (net.Conn, error) {
				p.Data[0]++
				if id != instance {
					server, err = localipc.NewServer(id, localipc.ModePersistent, caps, host, ipcTestStore(t))
					if err != nil {
						return nil, err
					}
				}
				return receiptPipe(t, ctx, server, capture, false), nil
			})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		v, next, err := c.MediaUploadChunk(ctx, p)
		if host.executions.Load() != 2 {
			t.Fatal("chunk was not applied exactly once")
		}
		if id != instance {
			if next != nil || len(capture.requests) != 1 || checkCode(t, err, "instance_changed").Detail != "" {
				t.Fatal("replayed chunk on new instance")
			}
			continue
		}
		if err != nil || next == nil || v.NextOffset != 1 || len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
			t.Fatal("changed chunk on recovery", err)
		}
		defer next.Close()
		commit, _, err := next.MediaUploadCommit(ctx, localipc.MediaUploadCommitParams{Workspace: "/w", UploadID: begin.UploadID})
		if err != nil || commit.MediaID != treeB || commit.DurationMS != 9 {
			t.Fatal("invalid commit receipt", err)
		}
	}
}
