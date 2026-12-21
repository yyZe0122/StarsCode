package core

import "slices"

const (
	contextRecall    = "context.recall"
	contextReceived  = "context.received"
	maxRecallQueries = 32
	maxRecallItems   = 8
	maxRecallBytes   = 10000
)

type recallRecord struct {
	RunID      string   `json:"run_id"`
	TaskID     string   `json:"task_id"`
	StartSeq   int64    `json:"start_seq"`
	BackendRef string   `json:"backend_ref"`
	Refs       []string `json:"refs"`
}

type receivedRecord struct {
	RecallSeq int64 `json:"recall_seq"`
}

func (s *treeState) recallReady(row recallRecord) bool {
	return s.activeSharedRoot(row.RunID, row.TaskID, row.StartSeq, row.BackendRef) &&
		s.rootEvidence().HostTools.RecallRegistered && !s.calls[row.TaskID].generateImage
}

func (s *treeState) checkRecall(row recallRecord) error {
	if s.shared.recallCount >= maxRecallQueries || !s.validRecall(row) {
		return errInvalidShared
	}
	return nil
}

func (s *treeState) validRecall(row recallRecord) bool {
	if !s.recallReady(row) || len(row.Refs) == 0 || len(row.Refs) > maxRecallItems {
		return false
	}
	var source, part int64
	for _, ref := range row.Refs {
		src, n, ok := s.shared.resolve(ref)
		if !ok || src.seq < source || src.seq == source && n <= part ||
			s.runEnds[src.run] == 0 || src.run == s.active || src.requires&^s.selection.Permission != 0 ||
			s.shared.runs[src.run].restricted && src.kind != "input" && src.kind != "steer" ||
			s.sharedState(src, n, s.selection) == "excluded" {
			return false
		}
		source, part = src.seq, n
	}
	return true
}

// A write to a pipe can expose an excerpt even without a completion echo.
// Keep this evidence independently of progress and the eventual run state.
func (s *treeState) applyRecall(seq int64, row recallRecord) {
	h := &s.shared
	if h.pendingRecalls == nil {
		h.pendingRecalls = make(map[int64]recallRecord)
	}
	h.recallCount++
	row.Refs = slices.Clone(row.Refs)
	h.pendingRecalls[seq] = row
	id := identityOf(s.selection)
	for _, ref := range row.Refs {
		src, _, _ := h.resolve(ref)
		h.expose(src.seq, id)
	}
}

func (s *treeState) canReceive(seq int64) bool {
	row, ok := s.shared.pendingRecalls[seq]
	return ok && s.validRecall(row)
}

func (s *treeState) applyReceived(seq int64) {
	h := &s.shared
	id := identityOf(s.selection)
	for _, ref := range h.pendingRecalls[seq].Refs {
		h.known[sharedReceipt{id, ref}] = true
	}
	delete(h.pendingRecalls, seq)
}
