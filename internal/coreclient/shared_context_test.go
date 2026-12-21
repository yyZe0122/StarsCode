package coreclient_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type sharedReceiptHost struct {
	receiptHost
	interfaceForUnusedSharedQueries
	record *localipc.TurnHandoffRecord
}

func (h *sharedReceiptHost) GetTurnHandoff(p localipc.RunParams) (localipc.TurnHandoffResult, error) {
	if p != target {
		return localipc.TurnHandoffResult{}, localipc.CommandError("not_found")
	}
	return localipc.TurnHandoffResult{Handoff: h.record}, nil
}

func sharedReceiptRecord(action string) *localipc.TurnHandoffRecord {
	source, dest := handoffTestSelection(), handoffTestSelection()
	source.Driver, source.Provider, source.Model, source.Role, source.BackendRef = "native", "src", "src/original", "general", treeA
	dest.Driver, dest.Provider, dest.Model, dest.Role, dest.BackendRef = "codex", "desk", "desk/model", "general", treeB
	record := &localipc.TurnHandoffRecord{HandoffMetadata: localipc.HandoffMetadata{
		Source: localipc.HandoffBinding{Seq: 1, Selection: source}, Target: dest, BaseSeq: 3,
		Bytes: len("history"), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("history"))), ConfirmationSHA256: strings.Repeat("a", 64),
	}, State: localipc.HandoffPending}
	record.Effective = record.Source
	if action == "replace" {
		record.Import = &localipc.HandoffImport{Mode: "local"}
	}
	return record
}

type interfaceForUnusedSharedQueries interface {
	WithdrawSteer(localipc.WithdrawSteerParams) error
	GetTurnSteers(context.Context, localipc.GetTurnSteersParams) (localipc.TurnSteersResult, error)
	RootHistory(context.Context, localipc.RootHistoryParams) (localipc.RootHistoryResult, error)
	TaskHistory(context.Context, localipc.TaskHistoryParams) (localipc.TaskHistoryResult, error)
	HistoryInputRead(context.Context, localipc.HistoryInputReadParams) (localipc.HistoryInputReadResult, error)
	ReadSharedContext(context.Context, localipc.ReadSharedContextParams) (localipc.ReadSharedContextResult, error)
	PrepareHandoff(localipc.PrepareHandoffParams) (localipc.PrepareHandoffResult, error)
	GetTurnHandoff(localipc.RunParams) (localipc.TurnHandoffResult, error)
}

func (h *sharedReceiptHost) UpdateSharedContext(context.Context, localipc.UpdateSharedContextParams) error {
	return h.execute()
}

func (h *sharedReceiptHost) SteerTurn(id string, _ localipc.SteerTurnParams) (localipc.SteerTurnResult, error) {
	return localipc.SteerTurnResult{SteerID: id, QueuedSeq: 2}, h.execute()
}

func TestProfileGrantDriftStopsPlainWriteRecovery(t *testing.T) {
	caps := []string{localipc.GroupCore, localipc.GroupProfiles}
	for _, steer := range []bool{false, true} {
		for _, allowed := range []bool{false, true} {
			t.Run(fmt.Sprintf("steer=%t/allowed=%t", steer, allowed), func(t *testing.T) {
				ctx, host, capture := testContext(t), &sharedReceiptHost{}, &capturedWrites{}
				connect := func(allow, drop bool) net.Conn {
					t.Helper()
					grants := caps
					if !allow {
						grants = caps[:len(caps)-1]
					}
					server, err := localipc.NewServer(instance, localipc.ModePersistent, grants, host, ipcTestStore(t))
					if err != nil {
						t.Fatal(err)
					}
					return receiptPipe(t, ctx, server, capture, drop)
				}
				h := coreclient.Handshake{OptionalCapabilities: caps}
				client, err := coreclient.Open(ctx, connect(allowed, true), h, func(context.Context) (net.Conn, error) { return connect(!allowed, false), nil })
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				var next *coreclient.Client
				if steer {
					_, next, err = client.SteerTurn(ctx, localipc.SteerTurnParams{Workspace: "work", TreeID: treeA, RunID: runID, StartSeq: 1, BindingSeq: 1, Input: "steer"})
				} else {
					_, next, err = client.StartTurn(ctx, localipc.StartTurnParams{Workspace: "work", Input: "start", SessionID: new(treeA)})
				}
				checkCode(t, err, "run_unresolved")
				if next != nil || len(capture.requests) != 1 || host.executions.Load() != 1 {
					t.Fatal("reissued a write after profile grant drift")
				}
			})
		}
	}
}

func TestSharedWriteRecoveryFreezesSelectionAndGrant(t *testing.T) {
	caps := []string{localipc.GroupCore}
	for _, action := range []string{"resume", "replace", "update"} {
		for _, lost := range []string{"", "capability", "instance"} {
			t.Run(fmt.Sprintf("%s/lost=%s", action, lost), func(t *testing.T) {
				ctx := testContext(t)
				host := &sharedReceiptHost{record: sharedReceiptRecord(action)}
				server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
				if err != nil {
					t.Fatal(err)
				}
				capture := &capturedWrites{}
				h := coreclient.Handshake{OptionalCapabilities: caps}
				choice := &localipc.HandoffContext{InputBytes: 1, InputSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("q"))), Include: []string{"1:1:1"}, Exclude: []string{"2:3:1"}}
				client, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), h, func(ctx context.Context) (net.Conn, error) {
					choice.Include[0], choice.Exclude[0], choice.Fresh = "2:2:1", "3:3:1", true
					if lost != "" {
						id, grants := instance, caps
						if lost == "capability" {
							grants = nil
						} else {
							id = treeA
						}
						var err error
						server, err = localipc.NewServer(id, localipc.ModePersistent, grants, host, ipcTestStore(t))
						if err != nil {
							return nil, err
						}
					}
					return receiptPipe(t, ctx, server, capture, false), nil
				})
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				var next *coreclient.Client
				if action == "update" {
					next, err = client.UpdateSharedContext(ctx, localipc.UpdateSharedContextParams{Workspace: "work", TreeID: treeA, BaseHeadSeq: 3, Op: "correct", Text: "sensitive draft", Ref: "2:3:1"})
				} else {
					_, next, err = client.StartTurn(ctx, localipc.StartTurnParams{Workspace: "work", SessionID: new(treeA), Driver: new("codex"), Model: new("desk/model"), Input: "q",
						Handoff: &localipc.HandoffConfirmation{Action: action, ConfirmNew: action == "replace", Context: choice, Confirmed: true, BaseSeq: 3, Body: "history", ConfirmationSHA256: strings.Repeat("a", 64)}})
				}
				if next != nil {
					defer next.Close()
				}
				if lost != "" {
					checkCode(t, err, "run_unresolved")
					if next != nil || len(capture.requests) != 1 {
						t.Fatal("sent after changed grant or instance")
					}
				} else if action == "update" {
					if err != nil || next == nil || len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
						t.Fatal("receipt retrieval changed request", err)
					}
				} else {
					if err != nil || next == nil || len(capture.requests) != 3 {
						t.Fatalf("one start and two read-only checks required, got %d requests, %v", len(capture.requests), err)
					}
					start := readCapturedRequest(t, capture.requests[0])
					check := readCapturedRequest(t, capture.requests[1])
					detail := readCapturedRequest(t, capture.requests[2])
					ctx := start.Params.(localipc.StartTurnParams).Handoff.Context
					if start.Method != "start_turn" || ctx.Include[0] != "1:1:1" || ctx.Exclude[0] != "2:3:1" || ctx.Fresh ||
						check.Method != localipc.GetCommandReceipt || check.RequestID == start.RequestID ||
						check.Params != (localipc.GetCommandReceiptParams{OriginInstance: instance, RequestID: start.RequestID, Method: "start_turn"}) ||
						detail.Method != localipc.GetTurnHandoff || detail.Params != target {
						t.Fatal("lost the original selection or retried a handoff write")
					}
				}
				if host.executions.Load() != 1 {
					t.Fatal("expected one accepted write")
				}
			})
		}
	}
}

func readCapturedRequest(t *testing.T, raw []byte) localipc.Request {
	t.Helper()
	frame, err := localipc.ReadFrame(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return frame.(localipc.Request)
}

func TestHandoffCancelledPreviewIgnoresLateResult(t *testing.T) {
	ctx := testContext(t)
	client, peer := openPeer(t, ctx)
	p := localipc.PrepareHandoffParams{TreeID: treeA, Workspace: "work", Driver: "native", Model: "test/model"}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	first := async(func() (localipc.PrepareHandoffResult, error) { return client.PrepareHandoff(child, p) })
	old := readRequest(t, peer, localipc.PrepareHandoff)
	cancel()
	if got := wait(t, ctx, first); !errors.Is(got.err, context.Canceled) {
		t.Fatalf("cancelled preview: %v", got.err)
	}
	second := async(func() (localipc.PrepareHandoffResult, error) { return client.PrepareHandoff(ctx, p) })
	current := readRequest(t, peer, localipc.PrepareHandoff)
	if old.RequestID == current.RequestID {
		t.Fatal("reused a cancelled preview ID")
	}
	for _, reply := range []struct{ id, text string }{{old.RequestID, strings.Repeat("x", 1<<20)}, {current.RequestID, "new"}} {
		sendFrame(t, peer, localipc.Result{RequestID: reply.id, Value: localipc.PrepareHandoffResult{
			HandoffMetadata: localipc.HandoffMetadata{Source: localipc.HandoffBinding{Selection: handoffTestSelection()}, Target: handoffTestSelection(), Bytes: len(reply.text), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(reply.text)))}, Body: reply.text,
		}})
	}
	if got := wait(t, ctx, second); got.err != nil || got.value.Body != "new" {
		t.Fatalf("next preview length %d: %v", len(got.value.Body), got.err)
	}
}
