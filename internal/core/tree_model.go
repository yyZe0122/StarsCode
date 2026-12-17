package core

import (
	"cmp"
	"context"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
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
	Inclusive bool `json:"inclusive_prompt"`
}

// Host-side summary requests are independent of the conversation usage
// stream. Their receipts do not authorize or confirm a handoff.
type modelMeasureRecord struct {
	CallSeq int64       `json:"call_seq"`
	Usage   strictUsage `json:"usage"`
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

func (s *treeState) validUsageBaseline(row usageBaselineRecord) bool {
	call := s.calls[row.TaskID]
	if row.RunID == "" || row.RunID != s.active || row.AdmissionSeq != call.seq || call.state != running ||
		!call.started || !call.resumed || call.mainCall != 0 || s.cancelledScope(row.TaskID) ||
		call.selection.Driver != codex.ID || call.selection.BackendRef != row.BackendRef {
		return false
	}
	prev, next := s.backendUsage(row.TaskID), providerapi.Usage(row.Total)
	prev.Reported = 0
	_, valid := addBackendUsage(providerapi.Usage{}, &next)
	return valid && next.Reported == 0 && next.Cost == (providerapi.Cost{}) && next != prev &&
		next.TotalTokens >= prev.TotalTokens && next.InputTokens >= prev.InputTokens && next.OutputTokens >= prev.OutputTokens &&
		next.CacheReadTokens >= prev.CacheReadTokens && next.CacheWriteTokens >= prev.CacheWriteTokens && next.ReasoningTokens >= prev.ReasoningTokens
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
	root := id == s.view.TreeID
	binding := s.nodes[id].binding
	if root {
		binding = s.rootBackends[identityOf(call.selection)].binding
	}
	switch row.Purpose {
	case "compact":
		return call.selection.Driver == driver.NativeID && (row.ModelRef == binding.Compact.Model || row.ModelRef == call.selection.Model)
	case "handoff":
		a := s.handoffs[row.RunID]
		return root && a.record.Delivery != nil && a.record.Delivery.Import != nil && a.appliedSeq == 0 && a.product == nil && call.handoffCall == 0 && a.record.Delivery.Import.Compact.Model == row.ModelRef
	case "drawing":
		if !call.generateImage {
			return root && call.drawingCall == 0 && binding.Drawing.Active && binding.Drawing.target(call.selection.Model) == row.ModelRef && s.handoffReady() && s.rulesReady(id)
		}
	}
	return row.Purpose == s.modelPurpose(id) && row.ModelRef == call.selection.Model && (call.selection.Driver == driver.NativeID || call.mainCall == 0)
}

func (s *treeState) applyModelCall(seq int64, row modelCallRecord) {
	call := s.calls[row.TaskID]
	switch row.Purpose {
	case "compact":
		call.compactCall = seq
	case "drawing":
		if call.generateImage {
			call.mainCall = seq
		} else {
			call.drawingCall = seq
		}
	case "handoff":
		call.handoffCall = seq
	default:
		call.mainCall = seq
	}
	s.calls[row.TaskID] = call
}

func (c *Core) recordModelCall(call *scheduledCall, attempt int) driver.ModelCall {
	t, ref := call.run.tree, call.ref
	return func(model, modelID, purpose string, inclusive bool) error {
		t.mu.Lock()
		defer t.mu.Unlock()
		s := t.state
		current := s.calls[ref.TaskID]
		if current.seq != ref.Seq || len(current.rejectedTargets) != attempt {
			return context.Canceled
		}
		model = cmp.Or(model, current.selection.Model)
		provider, key, _ := driver.SplitModelRef(model)
		row := modelCallRecord{RunID: ref.RunID, TaskID: ref.TaskID, AdmissionSeq: ref.Seq, Inclusive: inclusive,
			ModelUsageKey: localipc.ModelUsageKey{ProviderID: provider, ModelRef: model, ModelID: cmp.Or(modelID, key), Purpose: cmp.Or(purpose, s.modelPurpose(ref.TaskID))}}
		return c.commitRunning(call, modelCalled, row)
	}
}

func (c *Core) measureImport(call *scheduledCall, u providerapi.Usage) error {
	if u == (providerapi.Usage{}) {
		return nil
	}
	t := call.run.tree
	t.mu.Lock()
	defer t.mu.Unlock()
	return c.commitRunning(call, modelMeasured, modelMeasureRecord{CallSeq: t.state.calls[call.ref.TaskID].handoffCall, Usage: strictUsage(u)})
}
