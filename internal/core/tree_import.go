package core

import (
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const handoffCompacted = "handoff.compacted"

type compactedRecord struct {
	RunID              string `json:"run_id"`
	TaskID             string `json:"task_id"`
	StartSeq           int64  `json:"start_seq"`
	BackendRef         string `json:"backend_ref"`
	ConfirmationSHA256 string `json:"confirmation_sha256"`
	localipc.HandoffImportResult
}

func (r *compactedRecord) UnmarshalJSON(raw []byte) error {
	var reason *string
	err := decodeRecordFields(raw, map[string]any{
		"run_id": &r.RunID, "task_id": &r.TaskID, "start_seq": &r.StartSeq, "backend_ref": &r.BackendRef,
		"confirmation_sha256": &r.ConfirmationSHA256, "mode": &r.Mode, "attempted": &r.Attempted, "bytes": &r.Bytes, "sha256": &r.SHA256,
	}, map[string]any{"reason": &reason})
	if reason != nil {
		if *reason == "" {
			return driver.InvalidHandoff
		}
		r.Reason = *reason
	}
	return err
}

func (p importPlan) permits(r localipc.HandoffImportResult) bool {
	if r.Bytes < 1 || r.Bytes > driver.MaxHandoffBytes || !ruleHashPattern.MatchString(r.SHA256) {
		return false
	}
	if p.mode() == "local" {
		return r.Mode == "local" && !r.Attempted && r.Reason == p.Reason
	}
	if r.Mode == "model" {
		return r.Attempted && r.Reason == ""
	}
	if r.Mode != "local" {
		return false
	}
	switch r.Reason {
	case "unavailable":
		return !r.Attempted
	case "overflow":
		return true
	case "invalid", "failed":
		return r.Attempted
	}
	return false
}

func (s *treeState) pendingImport(row compactedRecord) *importPlan {
	a, ok := s.handoffs[row.RunID]
	call := s.calls[row.TaskID]
	if !ok || !s.allowsShared() || s.active != row.RunID || row.TaskID != s.view.TreeID || call.seq != row.StartSeq ||
		!call.started || call.state != running || s.cancelledScope(row.TaskID) || call.selection != a.target ||
		a.target.BackendRef != row.BackendRef || a.appliedSeq != 0 || a.product != nil || a.record.Action != "replace" ||
		a.record.ConfirmationSHA256 != row.ConfirmationSHA256 || a.record.Source != s.rootBinding() {
		return nil
	}
	return a.record.Delivery.Import
}
