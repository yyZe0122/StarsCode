package coreclient_test

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func handoffProbe(t *testing.T, peer net.Conn, reject string, profiles bool) {
	t.Helper()
	hello := readFrame(t, peer).(localipc.Hello)
	if !slices.Equal(hello.Capabilities, []string{localipc.GroupCore, localipc.GroupProfiles}) {
		t.Fatalf("unexpected groups %v", hello.Capabilities)
	}
	grants := hello.Capabilities
	if !profiles {
		grants = grants[:1]
	}
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: grants, InstanceID: instance})
	probe := readRequest(t, peer, localipc.HandoffCapabilities)
	if probe.Params != (localipc.HandoffCapabilitiesParams{Version: 1}) {
		t.Fatalf("negotiation = %+v", probe)
	}
	if reject != "" {
		sendFrame(t, peer, localipc.Error{RequestID: probe.RequestID, Code: reject})
	} else {
		sendFrame(t, peer, localipc.Result{RequestID: probe.RequestID, Value: localipc.HandoffCapabilitiesResult{Version: 1}})
	}
}

func openHandoffPeer(t *testing.T, ctx context.Context, reject string, redial coreclient.Redial) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	h := coreclient.Handshake{Capabilities: []string{localipc.GroupCore}, OptionalCapabilities: []string{localipc.GroupProfiles}, NegotiateHandoff: true}
	done := async(func() (*coreclient.Client, error) { return coreclient.Open(ctx, conn, h, redial) })
	handoffProbe(t, peer, reject, true)
	result := wait(t, ctx, done)
	if reject != "" && reject != localipc.CodeUnsupportedCommand {
		if result.err == nil || result.value != nil {
			t.Fatal("negotiation error treated as a usable connection")
		}
		expectPipeClosed(t, peer)
		return nil, nil
	}
	if result.err != nil || result.value.HandoffNegotiated() != (reject == "") {
		t.Fatalf("negotiation error %v, expected rejection %q", result.err, reject)
	}
	t.Cleanup(func() { _ = result.value.Close() })
	return result.value, peer
}

func TestHandoffNegotiationIsPerConnection(t *testing.T) {
	for _, reject := range []string{"", localipc.CodeUnsupportedCommand, "protocol_error"} {
		t.Run("probe_"+reject, func(t *testing.T) {
			ctx := testContext(t)
			c, peer := openHandoffPeer(t, ctx, reject, nil)
			if c == nil {
				return
			}
			// Old peers can still serve the original preview on this connection.
			p := localipc.PrepareHandoffParams{TreeID: treeA, Workspace: "work", Driver: "codex", Model: "desk/model"}
			done := async(func() (localipc.PrepareHandoffResult, error) { return c.PrepareHandoff(ctx, p) })
			req := readRequest(t, peer, localipc.PrepareHandoff)
			v := localipc.PrepareHandoffResult{HandoffMetadata: sharedReceiptRecord("open").HandoffMetadata, Body: "history"}
			v.Target.BackendRef = ""
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: v})
			result := wait(t, ctx, done)
			if reject == "" {
				if result.err == nil {
					t.Fatal("accepted a missing negotiated capability set")
				}
			} else if result.err != nil || result.value.Continuity != nil || result.value.Body != v.Body {
				t.Fatalf("old peer preview = %+v", result)
			}
			conn, next := pipePair(t, ctx)
			opened := async(func() (*coreclient.Client, error) {
				return c.Reconnect(ctx, func(context.Context) (net.Conn, error) { return conn, nil })
			})
			code := ""
			if reject == "" {
				code = localipc.CodeUnsupportedCommand
			}
			handoffProbe(t, next, code, true)
			reconnected := wait(t, ctx, opened)
			if reconnected.err != nil || reconnected.value.HandoffNegotiated() == c.HandoffNegotiated() {
				t.Fatalf("reused negotiation across connections: %v", reconnected.err)
			}
			_ = reconnected.value.Close()
		})
	}
}

func TestHandoffLostStartRequiresOriginalReceipts(t *testing.T) {
	for _, tc := range []string{"pending", "unknown", "not_found", "wrong ID", "wrong result", "wrong tree", "wrong run",
		"lost extension", "lost profiles", "missing detail", "other confirmation", "other body", "other target", "uncertain delivery",
		"wrong error", "rejected", "pending delivery", "applied"} {
		t.Run(tc, func(t *testing.T) {
			ctx := testContext(t)
			conn, next := pipePair(t, ctx)
			c, peer := openHandoffPeer(t, ctx, "", func(context.Context) (net.Conn, error) { return conn, nil })
			record := sharedReceiptRecord("open")
			p := localipc.StartTurnParams{Workspace: "work", SessionID: new(treeA), Input: "private question", Driver: new("codex"), Model: new("desk/model"),
				Handoff: &localipc.HandoffConfirmation{Confirmed: true, BaseSeq: record.BaseSeq, Body: "history", ConfirmationSHA256: record.ConfirmationSHA256}}
			done := async(func() (localipc.StartTurnResult, error) {
				start, client, err := c.StartTurn(ctx, p)
				if client != nil {
					_ = client.Close()
				}
				return start, err
			})
			start := readRequest(t, peer, "start_turn")
			_ = peer.Close()
			reject := ""
			if tc == "lost extension" {
				reject = localipc.CodeUnsupportedCommand
			}
			handoffProbe(t, next, reject, tc != "lost profiles")
			if tc != "lost extension" && tc != "lost profiles" {
				check := readRequest(t, next, localipc.GetCommandReceipt)
				if check.RequestID == start.RequestID || check.Params != (localipc.GetCommandReceiptParams{RequestID: start.RequestID, OriginInstance: instance, Method: "start_turn"}) {
					t.Fatalf("wrong receipt key %+v", check)
				}
				switch tc {
				case "pending", "unknown":
					sendFrame(t, next, localipc.Result{RequestID: check.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: tc}}})
				case "not_found":
					sendFrame(t, next, localipc.Error{RequestID: check.RequestID, Code: "not_found"})
				default:
					value := localipc.StartTurnResult{TreeID: treeA, RunID: runID}
					var base localipc.Frame = localipc.Result{RequestID: start.RequestID, Value: value}
					detail := false
					switch tc {
					case "wrong ID":
						base = localipc.Result{RequestID: check.RequestID, Value: value}
					case "wrong tree":
						base = localipc.Result{RequestID: start.RequestID, Value: localipc.StartTurnResult{TreeID: treeB, RunID: runID}}
					case "wrong run":
						base = localipc.Result{RequestID: start.RequestID, Value: localipc.StartTurnResult{TreeID: treeA, RunID: "short"}}
					case "wrong result":
						base = localipc.Result{RequestID: start.RequestID, Value: localipc.Empty{}}
					case "wrong error":
						base = localipc.Error{RequestID: start.RequestID, Code: localipc.CodeResumeUnavailable}
					case "rejected":
						base = localipc.Error{RequestID: start.RequestID, Code: "invalid_handoff"}
					default:
						detail = true
					}
					frame, err := localipc.EncodeFrame(base)
					if err != nil {
						t.Fatal(err)
					}
					sendFrame(t, next, localipc.Result{RequestID: check.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(frame[4:])}}})
					if detail {
						info := readRequest(t, next, localipc.GetTurnHandoff)
						if info.Params != target {
							t.Fatalf("wrong turn %+v", info)
						}
						switch tc {
						case "missing detail":
							record = nil
						case "other confirmation":
							record.ConfirmationSHA256 = strings.Repeat("f", 64)
						case "other body":
							record.Bytes++
						case "other target":
							record.Target.Model = "desk/other"
						case "uncertain delivery":
							record.State, record.Reason = localipc.HandoffUnconfirmed, "handoff_delivery_unconfirmed"
						case "applied":
							record.State, record.Effective = localipc.HandoffApplied, localipc.HandoffBinding{Seq: 5, Selection: record.Target}
						}
						sendFrame(t, next, localipc.Result{RequestID: info.RequestID, Value: localipc.TurnHandoffResult{Handoff: record}})
					}
				}
			}
			result := wait(t, ctx, done)
			switch tc {
			case "pending delivery", "applied":
				if result.err != nil || result.value.TreeID != treeA || result.value.RunID != runID {
					t.Fatalf("lost accepted turn: %+v", result)
				}
			case "rejected":
				checkCode(t, result.err, "invalid_handoff")
			default:
				if e := checkCode(t, result.err, "run_unresolved"); e.RequestID != start.RequestID || e.Detail != "" {
					t.Fatalf("unresolved receipt lost its identity or leaked detail: %+v", e)
				}
			}
			expectPipeClosed(t, next)
		})
	}
}

func TestHandoffAutomaticRecoveryPinsRunBeforeDetail(t *testing.T) {
	ctx := testContext(t)
	conn, recovery := pipePair(t, ctx)
	c, peer := openHandoffPeer(t, ctx, "", func(context.Context) (net.Conn, error) { return conn, nil })
	record := sharedReceiptRecord("open")
	p := localipc.StartTurnParams{Workspace: "work", SessionID: new(treeA), Input: "private question", Driver: new("codex"), Model: new("desk/model"),
		Handoff: &localipc.HandoffConfirmation{Confirmed: true, BaseSeq: record.BaseSeq, Body: "history", ConfirmationSHA256: record.ConfirmationSHA256}}
	done := async(func() (*coreclient.HandoffCheck, error) {
		_, next, check, err := c.StartTurnChecked(ctx, p, nil)
		if next != nil {
			_ = next.Close()
		}
		return check, err
	})
	id := readRequest(t, peer, "start_turn").RequestID
	_ = peer.Close()
	handoffProbe(t, recovery, "", true)
	reply := func(peer net.Conn, frame localipc.Frame) {
		t.Helper()
		req := readRequest(t, peer, localipc.GetCommandReceipt)
		if req.RequestID == id || req.Params != (localipc.GetCommandReceiptParams{OriginInstance: instance, Method: "start_turn", RequestID: id}) {
			t.Fatalf("unexpected lookup %+v", req)
		}
		raw, err := localipc.EncodeFrame(frame)
		if err != nil {
			t.Fatal(err)
		}
		sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}}})
	}
	detail := func(peer net.Conn, h *localipc.TurnHandoffRecord) {
		t.Helper()
		req := readRequest(t, peer, localipc.GetTurnHandoff)
		if req.Params != target {
			t.Fatalf("unexpected turn %+v", req.Params)
		}
		sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.TurnHandoffResult{Handoff: h}})
	}
	accepted := localipc.Result{RequestID: id, Value: localipc.StartTurnResult(target)}
	reply(recovery, accepted)
	detail(recovery, nil)
	first := wait(t, ctx, done)
	if checkCode(t, first.err, "run_unresolved").RequestID != id || first.value == nil {
		t.Fatal("automatic recovery lost the original check")
	}
	expectPipeClosed(t, recovery)

	client, peer := openHandoffPeer(t, ctx, "", nil)
	verify := func() (localipc.StartTurnResult, error) {
		started, _, err := client.CheckHandoffStart(ctx, first.value)
		return started, err
	}
	for _, contradiction := range []localipc.Frame{
		localipc.Result{RequestID: id, Value: localipc.StartTurnResult{TreeID: treeA, RunID: treeB}},
		localipc.Error{RequestID: id, Code: "invalid_handoff"},
	} {
		pending := async(verify)
		reply(peer, contradiction)
		got := wait(t, ctx, pending)
		if checkCode(t, got.err, "run_unresolved").RequestID != id || got.value != (localipc.StartTurnResult{}) {
			t.Fatal("a contradiction replaced the accepted run")
		}
	}
	pending := async(verify)
	reply(peer, accepted)
	// The first lookup still owns the in-flight detail query.
	if _, err := verify(); checkCode(t, err, "run_unresolved").RequestID != id {
		t.Fatal("a concurrent lookup escaped the original attempt")
	}
	detail(peer, record)
	if got := wait(t, ctx, pending); got.err != nil || got.value != localipc.StartTurnResult(target) {
		t.Fatalf("original run did not resolve: %+v", got)
	}
}
