package core

import (
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const (
	steerQueued    = "steer.queued"
	steerState     = "steer.state"
	steerSending   = "sending"
	steerApplied   = "applied"
	steerUnknown   = "unknown"
	steerDeferred  = "deferred"
	steerHeld      = "held"
	steerWithdrawn = "withdrawn"
	steerContinued = "continued"
)

type steerQueuedRecord struct {
	RunID      string       `json:"run_id"`
	SteerID    string       `json:"steer_id"`
	StartSeq   int64        `json:"start_seq"`
	BindingSeq int64        `json:"binding_seq"`
	Input      *inputRecord `json:"input"`
}

type steerStateRecord struct {
	RunID   string `json:"run_id"`
	SteerID string `json:"steer_id"`
	State   string `json:"state"`
}

type steerSource struct {
	RunID string   `json:"run_id"`
	IDs   []string `json:"ids"`
}

func (s *steerSource) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"run_id": &s.RunID, "ids": &s.IDs}, nil)
}

// Only committed descriptors live in the projection. Raw text and grants
// belong to the original turn and cannot be recovered by replay.
type steerEntry struct {
	steerQueuedRecord
	seq, updated  int64
	state, target string
}

func (e steerEntry) pending() bool { return e.state == queued || e.state == steerDeferred }

var errInvalidSteer = errors.New("invalid committed turn steering transition")

func (s *treeState) acceptsSteering() bool {
	if s.active == "" || s.steerMedia || s.workflow != nil || !s.handoffReady() || s.selectionSeq == 0 || s.reuseBlock(s.selection) != "" {
		return false
	}
	for _, id := range s.pendingSteers {
		e := s.steers[id]
		if e.state == steerUnknown || e.BindingSeq != s.selectionSeq {
			return false
		}
	}
	return true
}

func (s *treeState) checkSteerQueued(seq int64, r steerQueuedRecord) error {
	if !s.acceptsSteering() || s.active != r.RunID || !localipc.ValidSteerID(r.SteerID) ||
		r.StartSeq != s.calls[s.view.TreeID].seq || r.BindingSeq != s.selectionSeq || s.steers[r.SteerID].seq != 0 ||
		len(s.pendingSteers) >= localipc.MaxSteers || r.Input == nil || r.Input.State == inputUnrecorded ||
		r.Input.Ref != nil && r.Input.Ref.Bytes > localipc.HistoryInputInlineBytes {
		return errInvalidSteer
	}
	return r.Input.check(inputVersion, inputUser, ParentRef{TreeID: s.view.TreeID, TaskID: s.view.TreeID, RunID: r.RunID, Seq: seq})
}

func (s *treeState) checkSteerState(r steerStateRecord) error {
	e, ok := s.steers[r.SteerID]
	if !ok || e.RunID != r.RunID {
		return errInvalidSteer
	}
	if r.State == steerWithdrawn && (e.pending() || e.state == steerHeld) {
		return nil
	}
	if r.State == steerHeld && e.pending() {
		return nil
	}
	if s.active != r.RunID || len(s.pendingSteers) == 0 || s.pendingSteers[0] != r.SteerID {
		return errInvalidSteer
	}
	switch r.State {
	case steerSending:
		if e.state == queued && e.BindingSeq == s.selectionSeq {
			return nil
		}
	case steerApplied, steerDeferred, steerUnknown:
		if e.state == steerSending {
			return nil
		}
	}
	return errInvalidSteer
}

func (s *treeState) sameSteerBinding(selection driver.Selection, b sessionBinding) bool {
	old := s.rootEvidence()
	return s.selection == selection && old.same(b) && old.PermissionMode == b.PermissionMode &&
		old.ACPModeSHA256 == b.ACPModeSHA256 && old.Drawing.Active == b.Drawing.Active
}

func (s *treeState) checkSteerSource(row startRecord) error {
	source := row.SteeredFrom
	if source == nil {
		return nil
	}
	if s.workflow != nil || row.Handoff != nil || row.hasMedia() || row.Input == nil || row.Input.State == inputUnrecorded || source.RunID != s.lastRun || s.runs[source.RunID] != completed ||
		row.InstanceID != s.instance || row.PromptLanguage != s.promptLanguage || !s.sameSteerBinding(driver.Selection(row.Selection), row.Binding) ||
		len(source.IDs) == 0 || !slices.Equal(source.IDs, s.pendingSteers) {
		return errInvalidSteer
	}
	for _, id := range source.IDs {
		e := s.steers[id]
		if !e.pending() || e.BindingSeq != s.selectionSeq || e.RunID != source.RunID || e.Input.State == inputWithheld && row.Input.State != inputWithheld {
			return errInvalidSteer
		}
	}
	return nil
}

func (s *treeState) applySteerState(seq int64, id, state, target string) {
	e := s.steers[id]
	e.state, e.target, e.updated = state, target, seq
	s.steers[id] = e
	if state == steerApplied || state == steerUnknown {
		s.shared.addDependency(e.RunID, e.Input)
		kind := ""
		if state == steerApplied {
			kind = "steer"
		}
		s.notebookInput(seq, kind, e.Input)
	}
	if state == steerApplied {
		s.addSharedInput(seq, "steer", *e.Input)
		turn := &s.handoffHistory.recent[0]
		turn.steers = append(turn.steers, id)
	}
	if state == steerApplied || state == steerWithdrawn || state == steerHeld {
		if i := slices.Index(s.pendingSteers, id); i >= 0 {
			s.pendingSteers = slices.Delete(s.pendingSteers, i, i+1)
		}
	}
}

func (s *treeState) finishSteers(seq int64, row finishRecord) {
	hold := row.State != completed
	for _, id := range s.pendingSteers {
		e := s.steers[id]
		if e.state == steerSending {
			s.applySteerState(seq, id, steerUnknown, "")
			hold = true
		}
		if e.state == steerUnknown || e.BindingSeq != s.selectionSeq {
			hold = true
		}
	}
	if hold {
		for _, id := range slices.Clone(s.pendingSteers) {
			if s.steers[id].pending() {
				s.applySteerState(seq, id, steerHeld, "")
			}
		}
		s.pendingSteers = nil
	}
}

func (s *treeState) startSteers(seq int64, row startRecord) {
	for _, id := range slices.Clone(s.pendingSteers) {
		if row.SteeredFrom != nil {
			s.applySteerState(seq, id, steerContinued, row.RunID)
		} else {
			s.applySteerState(seq, id, steerHeld, "")
		}
	}
	s.pendingSteers = nil
}
