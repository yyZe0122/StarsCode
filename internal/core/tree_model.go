package core

import (
	"cmp"
	"context"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	modelCalled   = "model.called"
	modelMeasured = "model.measured"
)

// Tree ID + event sequence is a unique call ID, even across retries on
// the same admission. Never publish a private execution binding on the bus.
type modelCallRecord struct {
	RunID        string `json:"run_id"`
	TaskID       string `json:"task_id"`
	AdmissionSeq int64  `json:"admission_seq"`
	localipc.ModelUsageKey
	Inclusive bool                  `json:"inclusive_prompt"`
	Price     *session.UsagePrice   `json:"price,omitempty"`
	Budget    *localipc.ModelBudget `json:"budget,omitempty"`
	Followup  *workflowAskBinding   `json:"followup,omitempty"`
}

// Private accounting for host requests and interrupted Native dispatches.
// A receipt cannot publish a reply or confirm delivery.
type modelMeasureRecord struct {
	CallSeq        int64       `json:"call_seq"`
	Usage          strictUsage `json:"usage"`
	FollowupSHA256 string      `json:"followup_sha256,omitempty"`
}

// A resume can recover usage missing from an interrupted turn. Only the
// backend baseline advances. Neither model nor profile totals consume this row.
type usageBaselineRecord struct {
	RunID        string      `json:"run_id"`
	TaskID       string      `json:"task_id"`
	AdmissionSeq int64       `json:"admission_seq"`
	BackendRef   string      `json:"backend_ref"`
	Total        strictUsage `json:"total"`
}

func (s *treeState) validUsageBaseline(row usageBaselineRecord, rule v2DriverRule) bool {
	call := s.calls[row.TaskID]
	if row.RunID == "" || row.RunID != s.active || row.AdmissionSeq != call.seq || call.state != running ||
		!call.started || !call.resumed || call.mainCall != 0 || s.cancelledScope(row.TaskID) ||
		call.selection.BackendRef != row.BackendRef {
		return false
	}
	return rule.validBaseline(s.backendUsage(row.TaskID), providerapi.Usage(row.Total))
}

func (s *treeState) modelPurpose(id string) string {
	switch {
	case s.workflow != nil:
		return "workflow"
	case id != s.view.TreeID:
		return "subtask"
	case s.calls[id].generateImage:
		return "drawing"
	case s.rootProfile.Ref != (driver.ProfileRef{}):
		return "role"
	default:
		return "chat"
	}
}

func (s *treeState) validModelCall(row modelCallRecord) bool {
	id := row.TaskID
	call := s.calls[id]
	if row.RunID == "" || row.RunID != s.active || row.AdmissionSeq != call.seq || call.state != running || !call.started || s.cancelledScope(id) || !row.ModelUsageKey.Valid() {
		return false
	}
	if row.Price != nil && (!row.Price.ValidFor(row.Inclusive) || !s.textPriceEligible(row)) {
		return false
	}
	if row.Followup != nil {
		return s.validAskCall(row)
	}
	if row.Budget != nil && (row.Purpose != "workflow" || call.selection.Driver != driver.NativeID || !row.Budget.Valid()) {
		return false
	}
	root := id == s.view.TreeID
	binding := s.nodes[id].binding
	if root {
		binding = s.rootBackends[identityOf(call.selection)].binding
	}
	switch row.Purpose {
	case "compact":
		return call.selection.Driver == driver.NativeID && (row.ModelRef == binding.Compact.Model && binding.Compact.Unavailable == "" || row.ModelRef == call.selection.Model)
	case "handoff":
		a := s.handoffs[row.RunID]
		return root && a.record.Delivery != nil && a.record.Delivery.Import != nil && a.appliedSeq == 0 && a.product == nil && call.handoffCall == 0 && a.record.Delivery.Import.Compact.Model == row.ModelRef
	case "drawing":
		if !call.generateImage {
			return root && call.drawingCall == 0 && binding.Drawing.Active && binding.Drawing.Dedicated.Unavailable == "" && binding.Drawing.target(call.selection.Model) == row.ModelRef && s.handoffReady() && s.rulesReady(id)
		}
	}
	if call.selection.Driver == v2Antigravity && (row.Inclusive || !s.rulesReady(id)) {
		return false
	}
	return row.Purpose == s.modelPurpose(id) && row.ModelRef == call.selection.Model && (call.selection.Driver == driver.NativeID || call.mainCall == 0)
}

func (s *treeState) applyModelCall(seq int64, row modelCallRecord) {
	if row.Followup != nil {
		s.recordFollowupCall(seq, row)
		return
	}
	call := s.calls[row.TaskID]
	switch row.Purpose {
	case "compact":
		call.compactCall, call.compactMeasured = seq, false
	case "drawing":
		if call.generateImage {
			call.mainCall, call.mainMeasured = seq, false
		} else {
			call.drawingCall, call.drawingMeasured = seq, false
		}
	case "handoff":
		call.handoffCall = seq
	default:
		call.mainCall, call.mainMeasured = seq, false
		call.mainBudget = row.Budget
		if row.Purpose == "workflow" && row.TaskID != s.view.TreeID && call.selection.Driver == driver.NativeID {
			call.planetModel = &row
		}
	}
	s.calls[row.TaskID] = call
}

// Normal usage events and private receipts consume the same slot. Official
// streams can have multiple deltas, but their host drawing is still Native.
func (call *taskCall) nativeSlot(purpose string) (int64, *bool) {
	switch purpose {
	case "image":
		return call.drawingCall, &call.drawingMeasured
	case "compact":
		return call.compactCall, &call.compactMeasured
	default:
		if call.selection.Driver == driver.NativeID {
			return call.mainCall, &call.mainMeasured
		}
		return 0, nil
	}
}

func (call *taskCall) openNativeSlot(seq int64) (string, bool) {
	if seq <= 0 || call.state != running || !call.started {
		return "", false
	}
	for _, purpose := range [...]string{"", "compact", "image"} {
		if current, measured := call.nativeSlot(purpose); current == seq && !*measured {
			return purpose, true
		}
	}
	return "", false
}

// The event sequence is unique in this tree. Only a current, unconsumed
// slot can receive a private measurement, including during cancellation.
func (s *treeState) nativeMeasureTask(seq int64) (id, purpose string) {
	if s.active == "" || !s.handoffReady() {
		return "", ""
	}
	for id, call := range s.calls {
		if purpose, ok := call.openNativeSlot(seq); ok {
			return id, purpose
		}
	}
	return "", ""
}

func (c *Core) recordModelCall(call *scheduledCall, attempt int) driver.NativeCall {
	t, ref := call.run.tree, call.ref
	return func(model, modelID, purpose string, inclusive bool) (func(providerapi.Usage) error, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.lease.Load() != call.run {
			return nil, context.Canceled
		}
		s := t.state
		current := s.calls[ref.TaskID]
		if current.seq != ref.Seq || len(current.rejectedTargets) != attempt {
			return nil, context.Canceled
		}
		model = cmp.Or(model, current.selection.Model)
		provider, key, _ := driver.SplitModelRef(model)
		row := modelCallRecord{RunID: ref.RunID, TaskID: ref.TaskID, AdmissionSeq: ref.Seq, Inclusive: inclusive,
			ModelUsageKey: localipc.ModelUsageKey{ProviderID: provider, ModelRef: model, ModelID: cmp.Or(modelID, key), Purpose: cmp.Or(purpose, s.modelPurpose(ref.TaskID))}}
		if current.selection.Driver == driver.NativeID || row.Purpose == "handoff" {
			m, err := call.run.snapshot.Resolve(model)
			if err == nil && m.ModelID == row.ModelID {
				// rootMedia includes earlier attachments authorized for replay.
				hasMedia := call.parent == nil && len(call.run.rootMedia) != 0 && row.Purpose != "compact" && row.Purpose != "handoff"
				if modelID != "" && !hasMedia && s.textPriceEligible(row) {
					row.Price = dispatchPrice(m)
				}
				// Only the ordinary Native workflow stream uses the full allowance.
				if row.Purpose == "workflow" {
					row.Budget = new(localipc.ModelBudget(m.Budget))
				}
			}
		}
		if err := c.commitRunning(call, modelCalled, row); err != nil {
			return nil, err
		}
		seq := t.state.view.Seq
		return func(u providerapi.Usage) error {
			return c.measureNative(call, attempt, seq, u)
		}, nil
	}
}

func (c *Core) measureNative(call *scheduledCall, attempt int, seq int64, u providerapi.Usage) error {
	if u == (providerapi.Usage{}) {
		return nil
	}
	t := call.run.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.problem != nil || t.lease.Load() != call.run || t.state.active != call.ref.RunID {
		return context.Canceled
	}
	current := t.state.calls[call.ref.TaskID]
	if current.seq != call.ref.Seq || len(current.rejectedTargets) != attempt {
		return context.Canceled
	}
	if _, open := current.openNativeSlot(seq); !open && current.handoffCall != seq {
		return nil // The normal usage event already settled this call, or its slot was retired.
	}
	row := modelMeasureRecord{CallSeq: seq, Usage: strictUsage(u)}
	return c.commitWithConfirmation(call.cleanup, call.cleanup, t, modelMeasured, row)
}
