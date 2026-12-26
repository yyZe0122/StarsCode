package coreclient_test

import (
	"context"
	"net"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestWorkflowMediaHandshakeIsolation(t *testing.T) {
	ctx := testContext(t)
	c, _ := workflowEditPeer(t, ctx, instance)
	if _, err := c.OpenWorkflowMedia(ctx, nil, localipc.WorkflowStart, false); err == nil {
		t.Fatal("redial required")
	}
	for _, which := range []string{"wrong instance", "ephemeral", "missing group", "permitted"} {
		conn, peer := pipePair(t, ctx)
		done := async(func() (*coreclient.Client, error) {
			return c.OpenWorkflowMedia(ctx, func(context.Context) (net.Conn, error) { return conn, nil }, localipc.WorkflowStart, false)
		})
		h := readFrame(t, peer).(localipc.Hello)
		if !slices.Equal(h.Capabilities, []string{"media", "workflows"}) {
			t.Fatal("broadened original grants", h.Capabilities)
		}
		ack := localipc.HelloAck{Major: h.Major, Minor: h.Minor, InstanceID: instance, Mode: localipc.ModePersistent, Capabilities: h.Capabilities}
		switch which {
		case "wrong instance":
			ack.InstanceID = nextInstance
		case "ephemeral":
			ack.Mode = localipc.ModeEphemeral
		case "missing group":
			ack.Capabilities = []string{"workflows"}
		}
		sendFrame(t, peer, ack)
		got := wait(t, ctx, done)
		if which == "permitted" {
			if got.err != nil || got.value.Negotiated().Allows(localipc.GetInteraction) {
				t.Fatal(got.err)
			}
			_ = got.value.Close()
		} else if got.err == nil || got.value != nil {
			t.Fatal("accepted", which)
		}
		expectPipeClosed(t, peer)
		if c.Disconnected() || c.Negotiated().Supports(localipc.GroupMedia) {
			t.Fatal("mutated main connection")
		}
	}
}

func TestWorkflowMediaOnceChecksOriginalChunk(t *testing.T) {
	ctx := testContext(t)
	c, _ := workflowEditPeer(t, ctx, instance)
	open := func(method string, receipt bool) (*coreclient.Client, net.Conn) {
		conn, peer := pipePair(t, ctx)
		done := async(func() (*coreclient.Client, error) {
			return c.OpenWorkflowMedia(ctx, func(context.Context) (net.Conn, error) { return conn, nil }, method, receipt)
		})
		h := readFrame(t, peer).(localipc.Hello)
		sendFrame(t, peer, localipc.HelloAck{Major: h.Major, Minor: h.Minor, InstanceID: instance, Mode: localipc.ModePersistent, Capabilities: h.Capabilities})
		got := wait(t, ctx, done)
		if got.err != nil {
			t.Fatal(got.err)
		}
		t.Cleanup(func() { _ = got.value.Close() })
		return got.value, peer
	}
	media, peer := open(localipc.WorkflowStart, false)
	p := localipc.MediaUploadChunkParams{Workspace: "/work", UploadID: treeA, Offset: localipc.MaxMediaUploadChunkBytes, Data: []byte{1, 2}}
	a, err := media.PrepareWorkflowMedia(p, localipc.MediaUploadResult{})
	if err != nil {
		t.Fatal(err)
	}
	p.Data[0] = 3
	done := async(func() (string, error) { return a.WriteOnce(ctx) })
	req := readRequest(t, peer, localipc.MediaUploadChunk)
	if req.Params.(localipc.MediaUploadChunkParams).Data[0] != 1 {
		t.Fatal("chunk changed")
	}
	_ = peer.Close()
	checkCode(t, wait(t, ctx, done).err, localipc.CodeRunUnresolved)
	if _, err := a.WriteOnce(ctx); checkCode(t, err, localipc.CodeRunUnresolved).RequestID != req.RequestID {
		t.Fatal("new request")
	}
	next, remote := open(req.Method, true)
	for _, offset := range []int{p.Offset + 1, p.Offset + 2} {
		read := async(func() (bool, error) { return true, next.CheckWorkflowMedia(ctx, a) })
		q := readRequest(t, remote, localipc.GetCommandReceipt)
		if q.Params != a.Key() || a.Key().RequestID != req.RequestID {
			t.Fatal("different receipt")
		}
		raw, err := localipc.EncodeFrame(localipc.Result{RequestID: req.RequestID, Value: localipc.MediaUploadChunkResult{NextOffset: offset}})
		if err != nil {
			t.Fatal(err)
		}
		sendFrame(t, remote, localipc.Result{RequestID: q.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}}})
		got := wait(t, ctx, read)
		if offset == p.Offset+1 {
			checkCode(t, got.err, localipc.CodeRunUnresolved)
		} else if got.err != nil {
			t.Fatal(got.err)
		}
	}
}
