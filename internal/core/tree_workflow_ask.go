package core

import (
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const workflowFollowupSaved = "workflow.followup"

// The supervisor owns the cost. Only the producer of this immutable
// task_end is allowed to receive the question. No body enters the ledger.
type workflowAskBinding struct {
	Evidence         workflowEvidenceRecord `json:"evidence"`
	ExpectedStateSeq int64                  `json:"expected_state_seq"`
	BindingSeq       int64                  `json:"binding_seq"`
	MainCall         int64                  `json:"main_call"`
	QuestionSHA256   string                 `json:"question_sha256"`
	ApprovalID       string                 `json:"approval_id,omitempty"`
}

func (b *workflowAskBinding) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"evidence": &b.Evidence, "expected_state_seq": &b.ExpectedStateSeq, "binding_seq": &b.BindingSeq,
		"main_call": &b.MainCall, "question_sha256": &b.QuestionSHA256,
	}, map[string]any{"approval_id": &b.ApprovalID})
}

func (b workflowAskBinding) key() workflowArtifactKey {
	return workflowArtifactKey{b.Evidence.ResultSeq, b.Evidence.PortID}
}

type workflowFollowupRecord struct {
	Root             workflowCallRecord `json:"root"`
	ExpectedStateSeq int64              `json:"expected_state_seq"`
	CallSeq          int64              `json:"call_seq"`
	Input            *inputRecord       `json:"input"`
}

// Absence of a settlement never permits another dispatch. Keep only the
// reference for recovery and recheck the private text on each read.
type workflowFollowup struct {
	workflowAskBinding
	runID        string
	author       driver.Selection
	approval     bool
	allowed      bool
	callSeq      int64
	measured     bool
	answerSHA256 string
	input        session.TreeInputRef
}

func (s *treeState) followupProducer(e workflowEvidenceRecord) (*modelCallRecord, bool) {
	if s.strictAcceptance == nil || s.workflow == nil {
		return nil, false
	}
	proof, ok := s.deliveredEvidence(e.WorkflowEvidenceRef)
	if !ok || proof != e {
		return nil, false
	}
	n := s.workflow.Nodes[e.NodeID]
	node := s.nodes[n.TaskID]
	m := s.workflowResults[e.ResultSeq].producer
	if node.selection.Driver != driver.NativeID || m == nil || m.TaskID != n.TaskID || m.RunID != n.RunID ||
		m.AdmissionSeq != n.AdmissionSeq || m.ModelRef != node.selection.Model || m.ProviderID != node.selection.Provider ||
		s.checkPlanetBinding(e.NodeID, node.selection, node.binding) != nil ||
		s.workflowGrants.check(e.NodeID, node.selection, node.binding) != nil {
		return nil, false
	}
	return m, true
}

func (s *treeState) askReady(b workflowAskBinding, stateSeq int64) bool {
	return s.workflow != nil && s.workflow.StateSeq == stateSeq && s.selectionSeq == b.BindingSeq &&
		s.calls[s.view.TreeID].mainCall == b.MainCall && s.notebookReady(s.workflow.Root, false) &&
		s.workflowRootReady(recordWorkflowCall(s.workflow.Root)) && driver.ValidProfileRevision(b.QuestionSHA256)
}

func (s *treeState) validFollowupRequest(row interactionRequestRecord) bool {
	b := *row.Followup
	if row.Gate != nil || row.AcceptanceSHA256 != "" || row.Kind != localipc.ApprovalKind ||
		*row.Effects != 0 || row.TaskID != s.view.TreeID || row.ID != b.ApprovalID || !s.askReady(b, b.ExpectedStateSeq) {
		return false
	}
	_, used := s.notebook.followups[b.key()]
	_, ok := s.followupProducer(b.Evidence)
	return !used && ok
}

func (s *treeState) beginFollowup(b workflowAskBinding) {
	if s.notebook.followups == nil {
		s.notebook.followups = make(map[workflowArtifactKey]workflowFollowup)
	}
	s.notebook.followups[b.key()] = workflowFollowup{workflowAskBinding: b, runID: s.active, author: s.selection,
		approval: s.rootEvidence().PermissionMode == "approval"}
}

func (s *treeState) answerFollowup(row interactionAnswerRecord) {
	if row.Decision == nil || *row.Decision != driver.Allow {
		return
	}
	for key, f := range s.notebook.followups {
		if f.ApprovalID == row.ID && f.runID == row.RunID && f.ExpectedStateSeq == s.workflow.StateSeq {
			f.allowed = true
			s.notebook.followups[key] = f
			return
		}
	}
}

func (s *treeState) validAskCall(row modelCallRecord) bool {
	b := *row.Followup
	if row.TaskID != s.view.TreeID || row.Budget != nil || !s.askReady(b, b.ExpectedStateSeq) {
		return false
	}
	m, ok := s.followupProducer(b.Evidence)
	if !ok || m.ModelUsageKey != row.ModelUsageKey || m.Inclusive != row.Inclusive {
		return false
	}
	f, used := s.notebook.followups[b.key()]
	if b.ApprovalID == "" {
		return !used
	}
	return used && f.allowed && f.runID == row.RunID && f.workflowAskBinding == b && f.callSeq == 0
}

func (s *treeState) recordFollowupCall(seq int64, row modelCallRecord) {
	b := *row.Followup
	s.beginFollowup(b)
	f := s.notebook.followups[b.key()]
	f.callSeq = seq
	s.notebook.followups[b.key()] = f
}

func (s *treeState) followupCall(seq int64) (workflowFollowup, bool) {
	for _, f := range s.notebook.followups {
		if seq > 0 && f.callSeq == seq {
			return f, true
		}
	}
	return workflowFollowup{}, false
}

func (s *treeState) validModelMeasure(row modelMeasureRecord) bool {
	if f, ok := s.followupCall(row.CallSeq); ok {
		// Cancellation or a changed state can discard a reply, never its cost.
		return !f.measured && f.runID == s.active && (row.FollowupSHA256 == "" ||
			driver.ValidProfileRevision(row.FollowupSHA256) && s.askReady(f.workflowAskBinding, row.CallSeq))
	}
	root := s.calls[s.view.TreeID]
	if row.FollowupSHA256 != "" || row.CallSeq <= 0 || row.Usage == (strictUsage{}) {
		return false
	}
	if row.CallSeq == root.handoffCall {
		return root.state == running && !s.handoffReady()
	}
	id, _ := s.nativeMeasureTask(row.CallSeq)
	return id != ""
}

func (s *treeState) applyModelMeasure(row modelMeasureRecord) {
	if f, ok := s.followupCall(row.CallSeq); ok {
		f.measured, f.answerSHA256 = true, row.FollowupSHA256
		s.notebook.followups[f.key()] = f
		return
	}
	if root := s.calls[s.view.TreeID]; root.handoffCall == row.CallSeq {
		root.handoffCall = -row.CallSeq
		s.calls[s.view.TreeID] = root
		return
	}
	id, purpose := s.nativeMeasureTask(row.CallSeq)
	call := s.calls[id]
	_, measured := call.nativeSlot(purpose)
	*measured = true
	s.calls[id] = call
	s.noteCandidateEffect(id)
}

func (s *treeState) validFollowup(seq int64, row workflowFollowupRecord) bool {
	f, ok := s.followupCall(row.CallSeq)
	if !ok || f.runID != s.active || !f.measured || f.input.Bytes != 0 || row.ExpectedStateSeq != f.callSeq ||
		!s.askReady(f.workflowAskBinding, row.ExpectedStateSeq) || ParentRef(row.Root) != s.workflow.Root {
		return false
	}
	ref := ParentRef(row.Root)
	ref.Seq = seq
	_, ok = s.followupProducer(f.Evidence)
	return ok && row.Input.check(inputVersion, "followup", ref) == nil && row.Input.State == inputRecorded &&
		row.Input.Ref.Bytes <= driver.MaxNotebookTextBytes && row.Input.Ref.SHA256 == f.answerSHA256
}
