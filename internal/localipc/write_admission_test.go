package localipc

import (
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type writeAdmissionHost struct {
	taskHistoryTestHost
	configManageHost
	modelRulesHost
	steeringHost
	hold    <-chan struct{}
	release chan struct{}
}

func (h *writeAdmissionHost) CancelRun(RunParams) error {
	h.cancels.Add(1)
	<-h.hold
	return nil
}

func (h *writeAdmissionHost) wait() {
	h.calls.Add(1)
	<-h.release
}

func (h *writeAdmissionHost) StartTurn(StartTurnParams) (StartTurnResult, error) {
	h.wait()
	return StartTurnResult{TreeID: testTree, RunID: testInstance}, nil
}

func (h *writeAdmissionHost) ConfigApply(ConfigApplyParams) (ConfigWriteResult, error) {
	h.wait()
	return ConfigWriteResult{ConfigWrite: ConfigWriteReceipt{SavedRevision: indexKey}}, nil
}

func (h *writeAdmissionHost) ModelRuleSave(p ModelRuleSaveParams) (ModelRuleSaveResult, error) {
	h.wait()
	return ModelRuleSaveResult{Receipt: ModelRuleReceipt{PreviewRevision: p.PreviewRevision, Revision: indexKey}}, nil
}

func (h *writeAdmissionHost) SteerTurn(id string, _ SteerTurnParams) (SteerTurnResult, error) {
	h.wait()
	return SteerTurnResult{SteerID: id, QueuedSeq: 2}, nil
}

func TestWriteControlAdmission(t *testing.T) {
	draft := ModelRuleDraft{Target: ModelRuleTarget{Scope: "global", Model: "p/chat"}, ExpectedRevision: indexKey, Text: "rule"}
	for _, tc := range []struct {
		method string
		params any
	}{
		{methodStartTurn, StartTurnParams{Workspace: "w", Input: "start"}},
		{ConfigApply, ConfigApplyParams{ExpectedRevision: indexKey, Ops: []providerconfig.Operation{{Op: "delete_provider", ProviderID: "p"}}}},
		{ModelRuleSave, ModelRuleSaveParams{Draft: draft, PreviewRevision: indexKey}},
		{SteerTurn, SteerTurnParams{Workspace: "w", TreeID: testTree, RunID: testInstance, StartSeq: 1, BindingSeq: 1, Input: "more"}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := &writeAdmissionHost{hold: t.Context().Done(), release: make(chan struct{})}
				release := sync.OnceFunc(func() { close(h.release) })
				defer release()
				caps := []string{GroupCore, GroupProfiles}
				s := testServer(t, h, caps...)
				// Each waiter needs a slot, even when all 31 share one host call.
				open := func() (*Client, <-chan error) {
					t.Helper()
					peer, done := startPeer(t, s, nil)
					c, err := NewClient(peer, Hello{Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: caps})
					if err != nil {
						t.Fatal(err)
					}
					for range 31 {
						sendClient(t, c, "held", methodCancelRun, RunParams{TreeID: testTree, RunID: testInstance})
					}
					return c, done
				}

				first, done := open()
				sendClient(t, first, "held", tc.method, tc.params)
				mustError(t, mustClientRead(t, first), "held", "request_id_conflict")
				sendClient(t, first, "accepted", tc.method, tc.params)
				synctest.Wait()
				r := s.writes["accepted"]
				if r == nil || h.calls.Load() != 1 {
					t.Fatalf("slot 32 after conflict: receipt = %t, calls = %d", r != nil, h.calls.Load())
				}
				// One-way late acknowledgements neither reserve a control
				// slot nor collide with an admitted write of the same ID.
				if err := first.SubscribeApplied("accepted", 1); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if s.writes["accepted"] != r || h.calls.Load() != 1 {
					t.Fatal("late acknowledgement affected the admitted write")
				}
				sendClient(t, first, "overflow", tc.method, tc.params)
				if err := awaitValue(t, done); !errors.Is(err, errSlowClient) {
					t.Fatalf("slot 33: %v", err)
				}
				synctest.Wait()
				if len(s.writes) != 2 || s.writes["overflow"] != nil || h.calls.Load() != 1 {
					t.Fatalf("overflow registered a write: receipts = %d, calls = %d", len(s.writes), h.calls.Load())
				}

				retry, _ := open()
				sendClient(t, retry, "accepted", tc.method, tc.params)
				synctest.Wait()
				release()
				got, ok := mustClientRead(t, retry).(Result)
				if !ok || got.RequestID != "accepted" {
					t.Fatalf("pending retry: %#v", got)
				}
				sendClient(t, retry, "accepted", tc.method, tc.params)
				if again := mustClientRead(t, retry); again != got {
					t.Fatalf("completed retry: %#v, want %#v", again, got)
				}
				mustPing(t, retry)
				if s.writes["accepted"] != nil || h.calls.Load() != 1 || h.cancels.Load() != 1 {
					t.Fatalf("retries changed receipt or repeated host work: calls = %d, cancels = %d", h.calls.Load(), h.cancels.Load())
				}
			})
		})
	}
}
