package core

import (
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const workflowArtifactRead = "workflow.artifact_read"

// A task_end identifies exactly one production attempt in this tree. An
// identical digest on a later attempt cannot inherit any of this prefix.
type workflowArtifactKey struct {
	resultSeq int64
	portID    string
}

type workflowArtifactReadRecord struct {
	Root       workflowCallRecord `json:"root"`
	BindingSeq int64              `json:"binding_seq"`
	CallSeq    int64              `json:"call_seq"`
	ResultSeq  int64              `json:"result_seq"`
	NodeID     string             `json:"node_id"`
	AttemptNo  int                `json:"attempt_no"`
	PortID     string             `json:"port_id"`
	SHA256     string             `json:"sha256"`
	Offset     int                `json:"offset"`
	End        int                `json:"end"`
}

func (s *treeState) currentInline(nodeID string, attemptNo int, portID, sha256 string) (workflow.Output, bool) {
	if s.workflow == nil || s.strictAcceptance == nil {
		return workflow.Output{}, false
	}
	n := s.workflow.Nodes[nodeID]
	if !n.Valid || n.OutputAttemptNo != attemptNo || n.AttemptNo != attemptNo {
		return workflow.Output{}, false
	}
	ref, ok := s.currentPlanetResult(nodeID)
	if !ok || !slices.Contains(ref.inline, portID) {
		return workflow.Output{}, false
	}
	for _, o := range n.Outputs {
		if o.PortID == portID && o.SHA256 == sha256 && o.Modality == agentprofile.Text {
			return o, true
		}
	}
	return workflow.Output{}, false
}

// This is delivery evidence only. A reader still checks the full private
// source against live credentials before returning any of its contents.
func (s *treeState) workflowArtifactDelivered(nodeID string, attemptNo int, portID, sha256 string) bool {
	out, ok := s.currentInline(nodeID, attemptNo, portID, sha256)
	if !ok {
		return false
	}
	end, received := s.notebook.artifacts[workflowArtifactKey{s.workflow.ResultSeq(nodeID), portID}]
	return received && end == out.Bytes
}

func (s *treeState) validArtifactRead(row workflowArtifactReadRecord) bool {
	root := ParentRef(row.Root)
	if !s.notebookReady(root, false) || s.workflow == nil || row.BindingSeq != s.selectionSeq ||
		row.CallSeq != s.calls[root.TaskID].mainCall || row.ResultSeq != s.workflow.ResultSeq(row.NodeID) {
		return false
	}
	out, ok := s.currentInline(row.NodeID, row.AttemptNo, row.PortID, row.SHA256)
	if !ok || row.End > out.Bytes || row.End-row.Offset > driver.MaxNotebookResultBytes {
		return false
	}
	through, seen := s.notebook.artifacts[workflowArtifactKey{row.ResultSeq, row.PortID}]
	return row.Offset == through && (row.End > through || !seen && row.End == 0 && out.Bytes == 0)
}

// Capture only the committed version and byte range. Native's next model
// call, or the official tool echo, supplies the receiving call sequence.
func (c *Core) artifactReceipt(call *scheduledCall, deadline time.Time, policy sharedReadPolicy, pages []workflowArtifactPage) func() error {
	s := call.run.tree.state
	if s.strictAcceptance == nil {
		return nil // Existing grants still allow manual reads, without new receipts.
	}
	rows := make([]workflowArtifactReadRecord, len(pages))
	for i, p := range pages {
		rows[i] = workflowArtifactReadRecord{
			Root: recordWorkflowCall(call.ref), BindingSeq: s.selectionSeq, ResultSeq: s.workflow.ResultSeq(p.NodeID),
			NodeID: p.NodeID, AttemptNo: p.AttemptNo, PortID: p.PortID, SHA256: p.SHA256,
			Offset: p.Offset, End: p.Offset + len(p.Text),
		}
	}
	return call.notebookReceipt(deadline, policy, func() error {
		for _, row := range rows {
			s := call.run.tree.state
			row.CallSeq = s.calls[call.ref.TaskID].mainCall
			// An out-of-order, repeated or retired page is never credited.
			if s.validArtifactRead(row) && c.commitRunning(call, workflowArtifactRead, row) != nil {
				return driver.NotebookFailed
			}
		}
		return nil
	})
}
