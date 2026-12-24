package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Reject the entire batch before an ordinary sibling can be admitted.
func rejectWorkflowBatch(batch []driver.TaskWork) ([]driver.TaskResult, error) {
	if len(batch) == 0 {
		return nil, driver.InvalidSelection
	}
	results := make([]driver.TaskResult, len(batch))
	for i := range results {
		results[i].Err = driver.InvalidSelection
	}
	return results, nil
}

func (c *Core) dispatchWorkflow(ctx context.Context, root *scheduledCall, batch []driver.TaskWork) ([]driver.TaskResult, error) {
	if len(batch) != 1 || batch[0].Workflow == nil || batch[0].Spec != (driver.NodeSpec{}) ||
		batch[0].Workflow.Model != "" && batch[0].Workflow.Action != "step" ||
		batch[0].Prompt != "" || batch[0].Run != nil {
		return rejectWorkflowBatch(batch)
	}
	t := root.run.tree
	if !t.mu.lockUntil(ctx) {
		return nil, context.Cause(ctx)
	}
	defer t.mu.Unlock()
	if t.problem != nil {
		return nil, t.problem
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	s := t.state
	if t.lease.Load() != root.run || !s.workflowRootReady(recordWorkflowCall(root.ref)) {
		return []driver.TaskResult{{Err: driver.TaskParentMismatch}}, nil
	}
	c.mu.Lock()
	active := root.run.root == root && root.held && c.allowedLocked(root)
	c.mu.Unlock()
	if !active {
		return []driver.TaskResult{{Err: driver.TaskParentMismatch}}, nil
	}
	if !root.adapter.caps.CanSupervise() || s.calls[root.ref.TaskID].selection.Permission&driver.Task == 0 {
		return []driver.TaskResult{{Err: driver.PermissionUnsupported}}, nil
	}

	work := batch[0]
	action := work.Workflow
	if s.strictAcceptance == nil && action.RequiresSupervision() {
		return rejectWorkflowBatch(batch)
	}
	var after, models string
	var producer ParentRef
	var answer *workflowPageFollowup
	var policy sharedReadPolicy
	var err error
	switch {
	case !work.Deadline.IsZero() && !time.Now().Before(work.Deadline):
		err = context.DeadlineExceeded
	case action.Action == "state" && action.NodeID != "":
		query := ctx
		if !work.Deadline.IsZero() {
			var cancel context.CancelFunc
			query, cancel = context.WithDeadline(ctx, work.Deadline)
			defer cancel()
		}
		models, err = c.workflowModelPage(query, root, action.NodeID, action.AfterID)
	case action.Action == "state":
		after = action.AfterID
	case action.StateSeq != s.workflow.StateSeq:
		err = workflow.ErrConflict
	case s.workflow.Paused():
		err = workflow.ErrConflict
	case action.Action == "ask":
		policy = c.sharedReadPolicy()
		answer, err = c.askWorkflow(ctx, root, work, policy)
	default:
		err = c.applyWorkflowAction(ctx, root, work, &producer)
		if action.Action == "step" && errors.Is(err, workflow.ErrConflict) && action.StateSeq == s.workflow.StateSeq {
			err = workflowNotReady(s.workflow, action)
		}
	}
	if t.problem != nil {
		return nil, t.problem
	}
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if t.lease.Load() != root.run || !c.canExecute(root) {
		return nil, interactionCancellation(root)
	}
	if err == nil && models != "" {
		return []driver.TaskResult{{Text: models}}, nil
	}
	// Only the successful step that produced this version gets a private
	// report. Rejected choices and ordinary state pages carry references.
	s = t.state
	hints := workflowPage{}
	if root.notebookReceipt != nil && s.notebookReady(root.ref, false) {
		if answer == nil {
			policy = c.sharedReadPolicy()
		}
		q := c.notebookReader(ctx, s)
		hints.reader = &q
	}
	allowed, taskAsk := root.run.snapshot.PermissionRules.WorkflowToolAccess("task")
	automatic := allowed && !taskAsk && !work.TaskApprovalRequired && !work.NotebookApprovalRequired &&
		root.notebookReceipt != nil && root.run.snapshot.PermissionRules.AllowsNotebookContext() &&
		root.run.snapshot.PermissionRules.Summary() == s.selection.PermissionRules
	stepErr := workflowStepError(err)
	switch {
	case s.workflow.Paused():
		hints.NextAction = "end_turn_and_wait_for_user"
		if s.workflow.Actions().Blocked.Reason == workflow.WriteUnconfirmed {
			hints.Supervision = s.promptLanguage.Text(
				"原尝试可能已写入。保留原请求，说明已知情况并结束本轮，等待用户核对实际影响。不要重试、改投或返工。",
				"The original attempt may have made changes. Preserve the request, report what is known and end this turn for the user to verify effects. Do not retry, redirect or rework.")
		} else {
			hints.Supervision = s.promptLanguage.Text(
				"已记录请求。请用户在任务记录的进度页核对问题、依据、拟改范围和费用风险。不要复述私有内容，结束本轮等待决定。继续不授予额外写入权限。",
				"Request recorded. Direct the user to notebook progress for the issue, basis, proposed scope and possible charges. Omit private details and end this turn. Continuing grants no additional write permission.")
		}
	case s.workflow.CompleteRequested:
		hints.Supervision = s.promptLanguage.Text("完成申请已获准。停止调用工具，立即给出最终答复和局限。恒星正常结束后才确认完成。",
			"The completion request was accepted. Stop using tools and give the final answer and limitations now. Completion is confirmed after a normal supervisor finish.")
		if a := s.acceptance; a != nil {
			hints.Supervision += fmt.Sprintf(s.promptLanguage.Text(
				"正在汇总。已核实 %d 项，有待验证 %d 项，未通过 %d 项。逐项说明，接受缺口不代表已核实。",
				" Finalizing. Verified %d, unverified %d, failed %d. Report each outcome. Accepted gaps remain unverified."),
				a.counts.Verified, a.counts.Unverified, a.counts.Failed)
		}
	case action.Action == "ask":
		hints.Supervision = s.followupHint(err)
		if errors.Is(err, workflow.ErrConflict) {
			hints.NextAction = "state"
		}
		if answer != nil && automatic {
			hints.step = &workflowStepDelivery{followup: answer, tokens: work.WorkflowResultTokens}
		}
	case action.Action == "complete" && (err == gapDenied || err == driver.ApprovalUnavailable):
		hints.NextAction = "end_turn_and_wait_for_user"
		hints.Supervision = s.promptLanguage.Text(
			"严格验收缺口未获同意。未申请完成。说明缺口，先补证或等待用户，不要重复请求。",
			"Strict acceptance gaps were not approved. Completion was not requested. Explain the gaps and gather evidence or wait for the user. Do not repeat the request.")
	case action.Action == "complete" && err != nil && !errors.Is(err, workflow.ErrConflict):
		hints.NextAction = "state"
		hints.Supervision = s.promptLanguage.Text(
			"未提交验收。重新核对要求序号、依据和当前产物版本与签收。缺证标为 unverified，明确失败保留 failed。",
			"Acceptance was not committed. Check requirement sequences, basis and delivery of the current artifact version. Mark gaps unverified and keep failures failed.")
	case action.Action == "request_decision" && err != nil && !errors.Is(err, workflow.ErrConflict):
		hints.Supervision = s.promptLanguage.Text(
			"未提交决定请求。检查任务记录权限和三项非空短文本，移除敏感内容。禁止自行改写或重复提交原请求。",
			"Decision request not recorded. Check notebook access and all three short nonblank fields. Omit sensitive content. Do not write or repeat the same request.")
	case s.strictAcceptance != nil && action.Action == "rework" && action.StateSeq == s.workflow.StateSeq && errors.Is(err, workflow.ErrConflict):
		hints.NextAction = "state"
		hints.Supervision = s.promptLanguage.Text(
			"未返工。核对 reworks 中可用的 edge_id 和 review_seq，额度须覆盖返工和后续必经行星。没有合适路线时先请用户决定。",
			"No rework started. Check edge_id and review_seq in reworks. The budget must cover the return path and remaining required planets. Request a user decision if no suitable route is available.")
	case errors.Is(err, workflow.ErrConflict):
		hints.NextAction = "state"
		hints.Supervision = s.promptLanguage.Text(
			"状态冲突。用 {\"action\":\"state\"} 从头重读，核对已生效的操作和最新 state_seq 后再决定。",
			"State conflict. Reread from {\"action\":\"state\"} and check prior effects and the latest state_seq before deciding.")
	case action.Action == "state" && action.NodeID != "" && (err == driver.BindingMismatch || err == driver.InvalidSelection):
		hints.NextAction = "state"
		hints.Supervision = s.promptLanguage.Text(
			"先查 state。仅查询 ready 中 auto_model 行星的候选时带 node_id，续页保留它并照录 next_after_id。",
			"Check state first. Use node_id only for a ready auto_model planet. Keep it when paging with next_after_id.")
	case action.Action == "step" && stepErr == driver.OutputTruncated:
		if receipt, ok := err.(*planetFailureReceipt); ok {
			hints.Supervision = s.planetTruncationHint(&receipt.detail)
		} else {
			stepErr = driver.SelectionError("task_failed")
		}
	}
	if err == nil && action.Action == "step" && automatic && hints.reader != nil {
		id, ok := s.workflow.NodeForTask(producer.TaskID)
		state := s.workflow.Nodes[id]
		if ok && producer.TreeID == root.ref.TreeID && producer.RunID == root.ref.RunID &&
			state.AdmissionSeq == producer.Seq && s.workflow.ResultSeq(id) > action.StateSeq {
			report, pages, readErr := hints.reader.planetDelivery(id)
			hints.reader.notePlanetPorts(id, report, pages)
			if s.strictAcceptance == nil {
				pages = nil // Keep the originally registered report-only step.
			}
			if readErr == nil && (len(pages) != 0 || report != nil) {
				hints.step = &workflowStepDelivery{pages: pages, report: report, tokens: work.WorkflowResultTokens}
			}
		}
	}
	ask := workflowApprovals{work.TaskApprovalRequired, work.NotebookApprovalRequired}
	page, pageErr := s.encodeWorkflowPage(after, hints, root.run.snapshot.PermissionRules, ask)
	if pageErr == driver.InvalidSelection && after != "" {
		stepErr = pageErr
		after = ""
		if !s.workflow.CompleteRequested {
			hints.Supervision = s.promptLanguage.Text("after_id 无效。请从本页开始，照录 next_after_id 续页。", "Invalid after_id. Start here and page using the exact next_after_id.")
		}
		page, pageErr = s.encodeWorkflowPage("", hints, root.run.snapshot.PermissionRules, ask)
	}
	if pageErr != nil {
		return nil, pageErr
	}
	result := driver.TaskResult{Text: page, Err: stepErr}
	if d := hints.step; d != nil || hints.reader != nil {
		if !policy.matches(c.sharedReadPolicy()) || ctx.Err() != nil || !c.canExecute(root) ||
			!work.Deadline.IsZero() && !time.Now().Before(work.Deadline) {
			hints.step, hints.reader = nil, nil
			result.Text, pageErr = s.encodeWorkflowPage(after, hints, root.run.snapshot.PermissionRules, ask)
			if pageErr != nil {
				return nil, pageErr
			}
		} else if d != nil && len(d.included) > 0 {
			result.TrackWorkflowDelivery(c.artifactReceipt(root, work.Deadline, policy, d.included))
		}
	}
	return []driver.TaskResult{result}, nil
}

func (s *treeState) planetTruncationHint(cut *localipc.PlanetFailure) string {
	lang := s.promptLanguage
	text := fmt.Sprintf(lang.Text("行星末次模型调用 #%d 的输出被截断，未交付完整结果。", "The planet's last model call #%d ended with truncated output. No complete result was delivered."), cut.CallSeq)
	if cut.MaxOutputTokens > 0 {
		text += fmt.Sprintf(lang.Text("请求输出预算 %d tokens。", " Requested output budget %d tokens."), cut.MaxOutputTokens)
	}
	if cut.OutputTokens != nil {
		text += fmt.Sprintf(lang.Text("本次上报输出 %d tokens。", " Reported output %d tokens."), *cut.OutputTokens)
	}
	if cut.ReasoningTokens != nil {
		text += fmt.Sprintf(lang.Text("本次上报推理 %d tokens，不与输出相加。", " Reported reasoning %d tokens. Do not add this to output."), *cut.ReasoningTokens)
	}
	if cut.CheckToolEffects {
		text += lang.Text("先核对可能已生效的工具操作。", " Check prior tool effects first.")
	}
	return text + lang.Text(
		"请告知用户截断、已知数值和未完成项。仅当节点仍在 ready、剩余额度允许且能精简交付时才再次 step。若 blocked，说明 human_actions 并停下等待用户。可建议拆分任务或检查输出预算。",
		" Tell the user about the truncation, known figures and unfinished work. Retry with step only if the node is ready, budgets allow it and the delivery can be shortened. If blocked, explain human_actions and wait for the user. Suggest splitting the task or reviewing the output budget.")
}

// The tree lock covers both the caller's state_seq check and publication.
// Child admission checks the same choice again under its own lock.
func (c *Core) applyWorkflowAction(ctx context.Context, root *scheduledCall, work driver.TaskWork, producer *ParentRef) error {
	t, a := root.run.tree, work.Workflow
	s := t.state
	r := s.workflow
	if a.Action == "step" {
		node, _ := r.Graph.Node(a.NodeID)
		if node.Kind != workflow.HumanGate {
			// Only child execution inherits the tool deadline. Keep the
			// caller's context for the parent's wait to regain its slot.
			t.mu.Unlock()
			results, err := c.dispatchChildren(ctx, root, []driver.TaskWork{{
				Workflow: a, Deadline: work.Deadline, RunWorkflow: work.RunWorkflow,
			}})
			t.mu.Lock()
			if err != nil {
				return err
			}
			child := results[0]
			*producer = child.Node.ParentRef
			if child.StartReason != "" && providerapi.FailureOf(child.Err) == nil {
				return child.ForTool().Err
			}
			// The tree lock was released during dispatch. Only the receipt
			// of this child can explain the step that just returned.
			if receipt := t.state.nodes[child.Node.TaskID].planetFailure; receipt != nil &&
				receipt.call == child.Node.ParentRef && receipt.endSeq > a.StateSeq &&
				workflowStepError(child.Err) == driver.SelectionError(receipt.detail.Reason) {
				return receipt
			}
			return child.Err
		}
	}
	if !work.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, work.Deadline)
		defer cancel()
	}
	call := recordWorkflowCall(root.ref)
	switch a.Action {
	case "seed":
		seed, err := c.prepareWorkflowSeed(ctx, s, root.ref, a.Outputs)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return c.commitRunning(root, workflowSeeded, seed)
	case "rework":
		if _, err := r.Rework(r.HeadSeq+1, root.ref, a.EdgeID, a.ReviewSeq); err != nil {
			return err
		}
		return c.commitRunning(root, workflowReworked, workflowReworkRecord{Root: call, EdgeID: a.EdgeID, ReviewSeq: a.ReviewSeq})
	case "complete":
		return c.requestWorkflowCompletion(ctx, root, a)
	case "request_decision":
		return c.requestWorkflowDecision(ctx, root, a)
	case "step":
		if a.TaskID != "" || a.Model != "" || a.Brief != "" {
			return driver.TaskParentMismatch
		}
		if c.bindInteractions == nil {
			return driver.ApprovalUnavailable
		}
		gate, err := r.NextGate(a.NodeID)
		if err != nil {
			return err
		}
		row := interactionRequestRecord{Gate: &gate, Effects: new(driver.Permission)}
		row.Kind = localipc.ApprovalKind
		detail, err := s.workflowGateDetail(gate)
		if err != nil {
			return err
		}
		_, err = c.requestInteraction(ctx, root, row, detail, time.Time{})
		return err
	default:
		return driver.InvalidSelection
	}
}

func workflowNotReady(r *workflow.Runtime, action *driver.WorkflowAction) error {
	id := action.NodeID
	if id == "" {
		id, _ = r.NodeForTask(action.TaskID)
	}
	a := r.Actions()
	if slices.Contains(a.InputTooLarge, id) {
		return driver.SelectionError("workflow_input_too_large")
	}
	if r.Nodes[id].Status == workflow.NodeFailed && a.RemainingRetries[id] == 0 {
		return driver.SelectionError("workflow_retries_exhausted")
	}
	if a.Blocked != nil {
		switch a.Blocked.Reason {
		case workflow.TotalAttemptsExhausted:
			return driver.SelectionError("workflow_total_attempts_exhausted")
		case workflow.ReworksExhausted:
			return driver.SelectionError("workflow_reworks_exhausted")
		}
	}
	return driver.SelectionError("workflow_node_not_ready")
}

// Strip a child's private cause exactly once, retaining its validated
// diagnostic. Workflow-specific codes travel only in the tool result.
func workflowStepError(err error) error {
	if f := providerapi.FailureOf(err); f != nil {
		var detail error
		if providerapi.IsContextOverflow(err) {
			detail = driver.ContextOverflow
		}
		return providerapi.WithFailure(detail, f)
	}
	var selection driver.SelectionError
	var code localipc.CommandError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, workflow.ErrConflict):
		return driver.SelectionError("workflow_state_conflict")
	case errors.Is(err, workflow.ErrInvalid):
		return driver.SelectionError("workflow_output_invalid")
	case errors.As(err, &selection):
		return selection
	case providerapi.IsContextOverflow(err):
		return driver.ContextOverflow
	case errors.As(err, &code):
		return commandError(code, driver.SelectionError(code))
	default:
		return driver.SelectionError("task_failed")
	}
}

func (s *treeState) workflowGateDetail(gate workflow.Gate) (localipc.InteractionDetail, error) {
	// The ledger pins inputs in edge order. Order only the private display
	// copy by input port so the summary and media list agree.
	if slices.ContainsFunc(gate.Inputs, func(in workflow.Input) bool { return in.Modality != agentprofile.Text }) {
		gate.Inputs = slices.Clone(gate.Inputs)
		slices.SortFunc(gate.Inputs, func(a, b workflow.Input) int { return strings.Compare(a.InputPort, b.InputPort) })
	}
	detail := localipc.InteractionDetail{Effects: new(uint8), Summary: workflowGateSummary(gate)}
	for _, in := range gate.Inputs {
		if in.Modality == agentprofile.Text {
			continue
		}
		ref, ok := s.workflowInputMedia(in)
		if !ok {
			return localipc.InteractionDetail{}, errStorage
		}
		detail.Media = append(detail.Media, ref)
	}
	return detail, nil
}

func workflowGateSummary(gate workflow.Gate) string {
	var summary strings.Builder
	fmt.Fprintf(&summary, "Review workflow gate %q. Allow to approve or deny to request changes.\nInput artifacts (%d)", gate.NodeID, len(gate.Inputs))
	for i, in := range gate.Inputs {
		line := fmt.Sprintf("\n%q.%q (attempt %d) -> %q (%q, %d bytes, SHA-256 %s)",
			in.NodeID, in.OutputPort, in.AttemptNo, in.InputPort, in.TypeID, in.Bytes, in.SHA256)
		remaining := fmt.Sprintf("\n%d more artifacts", len(gate.Inputs)-i)
		if summary.Len()+len(line)+len(remaining) > interactionTextLimit {
			summary.WriteString(remaining)
			break
		}
		summary.WriteString(line)
	}
	return summary.String()
}
