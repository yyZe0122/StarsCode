package core

import "github.com/yyZe0122/starscode/v2/internal/localipc"

// candidateNotice is shared by committed publications and both history
// projections. Copy only the fields validated for display at this sequence.
// A frozen binding alone is not evidence of a first multi-candidate call.
func candidateNotice(treeID string, seq int64, record any) *localipc.CandidateNotice {
	var pick *profileCandidate
	var exhausted *candidateExhaustion
	switch r := record.(type) {
	case startRecord:
		if r.CandidateCount >= 2 {
			pick = r.Binding.Candidate
		}
	case taskAdmissionRecord:
		if r.CandidateCount >= 2 {
			pick = r.Binding.Candidate
		}
	case candidateSwitchRecord:
		pick, seq = r.Binding.Candidate, r.AdmissionSeq
	case finishRecord:
		exhausted = r.CandidateExhausted
	case outputRecord:
		if r.Event.Type == "task_end" && r.Event.TaskID != "" && r.Event.TaskID != treeID {
			exhausted = r.CandidateExhausted
		}
	}
	if exhausted != nil {
		seq = exhausted.AdmissionSeq
		pick = &profileCandidate{Source: exhausted.Source, Steps: exhausted.Steps}
	}
	if pick == nil || pick.Source != "profile" {
		return nil
	}
	n := &localipc.CandidateNotice{AdmissionSeq: seq, Source: pick.Source, Steps: make([]localipc.CandidateStep, len(pick.Steps))}
	for i, s := range pick.Steps {
		n.Steps[i] = localipc.CandidateStep{Driver: s.Driver, Model: s.Model, Effort: s.Effort, Reason: s.Reason, DuplicateOf: s.DuplicateOf}
	}
	return n
}
