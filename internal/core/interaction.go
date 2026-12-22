package core

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const (
	interactionTextLimit     = 4 << 10
	interactionOptionLimit   = 512
	errInteractionNotPending = localipc.CommandError("interaction_not_pending")
)

type interactionWait struct {
	ctx          context.Context
	deadline     time.Time
	taskDeadline time.Time // approval cutoff for one child, never the parent's wall deadline
	detail       localipc.InteractionDetail
	gapPolicy    *sharedReadPolicy
	askPolicy    *sharedReadPolicy
	followup     *workflowAskBinding
	ready        chan struct{}
	answers      []string
}

func privateQuestionEvent(event driver.Event) bool {
	return event.Tool == "ask_user" && (event.Type == "tool_start" || event.Type == "tool_end")
}

func validDecision(decision driver.ApprovalDecision) bool {
	return decision == driver.Allow || decision == driver.Deny
}

func validInteractionText(text string, limit int) bool {
	return len(text) <= limit && utf8.ValidString(text)
}

func validQuestion(id string, q driver.Question) bool {
	if !validInteractionText(q.Question, interactionTextLimit) || strings.TrimSpace(q.Question) == "" ||
		len(q.Options) > maxQuestionOptions || q.Descriptions != nil && len(q.Descriptions) != len(q.Options) ||
		q.ChoiceOnly && (id != codex.ID || len(q.Options) == 0) || id == codex.ID && q.Multiple ||
		id == claude.ID && (len(q.Options) < 2 || len(q.Options) > 4) {
		return false
	}
	for _, option := range q.Options {
		if !validInteractionText(option, interactionOptionLimit) || q.ChoiceOnly && strings.TrimSpace(option) == "" {
			return false
		}
	}
	for _, description := range q.Descriptions {
		if !validInteractionText(description, interactionTextLimit) || id == codex.ID && len(description) > interactionOptionLimit {
			return false
		}
	}
	return true
}

func answerSeparator(id string, question driver.Question) string {
	if id == claude.ID && question.Multiple {
		return ", "
	}
	return ""
}

func (c *Core) requireNativeApproval(selected *driver.Selection) error {
	if selected.EffectiveTier() == driver.TierPlan {
		return nil
	}
	if c.bindInteractions == nil {
		return driver.ApprovalUnavailable
	}
	selected.PermissionTier = driver.TierWork
	return nil
}

func (c *Core) interactionOptions(call *scheduledCall, opts *driver.TurnOptions) {
	id := call.adapter.id
	invalid := func(code localipc.CommandError) error {
		c.recordInteractionDiagnostic(diagnostics.InteractionRequest, call.ref, diagnostics.Failed)
		return code
	}
	opts.Approve = func(ctx context.Context, req driver.ApprovalRequest) (driver.ApprovalDecision, error) {
		if req.Summary == "" || !validInteractionText(req.Summary, interactionTextLimit) {
			return "", invalid("invalid_approval")
		}
		row := interactionRequestRecord{Effects: &req.Effects}
		row.Kind = localipc.ApprovalKind
		detail := localipc.InteractionDetail{Effects: new(uint8(req.Effects)), Summary: req.Summary}
		answers, err := c.requestDriverInteraction(ctx, call, id, row, detail, req.TaskDeadline)
		if err != nil {
			return "", err
		}
		return driver.ApprovalDecision(answers[0]), nil
	}
	opts.Ask = func(ctx context.Context, req driver.Question) (string, error) {
		if !validQuestion(id, req) {
			return "", invalid("invalid_question")
		}
		row := interactionRequestRecord{OptionCount: new(len(req.Options)), Multiple: &req.Multiple}
		row.Kind = localipc.QuestionKind
		detail := localipc.InteractionDetail{
			Question: req.Question, Options: slices.Clone(req.Options), Descriptions: slices.Clone(req.Descriptions), Multiple: &req.Multiple,
			ChoiceOnly: req.ChoiceOnly, AnswerSeparator: answerSeparator(id, req),
		}
		answers, err := c.requestDriverInteraction(ctx, call, id, row, detail, time.Time{})
		if err != nil {
			return "", err
		}
		return answers[0], nil
	}
	if call.adapter.kind == officialDriver && (id == codex.ID || id == claude.ID) {
		opts.AskGroup = func(ctx context.Context, questions []driver.Question) ([]string, error) {
			if len(questions) < 2 || len(questions) > 4 || id == codex.ID && len(questions) > 3 {
				return nil, invalid("invalid_question")
			}
			group := make([]localipc.InteractionQuestion, len(questions))
			for i, q := range questions {
				if !validQuestion(id, q) {
					return nil, invalid("invalid_question")
				}
				group[i] = localipc.InteractionQuestion{
					Question: q.Question, Options: slices.Clone(q.Options), Descriptions: slices.Clone(q.Descriptions),
					Multiple: q.Multiple, ChoiceOnly: q.ChoiceOnly, AnswerSeparator: answerSeparator(id, q),
				}
			}
			// Only the pending detail owns the group. The durable request has
			// no shared options or private per-question metadata.
			row := interactionRequestRecord{OptionCount: new(0), Multiple: new(false)}
			row.Kind = localipc.QuestionKind
			return c.requestDriverInteraction(ctx, call, id, row, localipc.InteractionDetail{Questions: group}, time.Time{})
		}
	}
	opts.Tasks.BindInteractionClock = func(clock driver.InteractionClock) {
		t := call.run.tree
		t.mu.Lock()
		defer t.mu.Unlock()
		if clock == nil || call.clock != nil {
			return
		}
		if _, metered := call.sampleMeter(); !metered {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if call.held && c.allowedLocked(call) {
			call.clock = clock
			call.effectiveDeadline = time.Time{}
			c.armCallDeadlineLocked(call)
		}
	}
}

func (c *Core) requestDriverInteraction(ctx context.Context, call *scheduledCall, driverID string, row interactionRequestRecord, detail localipc.InteractionDetail, taskDeadline time.Time) ([]string, error) {
	t := call.run.tree
	if !t.mu.lockUntil(ctx) {
		err := context.Cause(ctx)
		c.recordInteractionDiagnostic(diagnostics.InteractionRequest, call.ref, turnDiagnosticResult(err))
		return nil, err
	}
	defer t.mu.Unlock()
	if t.lease.Load() != call.run || t.state.calls[call.ref.TaskID].selection.Driver != driverID {
		return nil, errInteractionNotPending
	}
	return c.requestInteraction(ctx, call, row, detail, taskDeadline)
}

// The caller holds the tree lock, so a gate's version check and request
// share the same critical section. Release it while waiting for the human.
func (c *Core) requestInteraction(ctx context.Context, call *scheduledCall, row interactionRequestRecord, detail localipc.InteractionDetail, taskDeadline time.Time) (_ []string, resultErr error) {
	t, ref := call.run.tree, call.ref
	// Cancellation during the wait cannot undo a confirmed request.
	requested := false
	defer func() {
		if !requested && resultErr != nil {
			c.recordInteractionDiagnostic(diagnostics.InteractionRequest, ref, turnDiagnosticResult(resultErr))
		}
	}()
	if t.problem != nil {
		return nil, t.problem
	}
	if t.lease.Load() != call.run || t.state.calls[ref.TaskID].state != running || call.wait != nil {
		return nil, errInteractionNotPending
	}
	lineage, effects, err := t.state.interactionPath(ref, c.history)
	if err != nil {
		return nil, selectionFailure(err)
	}
	if row.Effects != nil && *row.Effects&^effects != 0 {
		return nil, selectionFailure(driver.PermissionEscalation)
	}
	deadline, _ := ctx.Deadline()
	var preSample driver.BudgetSample
	var preMetered bool
	if call.clock == nil {
		preSample, preMetered = call.sampleMeter()
	}
	wait := &interactionWait{ctx: ctx, deadline: deadline, taskDeadline: taskDeadline, ready: make(chan struct{})}
	wait.gapPolicy = row.gapPolicy
	wait.askPolicy, wait.followup = row.askPolicy, row.Followup
	c.mu.Lock()
	call.wait = wait
	if preMetered {
		c.tightenMeterBudgetLocked(call, preSample)
	}
	allowed := call.held && c.interactionAllowedLocked(call, time.Now())
	if allowed {
		c.armCallDeadlineLocked(call)
	}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if call.wait == wait {
			c.clearInteractionLocked(call)
		}
		c.mu.Unlock()
	}()
	if !allowed {
		return nil, interactionCancellation(call)
	}
	stop := context.AfterFunc(ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if call.wait == wait {
			c.interactionAllowedLocked(call, time.Now())
		}
	})
	defer stop()

	row.RunID, row.TaskID, row.Lineage = ref.RunID, ref.TaskID, lineage
	row.ID = strconv.FormatInt(t.state.view.Seq+1, 10)
	detail.InteractionParams = localipc.InteractionParams{TreeID: ref.TreeID, TaskID: ref.TaskID, Kind: row.Kind, ID: row.ID}
	detail.RunID, detail.Lineage = ref.RunID, lineage
	if row.Kind == localipc.QuestionKind {
		for i := range detail.Questions {
			detail.Questions[i].Key = localipc.QuestionKey(row.ID, i)
		}
		if _, err := localipc.EncodeFrame(localipc.Result{RequestID: longestSubscription, Value: localipc.InteractionResult{Interaction: detail}}); err != nil {
			return nil, localipc.CommandError("invalid_question")
		}
	}
	if err := c.commitRunning(call, interactionRequested, row); err != nil {
		return nil, err
	}
	wait.detail = detail

	at := time.Now()
	requested = true
	c.recordInteractionDiagnostic(diagnostics.InteractionRequest, ref, diagnostics.OK)
	var pauseErr error
	if call.clock != nil {
		pauseErr = call.clock(ref, at, true)
	}
	var sample driver.BudgetSample
	var metered bool
	if pauseErr == nil {
		sample, metered = call.sampleMeter()
	}
	c.mu.Lock()
	if call.clock == nil && metered {
		c.tightenMeterBudgetLocked(call, sample)
	}
	if c.interactionAllowedLocked(call, time.Now()) {
		if call.clock != nil && pauseErr == nil && !metered {
			pauseErr = driver.TaskParentMismatch
		}
		if pauseErr != nil {
			c.cancelInteractionLocked(call, pauseErr, at)
		} else {
			if call.clock != nil {
				call.pausedDuration = sample.Remaining.Duration
			} else {
				call.pausedDuration = call.remainingDuration(at)
				call.pausedForHuman = true
			}
			call.effectiveDeadline = time.Time{}
			c.armCallDeadlineLocked(call)
		}
	}
	c.releaseSlotLocked(call)
	c.grantSlotsLocked()
	c.mu.Unlock()
	t.mu.Unlock()

	// An expired task approval fails closed through the same ledger as an
	// explicit denial. The worker must regain its slot before it can go on.
	expired := false
	if !taskDeadline.IsZero() {
		select {
		case <-call.ctx.Done():
		case <-wait.ready:
		case <-time.After(time.Until(taskDeadline)):
			t.mu.Lock()
			if wait.detail.ID == row.ID && call.ctx.Err() == nil && t.lease.Load() == call.run {
				answer := interactionAnswerRecord{interactionRecord: row.interactionRecord, Decision: new(driver.Deny)}
				if err := c.commitWithConfirmation(call.ctx, call.cleanup, t, interactionAnswered, answer); err != nil {
					return nil, err
				}
				c.resumeInteraction(call, wait, []string{string(driver.Deny)})
				expired = true
			}
			t.mu.Unlock()
		}
	}
	granted := c.waitSlot(call, wait.ready)
	t.mu.Lock()
	if t.problem != nil {
		return nil, t.problem
	}
	if !granted {
		return nil, interactionCancellation(call)
	}
	c.mu.Lock()
	allowed = c.interactionAllowedLocked(call, time.Now())
	grantedAt := call.grantedAt
	c.mu.Unlock()
	if !allowed {
		return nil, interactionCancellation(call)
	}
	if t.lease.Load() != call.run {
		return nil, errInteractionNotPending
	}
	if _, err := t.state.checkInteractionRecord(row.interactionRecord, c.history); err != nil {
		return nil, errInteractionNotPending
	}
	if err := c.commitRunning(call, taskState, taskStateRecord{
		RunID: ref.RunID, TaskID: ref.TaskID, Seq: ref.Seq, State: running,
	}); err != nil {
		return nil, err
	}
	var resumeErr error
	if call.clock != nil {
		resumeErr = call.clock(ref, grantedAt, false)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if resumeErr != nil {
		c.cancelInteractionLocked(call, resumeErr, time.Now())
	}
	if !c.interactionAllowedLocked(call, time.Now()) {
		return nil, interactionCancellation(call)
	}
	if call.clock != nil {
		// The driver now owns the same effective deadline again.
		call.effectiveDeadline = time.Time{}
	}
	// Choosing the return value while holding the scheduler lock makes
	// delivery and cancellation of this invocation mutually exclusive.
	c.clearInteractionLocked(call)
	if expired {
		return nil, context.DeadlineExceeded
	}
	return wait.answers, nil
}

func (c *Core) clearInteractionLocked(call *scheduledCall) {
	call.wait = nil
	if !call.sealed && !call.retired && call.reason == "" {
		c.armCallDeadlineLocked(call)
	}
}

func (c *Core) interactionAllowedLocked(call *scheduledCall, at time.Time) bool {
	if !c.allowedAtLocked(call, at) {
		return false
	}
	if cause := context.Cause(call.wait.ctx); cause != nil {
		c.cancelInteractionLocked(call, cause, at)
	} else {
		return true
	}
	c.grantSlotsLocked()
	return false
}

func (c *Core) cancelInteractionLocked(call *scheduledCall, cause error, at time.Time) {
	signal := driver.Cancellation{At: at, Cause: cause}
	var original driver.Cancellation
	if errors.As(cause, &original) {
		signal = original
	}
	c.cancelCallLocked(call, cancelFailure, signal)
}

func interactionCancellation(call *scheduledCall) error {
	if cause := context.Cause(call.ctx); cause != nil {
		return cause
	}
	return context.Canceled
}

func (c *Core) GetInteraction(p localipc.InteractionParams) (localipc.InteractionResult, error) {
	var out localipc.InteractionResult
	err := c.withPendingInteraction(p, false, func(call *scheduledCall, wait *interactionWait) error {
		out.Interaction = wait.detail
		if wait.followup != nil && (call.run.tree.state.workflow.StateSeq != wait.followup.ExpectedStateSeq ||
			!wait.askPolicy.matches(c.sharedReadPolicy()) || c.shouldWithholdInput(wait.detail.Summary)) {
			out.Interaction.Summary = call.run.tree.state.promptLanguage.Text(
				"补查请求已失效，请拒绝。", "This follow-up request is stale. Deny it.")
		}
		if wait.gapPolicy != nil && (call.run.tree.state.gapApproval.id != p.ID || !wait.gapPolicy.matches(c.sharedReadPolicy())) {
			out.Interaction.Summary = call.run.tree.state.promptLanguage.Text(
				"验收内容已失效。请拒绝并重新核对，允许本次也不会放行。",
				"This acceptance request is stale. Deny and recheck. Allowing it cannot authorize completion.")
		}
		out.Interaction.Lineage = slices.Clone(wait.detail.Lineage)
		out.Interaction.Media = slices.Clone(wait.detail.Media)
		out.Interaction.Options = slices.Clone(wait.detail.Options)
		out.Interaction.Descriptions = slices.Clone(wait.detail.Descriptions)
		out.Interaction.Questions = slices.Clone(wait.detail.Questions)
		for i, q := range out.Interaction.Questions {
			out.Interaction.Questions[i].Options = slices.Clone(q.Options)
			out.Interaction.Questions[i].Descriptions = slices.Clone(q.Descriptions)
		}
		if wait.detail.Effects != nil {
			out.Interaction.Effects = new(*wait.detail.Effects)
		}
		if wait.detail.Multiple != nil {
			out.Interaction.Multiple = new(*wait.detail.Multiple)
		}
		return nil
	})
	return out, err
}

func (c *Core) AnswerApproval(p localipc.ApprovalParams) error {
	return commandHost{c, c.life}.AnswerApproval(p)
}

func (h commandHost) AnswerApproval(p localipc.ApprovalParams) error {
	c := h.Core
	matching := localipc.InteractionParams{TreeID: p.TreeID, TaskID: p.TaskID, Kind: localipc.ApprovalKind, ID: p.ApprovalID}
	decision := driver.ApprovalDecision(p.Decision)
	return c.answerInteraction(h.command, matching, localipc.QuestionParams{}, &decision)
}

func (c *Core) AnswerQuestion(p localipc.QuestionParams) error {
	return commandHost{c, c.life}.AnswerQuestion(p)
}

func (h commandHost) AnswerQuestion(p localipc.QuestionParams) error {
	c := h.Core
	matching := localipc.InteractionParams{TreeID: p.TreeID, TaskID: p.TaskID, Kind: localipc.QuestionKind, ID: p.QuestionID}
	return c.answerInteraction(h.command, matching, p, nil)
}

func (c *Core) answerInteraction(command context.Context, p localipc.InteractionParams, response localipc.QuestionParams, decision *driver.ApprovalDecision) error {
	var ref driver.ParentRef
	recorded := false
	err := c.withPendingInteraction(p, true, func(call *scheduledCall, wait *interactionWait) error {
		ref = call.ref
		var answers []string
		switch {
		case decision != nil:
			if !validDecision(*decision) {
				return localipc.CommandError("invalid_decision")
			}
			answers = []string{string(*decision)}
		case wait.detail.Questions == nil:
			if response.Answers != nil || !driver.ValidQuestionAnswer(response.Answer) ||
				wait.detail.ChoiceOnly && !slices.Contains(wait.detail.Options, response.Answer) {
				return localipc.CommandError("invalid_answer")
			}
			answers = []string{response.Answer}
		default:
			if response.Answer != "" || len(response.Answers) != len(wait.detail.Questions) {
				return localipc.CommandError("invalid_answer")
			}
			answers = make([]string, len(response.Answers))
			for i, item := range response.Answers {
				question := wait.detail.Questions[i]
				if item.Key != question.Key || !driver.ValidQuestionAnswer(item.Answer) ||
					question.ChoiceOnly && !slices.Contains(question.Options, item.Answer) {
					return localipc.CommandError("invalid_answer")
				}
				answers[i] = item.Answer
			}
		}
		row := interactionAnswerRecord{
			interactionRecord: interactionRecord{
				RunID: call.ref.RunID, TaskID: p.TaskID, Kind: p.Kind, ID: p.ID, Lineage: wait.detail.Lineage,
			},
			Decision: decision,
		}
		err := c.commitWithConfirmation(localipc.WithCommand(call.ctx, command), call.cleanup, call.run.tree, interactionAnswered, row)
		// Keep the append outcome before mapping cancellation to the IPC error.
		c.recordInteractionDiagnostic(diagnostics.InteractionAnswer, ref, turnDiagnosticResult(err))
		recorded = true
		if err != nil {
			if callAppendCanceled(call.ctx, err) {
				return errInteractionNotPending
			}
			return err
		}
		c.resumeInteraction(call, wait, answers)
		return nil
	})
	if !recorded {
		c.recordInteractionDiagnostic(diagnostics.InteractionAnswer, ref, turnDiagnosticResult(err))
	}
	return err
}

func (c *Core) resumeInteraction(call *scheduledCall, wait *interactionWait, answers []string) {
	wait.answers, wait.detail = answers, localipc.InteractionDetail{}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.interactionAllowedLocked(call, time.Now()) {
		c.ready = append(c.ready, slotGrant{call, wait.ready})
		c.grantSlotsLocked()
	}
}

func (c *Core) withPendingInteraction(p localipc.InteractionParams, answering bool, run func(*scheduledCall, *interactionWait) error) error {
	if !idPattern.MatchString(p.TreeID) || !idPattern.MatchString(p.TaskID) {
		return errInteractionNotPending
	}
	if !c.beginActivity() {
		return errClosing
	}
	defer c.endActivity()
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	if !t.mu.lockUntil(c.life) {
		return errClosing
	}
	defer t.mu.Unlock()
	if t.problem != nil {
		return t.problem
	}
	// Only a live local waiter can serve an interaction. Check before a cold
	// read can publish a root, including for workflow gate previews and answers.
	r := t.lease.Load()
	s, err := c.loadTreeChecked(t, func(s *treeState) error {
		if answering && s.archivedAt != "" {
			return errSessionArchived
		}
		invocation := s.calls[p.TaskID]
		pending := localipc.Pending{Kind: p.Kind, ID: p.ID, TaskID: p.TaskID}
		if invocation.state != waiting || invocation.interaction != pending || s.cancelledScope(p.TaskID) {
			return errInteractionNotPending
		}
		if r == nil || r.id != s.active || s.instance != c.instance {
			return errRunUnresolved
		}
		return nil
	})
	if errors.Is(err, errNotFound) || errors.Is(err, errUnsupportedTree) {
		return errInteractionNotPending
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	call := r.calls[p.TaskID]
	allowed := call != nil && call.ref.Seq == s.calls[p.TaskID].seq && call.wait != nil &&
		c.interactionAllowedLocked(call, time.Now())
	c.mu.Unlock()
	if !allowed {
		return errInteractionNotPending
	}
	lineage, _, err := s.interactionPath(call.ref, c.history)
	if err != nil || !call.wait.taskDeadline.IsZero() && !time.Now().Before(call.wait.taskDeadline) ||
		call.wait.detail.InteractionParams != p || call.wait.detail.RunID != r.id ||
		!slices.Equal(call.wait.detail.Lineage, lineage) {
		return errInteractionNotPending
	}
	return run(call, call.wait)
}
