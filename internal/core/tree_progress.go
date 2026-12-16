package core

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
)

type progressRecord struct {
	RunID      string             `json:"run_id"`
	TaskID     string             `json:"task_id"`
	StartSeq   int64              `json:"start_seq"`
	BackendRef string             `json:"backend_ref"`
	Point      driver.ResumePoint `json:"point"`
}

type codexTurn struct {
	backend backendIdentity
	id      string
}

// Registration is evidence from Open. A subsequent successful turn cannot
// supply it on behalf of a UUID that was opened without that evidence.
func (s *treeState) checkProgressStart(row startRecord) error {
	next := driver.Selection(row.Selection)
	bound, known := s.rootBackends[identityOf(next)]
	if row.CodexToolsSHA256 == "" {
		if next.Driver == codex.ID && row.Binding.HostTools.RecallRegistered &&
			(!known || bound.toolsSHA256 != codex.ToolsSHA256(row.Binding.registeredTools(next), bound.registrationLanguage)) {
			return driver.BindingMismatch
		}
		return nil
	}
	if known || next.Driver != codex.ID || row.Profile != (profileRecord{}) || row.WorkflowAttempt != nil ||
		row.InputVersion != inputVersion || row.Binding.Identity == "" ||
		row.CodexToolsSHA256 != codex.ToolsSHA256(row.Binding.registeredTools(next), row.PromptLanguage) {
		return errors.New("invalid initial Codex registrations")
	}
	return nil
}

func (s *treeState) activeSharedRoot(runID, taskID string, startSeq int64, backendRef string) bool {
	root := s.view.TreeID
	call := s.calls[root]
	bound := s.rootBackends[identityOf(s.selection)]
	return s.allowsShared() && runID != "" && s.active == runID && taskID == root &&
		call.seq == startSeq && call.state == running && call.started && !s.cancelledScope(root) &&
		s.rulesReady(root) && s.handoffReady() && call.selection == s.selection &&
		backendRef == s.selection.BackendRef && bound.effectiveRun == runID &&
		bound.effectiveSeq == s.selectionSeq && bound.progressRun != runID
}

func (s *treeState) checkProgress(row progressRecord) error {
	bound := s.rootBackends[identityOf(s.selection)]
	if !s.activeSharedRoot(row.RunID, row.TaskID, row.StartSeq, row.BackendRef) ||
		!row.Point.ValidFor(s.selection.Driver) {
		return errors.New("backend progress does not match the active root")
	}
	if s.selection.Driver == driver.NativeID {
		if row.Point.LastMessageID <= bound.point.LastMessageID {
			return errors.New("Native progress did not advance")
		}
	} else if row.Point.ToolsSHA256 != bound.toolsSHA256 || s.codexTurns[codexTurn{identityOf(s.selection), row.Point.TurnID}] {
		return errors.New("Codex progress reused a turn or changed registrations")
	}
	return nil
}

func (s *treeState) resumeTarget(target driver.Selection) (rootBinding, driver.ResumePoint, error) {
	previous, ok := s.sharedTarget(target)
	if !ok {
		return rootBinding{}, driver.ResumePoint{}, nil
	}
	bound := s.rootBackends[identityOf(previous)]
	old := rootBinding{Seq: bound.effectiveSeq, Selection: selectionRecord(previous)}
	if bound.progressRun != bound.effectiveRun || s.runs[bound.effectiveRun] != completed ||
		!bound.point.ValidFor(previous.Driver) || s.sharedWithdrawn(previous) {
		return old, driver.ResumePoint{}, driver.HandoffResumeUnverified
	}
	return old, bound.point, nil
}
