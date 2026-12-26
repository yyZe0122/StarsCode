package coreclient_test

import (
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

var inspectionHandshake = coreclient.Handshake{
	Capabilities:         []string{localipc.GroupCore},
	OptionalCapabilities: []string{localipc.GroupInspection},
}

func inspectionPeer(t *testing.T, ctx context.Context, caps ...string) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	opened := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, inspectionHandshake, func(context.Context) (net.Conn, error) {
			t.Error("unexpected redial on the main connection")
			return nil, errors.New("unexpected redial")
		})
	})
	want := localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore, localipc.GroupInspection}}
	if got := readFrame(t, peer); !reflect.DeepEqual(got, want) {
		t.Fatalf("inspection hello = %+v", got)
	}
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: append([]string{localipc.GroupCore}, caps...), InstanceID: instance})
	ready := wait(t, ctx, opened)
	if ready.err != nil {
		t.Fatal(ready.err)
	}
	t.Cleanup(func() { _ = ready.value.Close() })
	return ready.value, peer
}

func checkInspection[P, R any](t *testing.T, ctx context.Context, peer net.Conn, method string, call func(context.Context, P) (R, error), p P, want R) {
	t.Helper()
	done := async(func() (R, error) { return call(ctx, p) })
	req := readRequest(t, peer, method)
	if !reflect.DeepEqual(req.Params, p) {
		t.Fatalf("%s parameters = %+v, want %+v", method, req.Params, p)
	}
	sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: want})
	if got := wait(t, ctx, done); got.err != nil || !reflect.DeepEqual(got.value, want) {
		t.Fatalf("%s = %+v, %v", method, got.value, got.err)
	}
}

const inspectionTime = "2026-12-12T00:00:00Z"

var storedMetadata = localipc.ModelMetadataRefreshResult{ModelMetadataRefresh: localipc.ModelMetadataRefreshReport{
	CheckedAt: inspectionTime, ModelCount: 5000, Cache: "stored", EffectiveFor: "next_snapshot",
}}

func TestInspectionMethodsShareOneConnection(t *testing.T) {
	ctx := testContext(t)
	client, peer := inspectionPeer(t, ctx, localipc.GroupInspection)
	source := localipc.InspectionSource{ProviderID: "p", SavedRevision: "r", CheckedAt: inspectionTime}
	checkInspection(t, ctx, peer, localipc.ProviderProbe, client.ProviderProbe,
		localipc.ProviderProbeParams{ProviderID: "p", ExpectedRevision: "r", Scope: "remote", TimeoutMS: 1000},
		localipc.ProviderProbeResult{ProviderProbe: localipc.ProviderProbeReport{
			InspectionSource: source,
			Config:           localipc.ProbeObservation{State: "ok", CheckedAt: new(inspectionTime)},
			Executable:       localipc.ProbeObservation{State: "unsupported"},
			Network:          localipc.ProbeObservation{State: "ok", CheckedAt: new(inspectionTime)},
			Auth:             localipc.ProbeObservation{State: "failed", Reason: "auth_required", CheckedAt: new(inspectionTime)},
		}})
	checkInspection(t, ctx, peer, localipc.ProviderModelsDiscover, client.ProviderModelsDiscover,
		localipc.ProviderModelsDiscoverParams{ProviderID: "p", ExpectedRevision: "r", TimeoutMS: 1234},
		localipc.ProviderModelsDiscoverResult{ProviderModelsDiscover: localipc.ProviderModelsDiscoverReport{
			InspectionSource: source, State: "complete", IDs: []string{"Vendor/Model", "vendor/model"},
		}})
	checkInspection(t, ctx, peer, localipc.ModelMetadataRefresh, client.ModelMetadataRefresh,
		localipc.ModelMetadataRefreshParams{TimeoutMS: 10000}, storedMetadata)
	checkInspection(t, ctx, peer, localipc.OfficialCLICheck, client.OfficialCLICheck,
		localipc.OfficialCLICheckParams{ProviderID: "p", ExpectedRevision: "r", CheckUpstream: true, TimeoutMS: 3000},
		localipc.OfficialCLICheckResult{OfficialCLICheck: localipc.OfficialCLICheckReport{
			InspectionSource: source, Product: "codex", VerifiedVersion: "0.171.0", Compatibility: "unknown",
			Local:           localipc.LocalCLI{State: "detected", Version: "0.171.0", SHA256: "not_applicable"},
			Upstream:        localipc.UpstreamCLI{State: "available", Version: "0.172.0", CheckedAt: new(inspectionTime)},
			UpdateAvailable: new(true),
		}})
}

func TestInspectionsAreOptionalAndGatedBeforeSend(t *testing.T) {
	ctx := testContext(t)
	client, peer := inspectionPeer(t, ctx)
	_, err := client.ProviderProbe(ctx, localipc.ProviderProbeParams{ProviderID: "p"})
	checkCode(t, err, "unsupported_command")
	_, err = client.ProviderModelsDiscover(ctx, localipc.ProviderModelsDiscoverParams{ProviderID: "p"})
	checkCode(t, err, "unsupported_command")
	_, err = client.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{})
	checkCode(t, err, "unsupported_command")
	_, err = client.OfficialCLICheck(ctx, localipc.OfficialCLICheckParams{ProviderID: "p"})
	checkCode(t, err, "unsupported_command")
	_, err = client.OfficialAccountRead(ctx, localipc.OfficialAccountReadParams{ProviderID: "p"})
	checkCode(t, err, "unsupported_command")
	// Status must still work and be the first business frame on the pipe.
	statusReceipt(t, ctx, client, peer)
}

func TestOfficialAccountReadChecksProviderRevisionAndPrivacy(t *testing.T) {
	ctx := testContext(t)
	client, peer := inspectionPeer(t, ctx, localipc.GroupInspection)
	p := localipc.OfficialAccountReadParams{ProviderID: "p", ExpectedRevision: strings.Repeat("a", 64), TimeoutMS: 1000}
	want := localipc.OfficialAccountReadResult{OfficialAccountRead: localipc.OfficialAccountReport{
		InspectionSource: localipc.InspectionSource{ProviderID: p.ProviderID, SavedRevision: p.ExpectedRevision, CheckedAt: inspectionTime},
		State:            "ok", Product: "codex", AuthType: "chatgpt", Plan: "plus", MaskedEmail: "p***@example.invalid",
	}}
	checkInspection(t, ctx, peer, localipc.OfficialAccountRead, client.OfficialAccountRead, p, want)
	for _, tc := range []string{"provider", "revision", "private error"} {
		done := async(func() (localipc.OfficialAccountReadResult, error) { return client.OfficialAccountRead(ctx, p) })
		req := readRequest(t, peer, localipc.OfficialAccountRead)
		result := want
		if tc == "provider" {
			result.OfficialAccountRead.ProviderID = "other"
		} else {
			result.OfficialAccountRead.SavedRevision = strings.Repeat("b", 64)
		}
		expected := localipc.Error{Code: "invalid_result"}
		if tc == "private error" {
			sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: "private_token", Detail: "private@example.invalid"})
			expected = localipc.Error{RequestID: req.RequestID, Code: "command_failed"}
		} else {
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: result})
		}
		got := wait(t, ctx, done)
		if got.err != expected || got.value != (localipc.OfficialAccountReadResult{}) {
			t.Fatalf("%s: account response escaped target or privacy checks", tc)
		}
	}
}

type refreshHost struct {
	receiptHost
	active chan context.Context
}

func (h *refreshHost) ModelMetadataRefresh(ctx context.Context, _ localipc.ModelMetadataRefreshParams) (localipc.ModelMetadataRefreshResult, error) {
	if h.active != nil {
		h.active <- ctx
		<-ctx.Done()
		return localipc.ModelMetadataRefreshResult{}, ctx.Err()
	}
	return storedMetadata, h.execute()
}

func refreshServer(t *testing.T, host *refreshHost) *localipc.Server {
	t.Helper()
	server, err := localipc.NewServer(instance, localipc.ModePersistent, []string{localipc.GroupCore, localipc.GroupInspection}, host, ipcTestStore(t))
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func TestClosingInspectionCancelsOnlyItsConnection(t *testing.T) {
	ctx := testContext(t)
	main, peer := inspectionPeer(t, ctx, localipc.GroupInspection)
	sub, id := subscribe(t, ctx, main, peer, treeA)
	sendFrame(t, peer, boundary(id, "replay", 0))
	host := &refreshHost{active: make(chan context.Context, 1)}
	server := refreshServer(t, host)
	capture := &capturedWrites{}
	short, err := main.OpenInspection(ctx, func(ctx context.Context) (net.Conn, error) {
		return receiptPipe(t, ctx, server, capture, false), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer short.Close()
	done := async(func() (localipc.ModelMetadataRefreshResult, error) {
		return short.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{TimeoutMS: 10000})
	})
	var active context.Context
	select {
	case active = <-host.active:
	case <-ctx.Done():
		t.Fatal("refresh did not reach the host")
	}
	if err := short.Close(); err != nil {
		t.Fatal(err)
	}
	checkCode(t, wait(t, ctx, done).err, "run_unresolved")
	waitForSignal(t, ctx, active.Done())
	if active.Err() != context.Canceled || len(capture.hellos) != 1 || len(capture.requests) != 1 {
		t.Fatalf("unexpected cancellation or replay: %v", active.Err())
	}
	sendFrame(t, peer, event(id, treeA, 1))
	if ok, err := sub.Next(ctx, nil, noOp); !ok || err != nil || sub.LastApplied() != 1 {
		t.Fatalf("subscription after inspection: %v, %v", ok, err)
	}
	statusReceipt(t, ctx, main, peer)
}

func TestOpenInspectionRejectsReplacementBeforeSending(t *testing.T) {
	ctx := testContext(t)
	main, peer := inspectionPeer(t, ctx, localipc.GroupInspection)
	conn, second := pipePair(t, ctx)
	done := async(func() (*coreclient.Client, error) {
		return main.OpenInspection(ctx, func(context.Context) (net.Conn, error) { return conn, nil })
	})
	hello := readFrame(t, second).(localipc.Hello)
	sendFrame(t, second, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: hello.Capabilities, InstanceID: nextInstance})
	result := wait(t, ctx, done)
	checkCode(t, result.err, "instance_changed")
	if result.value != nil {
		t.Fatal("accepted a replacement Core")
	}
	expectPipeClosed(t, second)
	_, err := main.OpenInspection(ctx, func(context.Context) (net.Conn, error) {
		return nil, errors.New("private dial diagnostic")
	})
	if err != (localipc.Error{Code: "command_failed"}) {
		t.Fatalf("unexpected dial error: %v", err)
	}
	statusReceipt(t, ctx, main, peer)
}

func TestMetadataRefreshLostReceiptDoesNotReplay(t *testing.T) {
	ctx := testContext(t)
	host := &refreshHost{}
	capture := &capturedWrites{}
	conn := receiptPipe(t, ctx, refreshServer(t, host), capture, true)
	client, err := coreclient.Open(ctx, conn, inspectionHandshake, func(context.Context) (net.Conn, error) {
		t.Error("attempted to recover a refresh receipt")
		return nil, errors.New("private redial diagnostic")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{})
	problem := checkCode(t, err, "run_unresolved")
	if problem.RequestID == "" || problem.Detail != "" || host.executions.Load() != 1 || len(capture.requests) != 1 {
		t.Fatalf("unexpected refresh receipt or replay: %+v", problem)
	}
}

func TestMetadataRefreshDistinguishesCancellationAndRejection(t *testing.T) {
	ctx := testContext(t)
	client, peer := inspectionPeer(t, ctx, localipc.GroupInspection)
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	refresh := func() (localipc.ModelMetadataRefreshResult, error) {
		return client.ModelMetadataRefresh(call, localipc.ModelMetadataRefreshParams{})
	}
	done := async(refresh)
	req := readRequest(t, peer, localipc.ModelMetadataRefresh)
	cancel()
	if got := wait(t, ctx, done).err; got != (localipc.Error{RequestID: req.RequestID, Code: "run_unresolved"}) {
		t.Fatalf("cancelled after send: %v", got)
	}
	if _, err := refresh(); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled before send: %v", err)
	}
	sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: storedMetadata})
	for code, want := range map[string]string{"inspection_busy": "inspection_busy", "synthetic-secret": "command_failed"} {
		done = async(func() (localipc.ModelMetadataRefreshResult, error) {
			return client.ModelMetadataRefresh(ctx, localipc.ModelMetadataRefreshParams{})
		})
		req = readRequest(t, peer, localipc.ModelMetadataRefresh)
		sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code, Detail: "private diagnostic"})
		if got := wait(t, ctx, done).err; got != (localipc.Error{RequestID: req.RequestID, Code: want}) {
			t.Fatalf("explicit rejection: %v", got)
		}
	}
}
