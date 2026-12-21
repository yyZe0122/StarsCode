package core

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const errContextWithdrawn = localipc.CommandError("context_withdrawn")

type handoffPreparation struct {
	choice   rootChoice
	record   handoffRecord
	plan     *localipc.HandoffPlan
	body     string
	material *importMaterial
}

// Both preview and admission run under the tree lock. Only admission holds
// the turn lease. Neither step writes the draft or opens a backend.
func (c *Core) buildHandoff(t *turnTree, snapshot *providerconfig.Snapshot, params localipc.StartTurnParams, request *localipc.HandoffContext, edited *string, noHistory bool, systemPrompt *string) (handoffPreparation, error) {
	var p handoffPreparation
	s := t.state
	target, err := c.checkHandoffTarget(s, params, request != nil)
	if err != nil {
		return p, err
	}
	if request != nil {
		if request.InputBytes < 1 || request.InputBytes > session.MaxTreeInputBytes || !ruleHashPattern.MatchString(request.InputSHA256) {
			return p, errInvalidShared
		}
		if !s.allowsShared() {
			if s.rootProfile == (profileRecord{}) || params.Handoff != nil || request.Fresh || len(request.Include)+len(request.Exclude) != 0 {
				return p, errInvalidShared
			}
			// A plain probe of a frozen role follows the restricted preview path.
			request = nil
		} else if noHistory {
			return p, errInvalidShared
		}
	}
	if request != nil {
		if params.Role != nil && *params.Role != s.selection.Role {
			return p, selectionFailure(driver.InvalidHandoff)
		}
		p.record.RequestSHA256 = handoffQuestion(request.InputBytes, request.InputSHA256)
	}
	if err := s.checkHandoffAccess(target, p.record.RequestSHA256); err != nil {
		return p, selectionFailure(err)
	}
	if request == nil {
		p.choice, err = c.chooseExistingRoot(snapshot, s, params, s.selection, s.limits, true)
		if err != nil {
			return p, err
		}
		if systemPrompt != nil {
			if err := c.applyTurnPrompt(&p.choice, systemPrompt); err != nil {
				return p, err
			}
			p.record.RulesSHA256 = p.choice.spec.Rules.SHA256()
		}
		if edited == nil {
			p.body, err = c.handoffDraft(s, p.choice.spec.PromptLanguage, p.choice.spec.Selection.Permission, !noHistory && s.rootProfile == (profileRecord{}))
			if err != nil {
				return p, err
			}
		} else {
			p.body = *edited
		}
		if notice := s.handoffMediaNotice(p.choice.spec.PromptLanguage); !strings.HasPrefix(p.body, notice) && strings.TrimSpace(p.body) != "" {
			p.body = notice + p.body
		}
		if c.shouldWithholdInput(p.body) {
			return p, selectionFailure(driver.InvalidHandoff)
		}
	} else {
		ctx := *request
		p.choice, err = c.sharedHandoffChoice(t, snapshot, params, target, &ctx, &p.record)
		if err != nil {
			return p, err
		}
		if err := c.applyTurnPrompt(&p.choice, systemPrompt); err != nil {
			return p, err
		}
		p.record.RulesSHA256 = p.choice.spec.Rules.SHA256()
		budget := driver.MaxHandoffBytes
		if p.record.Action == "replace" {
			p.material, err = c.newImportMaterial(s, p.choice)
		} else {
			budget, err = s.handoffBudget(p.choice, ctx.InputBytes)
		}
		if err != nil {
			return p, err
		}
		p.plan = new(localipc.HandoffPlan)
		refBudget := p.manifestBudget(s)
		p.body, *p.plan, p.record.Delivery, err = c.selectSharedDraft(s, p.choice.spec.PromptLanguage, p.choice.spec.Selection, p.record.Action, p.record.Reason, ctx, edited, budget, p.material, refBudget)
		if err != nil {
			return p, err
		}
		p.record.Delivery.PolicySHA256 = handoffPolicy(p.choice, *request, params.AllowRecall, p.material)
		p.record.Delivery.BudgetSHA256 = p.choice.budget.handoffHash()
	}
	caps := p.choice.adapter.caps
	if !caps.AcceptsHandoff() || !caps.NativeResume && (!params.Continuity || request == nil) {
		return p, selectionFailure(driver.HandoffUnsupported)
	}
	selected := p.choice.spec.Selection
	if sharedKey(selected) != sharedKey(target) {
		return p, selectionFailure(driver.BindingMismatch)
	}
	payload, err := driver.NewHandoffFor(p.choice.spec.PromptLanguage, p.body)
	if err != nil {
		return p, selectionFailure(err)
	}
	r := &p.record
	r.Source, r.BaseSeq, r.Bytes, r.SHA256 = s.rootBinding(), s.view.Seq, payload.Bytes(), payload.SHA256()
	r.ConfirmationSHA256 = r.digest(c.instance, s.view.TreeID, s.workspace, s.workspaceID, selected, payload.PromptLanguage())
	p.record = r.forBinding(p.choice.binding.scope, p.choice.evidence)
	return p, nil
}

// Do not save a bare hash of a withheld input, even as part of a receipt.
func handoffQuestion(size int, digest string) string {
	return bindingHash("handoff request", fmt.Sprint(size), digest)
}

func (s *treeState) checkHandoffAccess(target driver.Selection, request string) error {
	for _, a := range s.handoffs {
		if a.reason == string(driver.HandoffUnconfirmed) && (a.record.Source.Seq == s.selectionSeq ||
			sharedKey(a.target) == sharedKey(target) || request != "" && a.record.RequestSHA256 == request) {
			return driver.HandoffUnconfirmed
		}
	}
	if s.allowsShared() && request == "" {
		if _, ok := s.sharedTarget(target); ok || s.sharedRestricted() {
			return driver.InvalidHandoff
		}
	}
	return nil
}

func (s *treeState) replacementReason(old rootBinding, point driver.ResumePoint, resume, proof bool) string {
	previous := driver.Selection(old.Selection)
	if reason := s.reuseBlock(previous); reason != "" {
		return string(reason)
	}
	switch {
	case !resume:
		return localipc.CodeResumeUnavailable
	case !proof:
		return localipc.CodeResumeUnsupported
	case point == (driver.ResumePoint{}):
		return "resume_point_missing"
	default:
		return ""
	}
}

// Resume the destination's private thread under the current root role.
// Keep the historical selection intact for confirmation and replay.
func (s *treeState) handoffCandidate(previous driver.Selection, prior sessionBinding) rootCandidate {
	previous.Role = s.selection.Role
	return rootCandidate{selection: previous, prior: prior, limit: s.rootPermissionLimit(), limits: s.limits, checkBindingOnly: true}
}

func (c *Core) checkPreviousTarget(s *treeState, snapshot *providerconfig.Snapshot, params localipc.StartTurnParams, previous driver.Selection) (rootChoice, error) {
	bound := s.rootBackends[identityOf(previous)]
	if err := c.verifyConnection(snapshot, previous, bound.binding); err != nil {
		return rootChoice{}, err
	}
	// Always validate the old connection and its effective tool ceiling before
	// offering a replacement. An unavailable permission cannot authorize Open.
	choice, err := c.admitRoot(snapshot, params, s.workspace, s.handoffCandidate(previous, bound.binding), false)
	if err != nil {
		return rootChoice{}, err
	}
	if bound.binding.PermissionMode == "approval" && choice.evidence.PermissionMode != "approval" {
		return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
	}
	if choice.binding.scope != bound.scope || !bound.binding.same(choice.evidence) ||
		choice.binding.profile != nil && *choice.binding.profile != bound.acpProfile ||
		choice.binding.profile == nil && bound.acpProfile != (acpProfileRecord{}) {
		return rootChoice{}, errConnectionChanged
	}
	if check := choice.adapter.checkRegistration; check != nil {
		if err := check(choice.spec.HostTools, bound.registrationLanguage, bound.toolsSHA256); err != nil {
			return rootChoice{}, selectionFailure(err)
		}
	}
	if !choice.adapter.caps.AcceptsHandoff() || !params.Continuity && !choice.adapter.caps.NativeResume {
		return rootChoice{}, selectionFailure(driver.HandoffUnsupported)
	}
	return choice, nil
}

func (c *Core) sharedHandoffChoice(t *turnTree, snapshot *providerconfig.Snapshot, params localipc.StartTurnParams, target driver.Selection, request *localipc.HandoffContext, h *handoffRecord) (rootChoice, error) {
	s := t.state
	source := s.rootEvidence()
	if source.HostTools.RecallRegistered && !params.AllowRecall || source.HostTools.GenerateImageRegistered && !params.MediaOutput {
		return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
	}
	old, point := s.resumeTarget(target, c.history[target.Driver])
	if old.Seq == 0 {
		if request.Fresh || !s.handoffSwitch(target) {
			return rootChoice{}, errInvalidShared
		}
		h.Action = "open"
		return c.chooseExistingRoot(snapshot, s, params, s.selection, s.limits, true)
	}
	previous := driver.Selection(old.Selection)
	bound := s.rootBackends[identityOf(previous)]
	choice, err := c.checkPreviousTarget(s, snapshot, params, previous)
	if err != nil {
		return rootChoice{}, err
	}
	h.Previous = &old
	caps := choice.adapter.caps
	resume := caps.NativeResume
	if !s.handoffSwitch(target) {
		if !params.Continuity || old != s.rootBinding() {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		if resume {
			if err := c.applyTurnPrompt(&choice, params.SystemPrompt); err != nil {
				return rootChoice{}, err
			}
			if t.unverified == nil || *t.unverified != c.resumeRejection(s, choice, params, h.RequestSHA256) {
				return rootChoice{}, selectionFailure(driver.BindingMismatch)
			}
			resume = false
		}
	}
	h.Reason = s.replacementReason(old, point, resume, caps.ProgressProof)
	if request.Fresh {
		retry := t.unverified
		if retry == nil || retry.BaseSeq != s.view.Seq {
			attempt := s.handoffs[s.lastRun]
			if !attempt.permitsFresh() || s.runEnds[s.lastRun] != s.view.Seq {
				return rootChoice{}, errInvalidShared
			}
			retry = &attempt.record
		}
		if h.Reason != "" || retry.Source != s.rootBinding() || retry.Previous == nil || *retry.Previous != old || retry.RequestSHA256 != h.RequestSHA256 {
			return rootChoice{}, errInvalidShared
		}
		h.Reason = string(driver.HandoffResumeUnverified)
		request.Exclude = slices.Clone(request.Exclude)
		for _, ref := range retry.Delivery.Skipped {
			if !slices.Contains(request.Include, ref) && !slices.Contains(request.Exclude, ref) {
				request.Exclude = append(request.Exclude, ref)
			}
		}
	}
	media := rootMediaAdmission{skipHistory: params.SkipHistoryMedia != nil && *params.SkipHistoryMedia}
	if h.Reason != "" {
		if err := media.prepareResume(c, s.workspaceID, s, choice, params, nil); err != nil {
			return rootChoice{}, err
		}
		h.Action = "replace"
		open, err := c.chooseExistingRoot(snapshot, s, params, s.selection, s.limits, true)
		if err != nil {
			return rootChoice{}, err
		}
		if choice.adapter.kind != nativeDriver && open.spec.Selection.Permission != bound.permission {
			return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
		}
		if h.Reason == localipc.CodeResumeUnavailable &&
			!bound.permitsUnavailableReplacement(open.evidence, open.binding.profile, c.history[target.Driver], old == s.rootBinding()) {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		return open, nil
	}
	h.Action, h.Point = "resume", &point
	if slices.ContainsFunc(s.rootMedia(previous), providerapi.MediaRef.IsVideo) {
		choice.evidence.Drawing.Active = false
	}
	if params.Handoff == nil {
		if err := media.prepareResume(c, s.workspaceID, s, choice, params, nil); err != nil {
			return rootChoice{}, err
		}
	}
	return choice, nil
}

// Only Native has a resolved local context window. The other backends own
// their budgets. For Native reserve framing, instructions and tools, then
// estimate retained history from committed inputs, handoffs and replies.
// Its leased first request is still checked against the real packed history.
func (s *treeState) handoffBudget(choice rootChoice, inputBytes int) (int, error) {
	spec := choice.spec
	if choice.adapter.kind != nativeDriver {
		return driver.MaxHandoffBytes, nil
	}
	model, err := choice.snapshot.Resolve(spec.Selection.Model)
	if err != nil {
		return 0, bindingFailure(err)
	}
	window := contextpack.UsableWindow(model.ContextWindow, model.MaxTokens, 0)
	if !window.Known {
		return driver.MaxHandoffBytes, nil
	}
	const framingAndTools = 2048
	reserve := int64(framingAndTools)
	if spec.Selection.BackendRef != "" {
		if measured := s.rootBackends[identityOf(spec.Selection)].nativeTokens; measured > 0 {
			// The last main request already included tools, media and the
			// retained history. Earlier turns may have been summarized.
			reserve = max(reserve, measured)
		} else {
			reserve += s.estimateNativeHistory(spec.Selection)
		}
	}
	tokens := max(0, window.Tokens-contextpack.EstimateText(spec.Rules.Text))
	// The preview knows the new question's byte count, not its text. Three
	// UTF-8 bytes per token covers both ASCII and CJK in the local estimator.
	budget := int(min(max(tokens-reserve, 0), driver.MaxHandoffBytes)*3) - inputBytes
	return min(budget, driver.MaxHandoffBytes), nil
}

func (s *treeState) estimateNativeHistory(selected driver.Selection) int64 {
	id := identityOf(selected)
	var tokens int64
	for run, shared := range s.shared.runs {
		if shared.owner != id {
			continue
		}
		attempt := s.handoffs[run]
		size := attempt.record.Bytes
		if attempt.product != nil {
			size = attempt.product.Bytes
		}
		tokens += int64(size+2)/3 + 2*contextpack.PerMessageOverhead
		for _, input := range shared.inputs {
			if input.TaskID == s.view.TreeID {
				tokens += (int64(input.Bytes) + 2) / 3
			}
		}
	}
	for _, src := range s.shared.sources {
		if src.kind == "reply" && s.shared.runs[src.run].owner == id {
			tokens += contextpack.EstimateText(src.reply.Text)
		}
	}
	for _, media := range s.rootMedia(selected) {
		if media.IsVideo() {
			tokens += 512 + 512*((media.DurationMS+999)/1000)
		} else {
			tokens += 1024
		}
	}
	return tokens
}

func (a handoffAttempt) permitsFresh() bool {
	return a.appliedSeq == 0 && (a.reason == string(driver.HandoffResumeUnverified) ||
		a.record.Action == "replace" && a.record.Reason == string(driver.HandoffResumeUnverified) &&
			(a.reason == string(driver.HandoffContextOverflow) || a.product == nil && a.reason == ""))
}

func (b budgetRecord) handoffHash() string {
	return bindingHash(fmt.Sprint(b.Duration, b.LimitedSteps, b.Steps))
}
