package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const workflowDecisionRequested = "workflow.decision_requested"

type workflowDecisionRecord struct {
	Root             workflowCallRecord `json:"root"`
	ExpectedStateSeq int64              `json:"expected_state_seq"`
	Input            *inputRecord       `json:"input"`
}

type workflowDecisionText struct {
	Issue string `json:"issue"`
	Basis string `json:"basis"`
	Scope string `json:"scope"`
}

func (c *Core) safeWorkflowDecision(d workflowDecisionText) bool {
	for _, text := range []string{d.Issue, d.Basis, d.Scope} {
		if len(text) > driver.MaxWorkflowNoteBytes || strings.ContainsRune(text, 0) || !c.safeSharedText(text) {
			return false
		}
	}
	return true
}

// This is a request for human direction, never a grant. Bind its private
// text to the same row that suspends graph actions, even across a crash.
func (c *Core) requestWorkflowDecision(ctx context.Context, root *scheduledCall, a *driver.WorkflowAction) error {
	s, ref := root.run.tree.state, root.ref
	rules := root.run.snapshot.PermissionRules
	if !s.notebookReady(ref, false) || !s.supplementRecipient() || !rules.AllowsWorkflowSupplement() ||
		rules.Summary() != s.selection.PermissionRules || s.workflowGrants != nil && s.workflowGrants.Domain != c.workflowPermissionDomain() {
		return driver.PermissionUnsupported
	}
	policy := c.sharedReadPolicy()
	request := workflowDecisionText{a.Issue, a.Basis, a.Scope}
	if !c.safeWorkflowDecision(request) {
		return workflow.ErrInvalid
	}
	seq := s.view.Seq + 1
	body, _ := json.Marshal(request)
	if len(body) > driver.MaxNotebookTextBytes {
		return workflow.ErrInvalid
	}
	if safe, err := c.notebookReader(ctx, s).safeBasis(seq); err != nil || !safe {
		return driver.NotebookFailed
	}
	in, err := session.NewTreeInput(ref.TreeID, ref.RunID, ref.TaskID, seq, string(body))
	if err != nil || !policy.matches(c.sharedReadPolicy()) {
		return driver.NotebookFailed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	row := workflowDecisionRecord{recordWorkflowCall(ref), a.StateSeq, inputWithBody("decision_request", inputRecorded, in)}
	if _, err := s.projectDecisionRequest(seq, row); err != nil {
		return err
	}
	return c.commitRunning(root, workflowDecisionRequested, row)
}

func (s *treeState) projectDecisionRequest(seq int64, row workflowDecisionRecord) (*workflow.Runtime, error) {
	ref := ParentRef(row.Root)
	if s.strictAcceptance == nil || !s.workflowRootReady(row.Root) || !s.notebookReady(ref, false) || !s.supplementRecipient() {
		return nil, driver.BindingMismatch
	}
	ref.Seq = seq
	if row.Input.check(inputVersion, "decision_request", ref) != nil || row.Input.State != inputRecorded ||
		row.Input.Ref.Bytes > driver.MaxNotebookTextBytes {
		return nil, driver.InvalidSelection
	}
	return s.workflow.RequestDecision(seq, ParentRef(row.Root), row.ExpectedStateSeq)
}

func (q notebookReader) walkWorkflowDecision(entry notebookEntry, visit func(notebookItem) bool) (bool, error) {
	s, seq := q.s, entry.ref.AdmissionSeq
	if obsolete, allowed := entry.access(s); !allowed || obsolete || !s.supplementRecipient() {
		return true, nil
	}
	if safe, err := q.safeBasis(seq); err != nil || !safe {
		return true, err
	}
	body, err := q.c.log.ReadTreeInput(q.ctx, entry.ref)
	var d workflowDecisionText
	if err != nil || json.Unmarshal([]byte(body), &d) != nil {
		return false, errStorage
	}
	if !q.c.safeWorkflowDecision(d) {
		return true, nil
	}
	text := fmt.Sprintf(q.lang.Text(
		"恒星提请决定 · #%d\n问题  %q\n依据  %q\n拟改范围  %q\n继续可能产生额外模型调用费用。仅限原图和已授权范围，继续不会批准额外写入。",
		"Supervisor request #%d\nIssue  %q\nBasis  %q\nProposed scope  %q\nFurther model calls may incur additional charges. Continuing stays within the existing graph and grants no additional write permission."),
		seq, d.Issue, d.Basis, d.Scope)
	return visit(notebookItem{seq, "decision_request", "model", text, seq}), nil
}
