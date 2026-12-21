package core

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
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

func (s *treeState) checkProgress(row progressRecord, rule v2DriverRule) error {
	if !s.activeSharedRoot(row.RunID, row.TaskID, row.StartSeq, row.BackendRef) {
		return errors.New("backend progress does not match the active root")
	}
	key := identityOf(s.selection)
	if s.selection.Driver == v2Antigravity && (s.calls[row.TaskID].mainCall == 0 || len(s.view.PartialText) != 1 || s.agyToolRun == row.RunID) {
		return errors.New("Antigravity progress requires a dispatched call and a text-only reply")
	}
	return rule.checkProgress(row.Point, s.rootBackends[key], s.codexTurns[codexTurn{key, row.Point.TurnID}])
}

func (s *treeState) resumeTarget(target driver.Selection, rule v2DriverRule) (rootBinding, driver.ResumePoint) {
	previous, ok := s.sharedTarget(target)
	if !ok {
		return rootBinding{}, driver.ResumePoint{}
	}
	bound := s.rootBackends[identityOf(previous)]
	old := rootBinding{Seq: bound.effectiveSeq, Selection: selectionRecord(previous)}
	valid := rule.validProgress
	if bound.progressRun != bound.effectiveRun || s.runs[bound.effectiveRun] != completed ||
		valid == nil || !valid(bound.point) || s.reuseBlock(previous) != "" {
		return old, driver.ResumePoint{}
	}
	return old, bound.point
}

func (s *treeState) retireRewoundProgress(seq int64) {
	for id, bound := range s.rootBackends {
		if s.conversation.hidden[bound.effectiveRun] == seq || s.conversation.hidden[bound.progressRun] == seq {
			s.shared.withdrawnBackends[id] = true
		}
		if s.shared.withdrawnBackends[id] {
			bound.point, bound.progressRun = driver.ResumePoint{}, ""
			s.rootBackends[id] = bound
		}
	}
}
