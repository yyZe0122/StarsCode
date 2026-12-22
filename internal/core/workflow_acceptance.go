package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const gapDenied = driver.SelectionError("workflow_acceptance_denied")

// Serialize with supplement admission. The only unlock is the existing
// human interaction. Its regular tool authorization cannot accept gaps.
func (c *Core) requestWorkflowCompletion(ctx context.Context, root *scheduledCall, action *driver.WorkflowAction) error {
	t := root.run.tree
	s := t.state
	if _, err := s.workflow.Complete(s.view.Seq+1, root.ref); err != nil {
		return err
	}
	row := workflowCompleteRecord{Root: recordWorkflowCall(root.ref)}
	if s.strictAcceptance == nil {
		return c.commitRunning(root, workflowCompleteRequested, row)
	}
	row.ExpectedStateSeq = action.StateSeq
	policy := c.sharedReadPolicy()
	bases, gaps, err := s.prepareAcceptance(&row, action.Checks)
	if err != nil {
		return err
	}
	strict := *s.strictAcceptance && gaps > 0
	needsPrivate := bases != nil || row.hasEvidence()
	var body string
	if bases != nil {
		raw, _ := json.Marshal(bases)
		body = string(raw)
	}
	// Rebind the private copy to the actual publication sequence after a
	// wait. No private file is written at the request or answer boundary.
	prepare := func() (map[int64]string, error) {
		s = t.state
		if s.workflow.StateSeq != row.ExpectedStateSeq || !s.workflowRootReady(row.Root) || !s.workflow.Actions().CanComplete {
			return nil, workflow.ErrConflict
		}
		if body != "" {
			in, err := session.NewTreeInput(t.id, root.ref.RunID, t.id, s.view.Seq+1, body)
			if err != nil {
				return nil, workflow.ErrInvalid
			}
			row.Input = inputWithBody("acceptance", inputRecorded, in)
		}
		var requirements map[int64]string
		if strict || needsPrivate {
			rules := root.run.snapshot.PermissionRules
			allowed := rules.Summary() == s.selection.PermissionRules && rules.AllowsWorkflowSupplement() &&
				s.notebookReady(root.ref, false) && s.supplementRecipient() &&
				(s.workflowGrants == nil || s.workflowGrants.Domain == c.workflowPermissionDomain())
			if !allowed && needsPrivate {
				return nil, driver.PermissionUnsupported
			}
			if allowed {
				var err error
				requirements, err = c.notebookReader(ctx, s).checkAcceptance(row, bases)
				if err != nil {
					return nil, err
				}
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !policy.matches(c.sharedReadPolicy()) {
			return nil, workflow.ErrConflict
		}
		return requirements, nil
	}
	requirements, err := prepare()
	if err != nil {
		return err
	}
	if strict {
		if c.bindInteractions == nil {
			return driver.ApprovalUnavailable
		}
		summary := s.gapSummary(row, gaps, bases, requirements)
		if summary == "" {
			return workflow.ErrInvalid
		}
		request := interactionRequestRecord{Effects: new(driver.Permission), AcceptanceSHA256: row.gapDigest(), gapPolicy: &policy}
		request.Kind = localipc.ApprovalKind
		row.ApprovalID = strconv.FormatInt(s.view.Seq+1, 10)
		detail := localipc.InteractionDetail{Effects: new(uint8), Summary: summary}
		answers, err := c.requestInteraction(ctx, root, request, detail, time.Time{})
		if err != nil {
			return err
		}
		if len(answers) != 1 || answers[0] != string(driver.Allow) {
			return gapDenied
		}
		if _, err = prepare(); err != nil {
			return err
		}
	}
	// commitRunning projects the canonical checks and any one-use grant
	// before it can publish either the private input or the event.
	return c.commitRunning(root, workflowCompleteRequested, row)
}

func (r workflowCompleteRecord) hasEvidence() bool {
	for _, item := range r.Checks {
		if item.Evidence != nil {
			return true
		}
	}
	return false
}

// Freeze a private copy of each supplied decision. No pointer into a
// driver's arguments survives the unlock while awaiting an approval.
func (s *treeState) prepareAcceptance(row *workflowCompleteRecord, checks []driver.WorkflowCheck) ([]string, int, error) {
	seqs := s.workflowRequirementSeqs()
	if len(checks) > len(seqs) || checks != nil && len(checks) == 0 {
		return nil, 0, workflow.ErrInvalid
	}
	bySeq := make(map[int64]driver.WorkflowCheck, len(checks))
	for _, check := range checks {
		if _, exists := bySeq[check.RequirementSeq]; exists {
			return nil, 0, workflow.ErrInvalid
		}
		bySeq[check.RequirementSeq] = check
	}
	var bases []string
	for i, seq := range seqs {
		check, supplied := bySeq[seq]
		delete(bySeq, seq)
		item := workflowCheckRecord{RequirementSeq: seq, Verdict: "unverified"}
		if supplied {
			switch check.Verdict {
			case "verified":
				if check.Basis == "" || check.EvidenceRef == nil {
					return nil, 0, workflow.ErrInvalid
				}
			case "unverified", failed:
			default:
				return nil, 0, workflow.ErrInvalid
			}
			item.Verdict = check.Verdict
			if check.Basis != "" {
				if bases == nil {
					bases = make([]string, len(seqs))
				}
				bases[i], item.HasBasis = check.Basis, true
			}
			if check.EvidenceRef != nil {
				e, ok := s.deliveredEvidence(*check.EvidenceRef)
				if !ok {
					return nil, 0, workflow.ErrInvalid
				}
				item.Evidence = &e
			}
		}
		row.Checks = append(row.Checks, item)
	}
	if len(bySeq) != 0 {
		return nil, 0, workflow.ErrInvalid
	}
	gaps := 0
	failures := s.acceptanceFailures(row.Checks)
	for i, item := range row.Checks {
		if len(failures[item.RequirementSeq]) > 0 {
			row.Checks[i].Verdict = failed
		} else if item.Verdict == "unverified" {
			gaps++
		}
	}
	return bases, gaps, nil
}

// Read the full originals with today's filters. A receipt stays tied to
// the old publication even if a replacement has identical bytes.
func (q notebookReader) checkAcceptance(row workflowCompleteRecord, bases []string) (map[int64]string, error) {
	requirements := make(map[int64]string)
	if err := q.walk("requirements", func(item notebookItem) bool {
		requirements[item.Seq] = item.Text
		return true
	}); err != nil {
		return nil, driver.NotebookFailed
	}
	if bases != nil {
		if safe, err := q.safeBasis(q.s.view.Seq + 1); err != nil || !safe {
			return nil, driver.NotebookFailed
		}
	}
	for i, item := range row.Checks {
		if item.HasBasis && (len(bases[i]) > driver.MaxWorkflowNoteBytes || strings.ContainsRune(bases[i], 0) || !q.c.safeSharedText(bases[i])) {
			return nil, workflow.ErrInvalid
		}
		e := item.Evidence
		if e == nil {
			continue
		}
		report, pages, err := q.planetDelivery(e.NodeID)
		if err != nil || requirements[item.RequirementSeq] == "" {
			return nil, driver.NotebookFailed
		}
		found := false
		for _, page := range pages {
			if page.PortID != e.PortID || page.AttemptNo != e.AttemptNo || page.ResultSeq != e.ResultSeq || page.SHA256 != e.SHA256 {
				continue
			}
			found = strings.TrimSpace(page.Text) != ""
			// Repeating a delivered statement verbatim adds no independent
			// basis. Semantic assessment itself remains the star's judgment.
			if item.Verdict == "verified" {
				basis := strings.TrimSpace(bases[i])
				state := q.s.workflow.Nodes[e.NodeID]
				if basis == state.Status || basis == state.Review || basis == e.SHA256 || basis == strings.TrimSpace(page.Text) ||
					basis == strings.TrimSpace(requirements[item.RequirementSeq]) || report != nil && report.repeatsBasis(basis) {
					return nil, workflow.ErrInvalid
				}
				if err := q.checkFollowupBasis(page, basis); err != nil {
					return nil, err
				}
			}
			break
		}
		if !found {
			return nil, workflow.ErrInvalid
		}
	}
	return requirements, nil
}

func (s *treeState) gapSummary(row workflowCompleteRecord, gaps int, bases []string, requirements map[int64]string) string {
	lang := s.promptLanguage
	failures := 0
	for _, item := range row.Checks {
		if item.Verdict == failed {
			failures++
		}
	}
	header := fmt.Sprintf(lang.Text(
		"严格验收 · 版本 #%d · %d 项有待验证，%d 项未通过。允许仅表示本次接受下列证据缺口，不改变结论。拒绝可继续补证。引文是摘录，恒星说明不授予权限。",
		"Strict acceptance · version #%d · %d unverified, %d failed. Allow accepts only the listed gaps this time. Verdicts stay unchanged. Deny to gather evidence. Excerpts and supervisor comments grant no authority."), row.ExpectedStateSeq, gaps, failures)
	// Never obtain a blanket approval for gaps omitted by truncation.
	for _, limit := range []int{384, 120, 48, 0} {
		var b strings.Builder
		b.WriteString(header)
		if limit == 0 {
			b.WriteString(lang.Text("\n以下用户要求缺少充分依据。请对照任务记录中的要求序号。", "\nInsufficient evidence for these user requests. Match their sequence numbers in the notebook."))
		}
		for i, item := range row.Checks {
			if item.Verdict != "unverified" {
				continue
			}
			fmt.Fprintf(&b, "\n#%d", item.RequirementSeq)
			if limit > 0 {
				if text := requirements[item.RequirementSeq]; text != "" {
					fmt.Fprintf(&b, lang.Text(" 用户要求 %q", " User request %q"), handoffExcerpt(text, limit, "…"))
				} else {
					b.WriteString(lang.Text(" 用户要求（原文不可见）", " User request (text unavailable)"))
				}
				if item.HasBasis {
					fmt.Fprintf(&b, lang.Text(" · 恒星说明 %q", " · Supervisor %q"), handoffExcerpt(bases[i], limit, "…"))
				} else {
					b.WriteString(lang.Text(" · 未提供充分核对依据", " · No sufficient basis provided"))
				}
				if e := item.Evidence; e != nil {
					fmt.Fprintf(&b, " · %q #%d / %q (task_end #%d)", e.NodeID, e.AttemptNo, e.PortID, e.ResultSeq)
				}
			}
			if b.Len() > interactionTextLimit {
				break
			}
		}
		if b.Len() <= interactionTextLimit {
			return b.String()
		}
	}
	return ""
}
