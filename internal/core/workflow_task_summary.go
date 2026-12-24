package core

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

var taskSummaryPort = workflow.Port{PortID: "task_summary", TypeID: "task_summary", Modality: agentprofile.Text}

func isTaskSummary(out workflow.Output) bool {
	return (workflow.Port{PortID: out.PortID, TypeID: out.TypeID, Modality: out.Modality}) == taskSummaryPort
}

// A later supervisor attempt replaces the star's RunID, but never the
// publisher of its seed. Keep this binding separate from planet evidence.
type workflowTaskSummary struct {
	seq      int64
	runID    string
	attempt  int
	author   driver.Selection
	approval bool
	source   string
}

func (s *treeState) taskSummaryEnabled() bool {
	return s.strictAcceptance != nil && s.firstBinding.HostTools.NotebookRegistered && s.rootEvidence().HostTools.NotebookRegistered
}

func (s *treeState) bindTaskSummary(seq int64, row workflowSeedRecord) {
	if !s.taskSummaryEnabled() || !slices.ContainsFunc(row.Outputs, isTaskSummary) {
		return
	}
	s.taskSummary = &workflowTaskSummary{
		seq: seq, runID: row.Root.RunID, attempt: s.workflow.Nodes[s.workflow.Graph.StarID()].OutputAttemptNo,
		author: s.selection, approval: s.rootEvidence().PermissionMode == "approval",
	}
	if row.TaskSummarySource != nil {
		s.taskSummary.source = *row.TaskSummarySource
	}
}

// Only the original supervisor can recover the exact immutable text it
// published. A missing source permits a safe diagnosis, never a read.
func (q notebookReader) taskSummaryText(attempt int, digest string, rendering bool) (workflowArtifactPage, error) {
	s, w := q.s, q.s.workflow
	ref, id := s.taskSummary, w.Graph.StarID()
	state := w.Nodes[id]
	b := s.rootEvidence()
	if ref == nil || !s.taskSummaryEnabled() || !state.Valid || state.OutputAttemptNo != ref.attempt ||
		!s.notebookReady(w.Root, rendering) || !s.supplementRecipient() || s.notebookTarget() != q.target ||
		q.target.backend != identityOf(s.firstRoot) || q.target.provider != s.firstRoot.Provider || !b.same(s.firstBinding) ||
		s.notebook.runs[ref.runID].owner != q.target || s.conversation.hidden[ref.runID] != 0 ||
		s.firstRoot.CheckPermissionCeiling(s.selection) != nil || ref.author.CheckPermissionCeiling(s.selection) != nil ||
		b.PermissionMode == "approval" && (!ref.approval || s.firstBinding.PermissionMode != "approval") ||
		q.c.shouldWithholdInput(id) || q.c.shouldWithholdInput(taskSummaryPort.PortID) {
		return workflowArtifactPage{}, driver.NotebookFailed
	}
	if safe, err := q.safeBasis(ref.seq); err != nil || !safe {
		return workflowArtifactPage{}, driver.NotebookFailed
	}
	for _, out := range state.Outputs {
		if !isTaskSummary(out) || q.c.shouldWithholdInput(out.SHA256) {
			continue
		}
		text, err := q.checkedArtifactText(id, ref.attempt, out)
		if err != nil {
			return workflowArtifactPage{}, err
		}
		if attempt != ref.attempt || digest != out.SHA256 {
			return workflowArtifactPage{}, driver.NotebookArtifactStale
		}
		switch ref.source {
		case "text":
			return workflowArtifactPage{NodeID: id, AttemptNo: ref.attempt, PortID: out.PortID, SHA256: out.SHA256, Text: text}, nil
		case "path", "":
			return workflowArtifactPage{}, driver.NotebookSummaryUnavailable
		}
	}
	return workflowArtifactPage{}, driver.NotebookFailed
}
