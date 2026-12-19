package coreclient_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestGetTurnHandoffTypedQuery(t *testing.T) {
	ctx := testContext(t)
	conn, peer := pipePair(t, ctx)
	caps := []string{localipc.GroupCore}
	opened := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, coreclient.Handshake{Capabilities: caps}, nil)
	})
	if got := readFrame(t, peer); !reflect.DeepEqual(got, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps}) {
		t.Fatalf("hello = %+v", got)
	}
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps, InstanceID: instance})
	ready := wait(t, ctx, opened)
	if ready.err != nil {
		t.Fatal(ready.err)
	}
	defer ready.value.Close()

	source := localipc.HandoffBinding{Seq: 1, Selection: localipc.HandoffSelection{
		Driver: "native", Provider: "fixture", Model: "fixture/src", Role: "general",
		RequestedMode: "agent", Mode: "agent", PermissionTier: "work", PermissionRules: driver.PermissionRuleSummary{SHA256: strings.Repeat("a", 64)}, BackendRef: treeA,
	}}
	selected := localipc.HandoffSelection{
		Driver: "codex", Provider: "official", Model: "official/model", Role: "general",
		RequestedMode: "agent", Mode: "agent", PermissionTier: "work", PermissionRules: driver.PermissionRuleSummary{SHA256: strings.Repeat("a", 64)}, BackendRef: "fixture-thread",
	}
	record := localipc.TurnHandoffRecord{
		HandoffMetadata: localipc.HandoffMetadata{
			Source: source, Target: selected, BaseSeq: 3, Bytes: 19,
			SHA256: strings.Repeat("a", 64), ConfirmationSHA256: strings.Repeat("b", 64),
		},
		State: localipc.HandoffApplied, Effective: localipc.HandoffBinding{Seq: 5, Selection: selected},
	}
	for _, want := range []localipc.TurnHandoffResult{{Handoff: &record}, {}} {
		got := async(func() (localipc.TurnHandoffResult, error) { return ready.value.GetTurnHandoff(ctx, target) })
		req := readRequest(t, peer, localipc.GetTurnHandoff)
		if req.Params != target {
			t.Fatalf("get_turn_handoff params = %+v, want %+v", req.Params, target)
		}
		sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: want})
		if result := wait(t, ctx, got); result.err != nil || !reflect.DeepEqual(result.value, want) {
			t.Fatalf("get_turn_handoff = %+v, %v, want %+v", result.value, result.err, want)
		}
	}
}

func TestGetTurnHandoffRequiresCapabilityBeforeBusinessFrames(t *testing.T) {
	for _, caps := range [][]string{nil, {localipc.GroupProfiles}} {
		ctx := testContext(t)
		conn, peer := pipePair(t, ctx)
		capture := &capturedWrites{}
		opened := async(func() (*coreclient.Client, error) {
			return coreclient.Open(ctx, recordingConn{Conn: conn, capture: capture},
				coreclient.Handshake{Capabilities: caps}, nil)
		})
		readFrame(t, peer)
		sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps, InstanceID: instance})
		ready := wait(t, ctx, opened)
		if ready.err != nil {
			t.Fatal(ready.err)
		}
		_, err := ready.value.GetTurnHandoff(ctx, target)
		_ = ready.value.Close()
		checkCode(t, err, "unsupported_command")
		if len(capture.requests) != 0 {
			t.Fatalf("capabilities %v sent %d business frames", caps, len(capture.requests))
		}
	}
}

func handoffTestSelection() localipc.HandoffSelection {
	return localipc.HandoffSelection{RequestedMode: "agent", Mode: "agent", PermissionTier: driver.TierWork, PermissionRules: driver.PermissionRuleSummary{SHA256: strings.Repeat("a", 64)}}
}
