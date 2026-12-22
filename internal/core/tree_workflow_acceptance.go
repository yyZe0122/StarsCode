package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// The tree event carries the ordered decisions and immutable versions. The
// supervisor's actual words live in one private input, in the same order.
type workflowCheckRecord struct {
	RequirementSeq int64                   `json:"requirement_seq"`
	Verdict        string                  `json:"verdict"`
	HasBasis       bool                    `json:"has_basis,omitempty"`
	Evidence       *workflowEvidenceRecord `json:"evidence,omitempty"`
}

type workflowEvidenceRecord struct {
	driver.WorkflowEvidenceRef
	ResultSeq int64  `json:"result_seq"`
	SHA256    string `json:"sha256"`
}

func (r *workflowCheckRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"requirement_seq": &r.RequirementSeq, "verdict": &r.Verdict,
	}, map[string]any{"has_basis": &r.HasBasis, "evidence": &r.Evidence})
}

func (r *workflowEvidenceRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"node_id": &r.NodeID, "attempt_no": &r.AttemptNo, "port_id": &r.PortID,
		"result_seq": &r.ResultSeq, "sha256": &r.SHA256,
	}, nil)
}

type workflowAcceptance struct {
	seq      int64
	checks   []workflowCheckRecord
	basis    notebookEntry
	counts   localipc.WorkflowAcceptance
	approved bool
}

// The first run.started is the goal, including when its private text is
// withheld. Later starts are supervision turns. Acknowledging a supplement
// consumes only its pending status, never its place in the acceptance list.
func (s *treeState) workflowRequirementSeqs() []int64 {
	seqs := []int64{1}
	for _, id := range s.notebook.order {
		for _, src := range s.notebook.runs[id].local {
			if src.kind == "supplement" {
				seqs = append(seqs, src.seq)
			}
		}
	}
	return seqs
}

// A typed negative applies to every item citing that producer. Without
// such a link it remains a failure against the overall goal. Never assign
// it to an unrelated supplement based on prose.
func (s *treeState) acceptanceFailures(checks []workflowCheckRecord) map[int64][]string {
	failed := make(map[int64][]string)
	for _, n := range s.workflow.Graph.Nodes {
		id := n.NodeID
		status := s.workflow.Nodes[id].Status
		if n.Kind == workflow.Star || status != workflow.NodeFailed && status != workflow.ChangesRequested && !s.workflowFindingFailed(id) {
			continue
		}
		linked := false
		for _, item := range checks {
			if item.Evidence != nil && item.Evidence.NodeID == id {
				failed[item.RequirementSeq] = append(failed[item.RequirementSeq], id)
				linked = true
			}
		}
		if !linked {
			failed[1] = append(failed[1], id)
		}
	}
	return failed
}

func (s *treeState) deliveredEvidence(ref driver.WorkflowEvidenceRef) (workflowEvidenceRecord, bool) {
	for _, out := range s.workflow.Nodes[ref.NodeID].Outputs {
		if out.PortID == ref.PortID && out.Bytes > 0 && s.workflowArtifactDelivered(ref.NodeID, ref.AttemptNo, ref.PortID, out.SHA256) {
			return workflowEvidenceRecord{ref, s.workflow.ResultSeq(ref.NodeID), out.SHA256}, true
		}
	}
	return workflowEvidenceRecord{}, false
}

// Both the writer and replay validate the same full, canonical snapshot.
// Replay does not open private bodies or infer receipts from the notebook.
func (s *treeState) validAcceptance(seq int64, row workflowCompleteRecord) bool {
	if s.strictAcceptance == nil {
		return row.Checks == nil && row.ExpectedStateSeq == 0 && row.Input == nil && row.ApprovalID == ""
	}
	seqs := s.workflowRequirementSeqs()
	if row.ExpectedStateSeq != s.workflow.StateSeq || len(row.Checks) != len(seqs) {
		return false
	}
	failures := s.acceptanceFailures(row.Checks)
	var basis, gaps, evidence bool
	for i, item := range row.Checks {
		if item.RequirementSeq != seqs[i] || len(failures[seqs[i]]) > 0 && item.Verdict != failed {
			return false
		}
		switch item.Verdict {
		case "verified":
			if !item.HasBasis || item.Evidence == nil {
				return false
			}
		case "unverified":
			gaps = true
		case failed:
		default:
			return false
		}
		if e := item.Evidence; e != nil {
			proof, ok := s.deliveredEvidence(e.WorkflowEvidenceRef)
			if !ok || proof != *e {
				return false
			}
			evidence = true
		}
		basis = basis || item.HasBasis
	}
	root := ParentRef(row.Root)
	if basis != (row.Input != nil) || (basis || evidence) && (!s.notebookReady(root, false) || !s.supplementRecipient()) {
		return false
	}
	if basis {
		root.Seq = seq
		if row.Input.check(inputVersion, "acceptance", root) != nil || row.Input.State != inputRecorded {
			return false
		}
	}
	if *s.strictAcceptance && gaps {
		g := s.gapApproval
		return row.ApprovalID != "" && g.id == row.ApprovalID && g.stateSeq == row.ExpectedStateSeq &&
			g.completeSeq == seq && g.digest == row.gapDigest()
	}
	return row.ApprovalID == ""
}

// The version, invocation, every decision, evidence and private body hash
// are fixed before asking. Only the future append sequence and the ID of
// this particular approval are unknown then.
func (r workflowCompleteRecord) gapDigest() string {
	r.ApprovalID = ""
	if r.Input != nil {
		in, ref := *r.Input, *r.Input.Ref
		ref.AdmissionSeq = 0
		in.Ref, r.Input = &ref, &in
	}
	raw, _ := json.Marshal(r)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

type workflowGapApproval struct {
	id, digest            string
	stateSeq, completeSeq int64
	allowed               bool
}

func (s *treeState) validGapRequest(row interactionRequestRecord) bool {
	return s.strictAcceptance != nil && *s.strictAcceptance && row.Gate == nil &&
		row.Kind == localipc.ApprovalKind && *row.Effects == 0 && driver.ValidProfileRevision(row.AcceptanceSHA256) &&
		row.TaskID == s.view.TreeID && s.workflowRootReady(recordWorkflowCall(s.workflow.Root)) && s.workflow.Actions().CanComplete
}

// A user approval applies once, on the first commit after regaining the
// root slot. A supplement, cancellation or a new run invalidates the grant.
func (s *treeState) applyAcceptance(seq int64, record any) {
	g := &s.gapApproval
	if g.id != "" && (g.stateSeq != s.workflow.StateSeq || g.completeSeq != 0) {
		*g = workflowGapApproval{}
	}
	if !s.workflow.CompleteRequested && !s.workflow.Completed {
		s.acceptance = nil
	}
	switch row := record.(type) {
	case interactionRequestRecord:
		if row.AcceptanceSHA256 != "" {
			*g = workflowGapApproval{id: row.ID, digest: row.AcceptanceSHA256, stateSeq: s.workflow.StateSeq}
		}
	case interactionAnswerRecord:
		if row.ID == g.id {
			if *row.Decision == driver.Allow {
				g.allowed = true
			} else {
				*g = workflowGapApproval{}
			}
		}
	case taskStateRecord:
		if g.allowed && row.TaskID == s.view.TreeID && row.State == running {
			g.completeSeq = seq + 1
		}
	case workflowCompleteRecord:
		a := &workflowAcceptance{seq: seq, checks: row.Checks, approved: row.ApprovalID != ""}
		for _, item := range row.Checks {
			switch item.Verdict {
			case "verified":
				a.counts.Verified++
			case "unverified":
				a.counts.Unverified++
			case failed:
				a.counts.Failed++
			}
		}
		a.counts.AcceptedGaps = a.approved && a.counts.Failed == 0
		if row.Input != nil {
			a.basis = notebookEntry{ref: *row.Input.Ref, author: s.selection,
				approval: s.rootEvidence().PermissionMode == "approval", results: s.notebookResults(s.notebookTarget())}
		}
		s.acceptance = a
	}
}
