package core

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	workflowSupplemented     = "workflow.supplemented"
	workflowRequirementsRead = "workflow.requirements_read"
	workflowRequirementsAck  = "workflow.requirements_ack"
)

// An idle decision still belongs to the last admitted supervisor. The
// private copy is addressed by the new row, never by the root admission.
type workflowSupplementRecord struct {
	Root             workflowCallRecord `json:"root"`
	ExpectedStateSeq int64              `json:"expected_state_seq"`
	Input            *inputRecord       `json:"input"`
}

func (s *treeState) supplementRoot() ParentRef {
	id := s.view.TreeID
	return ParentRef{TreeID: id, TaskID: id, RunID: s.lastRun, Seq: s.workflow.RunStartSeq(s.lastRun)}
}

// With ask or scoped rules, the selection summary omits the deny list.
// Only the supervisor's own admission can attest that both tools were usable.
func mixedSupplementRules(rules driver.PermissionRuleSummary) bool {
	return rules.Restricted && rules.DeniedTools == ""
}

func (s *treeState) supplementRecipient() bool {
	if mixedSupplementRules(s.selection.PermissionRules) && !s.mixedSupplementOK {
		return false
	}
	for tool := range strings.SplitSeq(s.selection.PermissionRules.DeniedTools, ",") {
		if tool == "task_notebook" || tool == "task" {
			return false
		}
	}
	b := s.rootEvidence()
	return s.workflow != nil && s.selection.Permission&driver.Task != 0 &&
		b.Identity != "" && b.HostTools.NotebookRegistered && (s.selection.Driver == driver.NativeID || b.HostTools.TaskRegistered) &&
		s.selection.Model == s.firstRoot.Model && s.selection.BackendRef == s.firstRoot.BackendRef &&
		s.firstBinding.check(b) == nil && s.workflowGrants.check(s.workflow.Graph.StarID(), s.selection, b) == nil &&
		s.notebook.runs[s.lastRun].owner == s.notebookTarget()
}

func (s *treeState) acceptsSupplement() bool {
	w := s.workflow
	if !w.CanSupplement() {
		return false
	}
	if w.NeedsDecision == nil {
		return true
	}
	// A supplement cannot replace a missing or unauthorized original goal.
	if w.SeedRecoveryPending() {
		if _, ok := s.seedRecoveryGoal(s.selection, s.rootEvidence()); !ok {
			return false
		}
	}
	// A frozen, irrecoverably blocked graph only allows termination.
	_, _, pending := (workflowSnapshot{Runtime: w}).status()
	return len(pending.Actions) > 1
}

func (s *treeState) projectSupplement(seq int64, row workflowSupplementRecord) (*workflow.Runtime, error) {
	if !s.supplementRecipient() || !s.acceptsSupplement() || ParentRef(row.Root) != s.supplementRoot() {
		return nil, driver.BindingMismatch
	}
	ref := ParentRef(row.Root)
	ref.Seq = seq
	if row.Input.check(inputVersion, "supplement", ref) != nil || row.Input.State != inputRecorded ||
		row.Input.Ref.Bytes > workflow.MaxPublicationBytes {
		return nil, driver.InvalidSelection
	}
	return s.workflow.Supplement(seq, row.ExpectedStateSeq)
}

// The graph can be read without opening a backend or the frozen templates.
// Recheck live configuration and credentials at write admission.
func (c *Core) canSupplement(t *turnTree, s *treeState) bool {
	w := s.workflow
	if !s.acceptsSupplement() || !s.supplementRecipient() || s.archivedAt != "" ||
		s.workflowGrants != nil && s.workflowGrants.Domain != c.workflowPermissionDomain() {
		return false
	}
	if s.active != "" {
		r := t.lease.Load()
		if s.instance != c.instance || r == nil || r.id != s.active {
			return false
		}
	} else if w.NeedsDecision == nil && !s.canResumeWorkflow(c.instance, s.lastRun) {
		return false
	}
	a, ok := c.drivers.lookup(s.selection.Driver)
	if !ok || !a.caps.CanSupervise() || !a.caps.TaskNotebook {
		return false
	}
	c.configMu.Lock()
	snapshot := c.snapshot
	c.configMu.Unlock()
	if snapshot == nil {
		return true
	}
	rules := snapshot.PermissionRules
	if rules.Summary() != s.selection.PermissionRules || !rules.AllowsWorkflowSupplement() {
		return false
	}
	if w.SeedRecoveryPending() && !allowsSeedContext(rules) {
		goal, _ := s.seedRecoveryGoal(s.selection, s.rootEvidence())
		return c.notebookReader(c.life, s).known(goal, 1)
	}
	return true
}

func (c *Core) WorkflowSupplement(p localipc.WorkflowSupplementParams) error {
	return commandHost{c, c.life}.WorkflowSupplement(p)
}

func (h commandHost) WorkflowSupplement(p localipc.WorkflowSupplementParams) error {
	c := h.Core
	if len(p.Input) > workflow.MaxPublicationBytes || strings.ContainsRune(p.Input, 0) || !c.safeSharedText(p.Input) {
		return localipc.CommandError("invalid_input")
	}
	err := c.withWorkflowTree(c.life, p.Workspace, p.TreeID, func(ctx context.Context, t *turnTree) error {
		s := t.state
		if _, id, err := directoryInfo(s.workspace); err != nil || id != s.workspaceID {
			return errInvalidWorkspace
		}
		if p.ExpectedStateSeq != s.workflow.StateSeq || !s.acceptsSupplement() ||
			s.active != "" && s.instance != c.instance ||
			s.workflow.NeedsDecision != nil && t.lease.Load() != nil {
			return errWorkflowDecisionConflict
		}
		if !c.canSupplement(t, s) {
			return selectionFailure(driver.PermissionUnsupported)
		}
		policy := c.sharedReadPolicy()
		snapshot, _ := c.preflightSnapshot()
		if snapshot == nil {
			return localipc.CommandError("config_error")
		}
		if !snapshot.PermissionRules.AllowsWorkflowSupplement() {
			return selectionFailure(driver.PermissionUnsupported)
		}
		if err := c.verifyRoot(snapshot, s); err != nil {
			return err
		}
		root := s.supplementRoot()
		in, err := session.NewTreeInput(t.id, root.RunID, t.id, s.view.Seq+1, p.Input)
		if err != nil || snapshot.ContainsCredential(p.Input) || !c.safeSharedText(p.Input) || !policy.matches(c.sharedReadPolicy()) {
			return localipc.CommandError("invalid_input")
		}
		row := workflowSupplementRecord{recordWorkflowCall(root), p.ExpectedStateSeq, inputWithBody("supplement", inputRecorded, in)}
		return c.commit(localipc.WithCommand(ctx, h.command), t, workflowSupplemented, row)
	})
	return workflowControlResult(err)
}

// A receipt records a completed prefix only. Partial fragments stay on the
// scheduled call and cannot be carried over to another invocation.
type workflowReadRecord struct {
	Root       workflowCallRecord `json:"root"`
	BindingSeq int64              `json:"binding_seq"`
	CallSeq    int64              `json:"call_seq"`
	ThroughSeq int64              `json:"through_seq"`
}

type workflowAckRecord struct {
	workflowReadRecord
	ReceiptSeq int64 `json:"receipt_seq"`
}

func (s *treeState) workflowRead(ref ParentRef, through int64) workflowReadRecord {
	return workflowReadRecord{recordWorkflowCall(ref), s.selectionSeq, s.calls[ref.TaskID].mainCall, through}
}

func (s *treeState) validWorkflowRead(row workflowReadRecord) bool {
	root := ParentRef(row.Root)
	return s.supplementRecipient() && s.notebookReady(root, false) && row == s.workflowRead(root, row.ThroughSeq) &&
		s.workflow.IsPendingRequirement(row.ThroughSeq)
}

func (c *Core) receiveRequirements(call *scheduledCall, read notebookRead) error {
	s := call.run.tree.state
	through := read.through
	if s.workflow != nil && through > s.notebook.runs[call.ref.RunID].readThrough && s.workflow.IsPendingRequirement(through) {
		if err := c.commitRunning(call, workflowRequirementsRead, s.workflowRead(call.ref, through)); err != nil {
			return driver.NotebookFailed
		}
	}
	call.notebookRead = read
	return nil
}

func (s *treeState) requirementsAck(call *scheduledCall, through int64, policy sharedReadPolicy) (workflowAckRecord, bool) {
	read, run := call.notebookRead, s.notebook.runs[call.ref.RunID]
	row := workflowAckRecord{s.workflowRead(call.ref, through), run.readSeq}
	return row, read.policy != nil && read.policy.matches(policy) && through <= read.through && through <= run.readThrough &&
		s.validWorkflowRead(row.workflowReadRecord) && !s.workflow.Paused()
}

func (c *Core) ackRequirements(call *scheduledCall, through int64, policy sharedReadPolicy) (driver.NotebookResult, error) {
	s := call.run.tree.state
	row, ok := s.requirementsAck(call, through, policy)
	if !ok || c.commitRunning(call, workflowRequirementsAck, row) != nil {
		return driver.NotebookResult{}, driver.NotebookFailed
	}
	raw, _ := json.Marshal(struct {
		StateSeq   int64 `json:"state_seq,string"`
		ThroughSeq int64 `json:"through_seq,string"`
		workflowRequirements
	}{s.workflow.StateSeq, through, s.requirementStatus()})
	return driver.NotebookResult{JSON: string(raw)}, nil
}

type workflowRequirements struct {
	PendingRequirements     int    `json:"pending_requirements,omitempty"`
	RequirementsSeq         int64  `json:"requirements_seq,omitempty,string"`
	RequirementsInstruction string `json:"requirements_instruction,omitempty"`
}

func (s *treeState) requirementStatus() workflowRequirements {
	w := s.workflow
	status := workflowRequirements{PendingRequirements: w.PendingRequirements(), RequirementsSeq: w.RequirementsSeq}
	if status.PendingRequirements > 0 {
		status.RequirementsInstruction = s.promptLanguage.Text(
			"有待处理的用户补充。用 task_notebook 的 read 从 section=requirements、offset=0 开始，按 next_offset 连续读完。按顺序处理 supplement 后，用 ack_requirements 将 through_seq 设为已处理到的补充 seq 字符串。摘要不算签收。按最新 state_seq 继续，补充未清前不能 complete。",
			"User requirements are pending. Use task_notebook read with section=requirements and offset=0. Follow next_offset without skipping pages. Address supplements in order, then use ack_requirements with through_seq set to the last handled supplement seq as a string. Summaries do not count as receipts. Use the latest state_seq. Complete only after clearing all pending requirements.")
	}
	return status
}
