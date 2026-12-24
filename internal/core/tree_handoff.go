package core

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type rootBinding struct {
	Seq       int64           `json:"seq"`
	Selection selectionRecord `json:"selection"`
}

func (b *rootBinding) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"seq": &b.Seq, "selection": &b.Selection}, nil)
}

type handoffRecord struct {
	Source             rootBinding         `json:"source"`
	BaseSeq            int64               `json:"base_seq"`
	Bytes              int                 `json:"bytes"`
	SHA256             string              `json:"sha256"`
	ConfirmationSHA256 string              `json:"confirmation_sha256"`
	Action             string              `json:"action,omitempty"`
	Reason             string              `json:"reason,omitempty"`
	Previous           *rootBinding        `json:"previous,omitempty"`
	Point              *driver.ResumePoint `json:"point,omitempty"`
	Delivery           *sharedDelivery     `json:"delivery,omitempty"`
	RequestSHA256      string              `json:"request_sha256,omitempty"`
	RulesSHA256        string              `json:"rules_sha256,omitempty"`
}

func (r *handoffRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"source": &r.Source, "base_seq": &r.BaseSeq, "bytes": &r.Bytes,
		"sha256": &r.SHA256, "confirmation_sha256": &r.ConfirmationSHA256,
	}, map[string]any{
		"action": &r.Action, "reason": &r.Reason, "previous": &r.Previous, "point": &r.Point,
		"delivery": &r.Delivery, "request_sha256": &r.RequestSHA256, "rules_sha256": &r.RulesSHA256,
	})
}

type handoffReceiptRecord struct {
	RunID             string `json:"run_id"`
	TaskID            string `json:"task_id"`
	StartSeq          int64  `json:"start_seq"`
	BackendRef        string `json:"backend_ref"`
	SHA256            string `json:"sha256"`
	AgyConversationID string `json:"agy_conversation_id,omitempty"`
}

type handoffAttempt struct {
	record     handoffRecord
	target     driver.Selection
	binding    sessionBinding
	input      inputRecord // private reference until delivery
	reason     string
	appliedSeq int64
	product    *localipc.HandoffImportResult
}

// Native private IDs are shared by the workspace Engine. An official binding
// retains its instance ID even when another alias shares the same login.
type backendIdentity struct{ driver, provider, ref string }

func identityOf(s driver.Selection) backendIdentity {
	if s.Driver == driver.NativeID {
		return backendIdentity{driver: s.Driver, ref: s.BackendRef}
	}
	return backendIdentity{s.Driver, s.Provider, s.BackendRef}
}

type rootBackend struct {
	initialRole          string
	effectiveSeq         int64
	effectiveRun         string
	point                driver.ResumePoint
	progressRun          string
	toolsSHA256          string
	registrationLanguage promptlang.Language
	nativeTokens         int64 // last main request, including the retained history
	binding              sessionBinding
	scope                officialScope
	agyConversationID    string
	permission           driver.Permission
	usage                providerapi.Usage
	acpProfile           acpProfileRecord
	ruleFree             bool
}

func (s *treeState) rootBinding() rootBinding {
	return rootBinding{Seq: s.selectionSeq, Selection: selectionRecord(s.selection)}
}

func (s *treeState) rootPermissionLimit() *driver.Permission {
	if s.workflow != nil {
		return &s.firstRoot.Permission
	}
	// The original configuration also bounds every later admission.
	if s.firstBinding.Identity != "" {
		return &s.firstBinding.ConfigEffects
	}
	return nil
}

func (s *treeState) handoffBoundary() bool {
	return s.active == "" && driver.TaskTerminal(s.runs[s.lastRun]).Valid() && s.selectionSeq > 0 &&
		s.selection.BackendRef != "" && s.limits != (treeLimits{})
}

func (s *treeState) checkHandoffStart(row startRecord, next driver.Selection, history v2DriverRules) error {
	h := *row.Handoff
	confirmed := h
	confirmed.ConfirmationSHA256 = h.digest(row.InstanceID, s.view.TreeID, row.Workspace, row.WorkspaceID, next, row.PromptLanguage)
	if !s.handoffBoundary() || h.BaseSeq != s.view.Seq || h.Source != s.rootBinding() ||
		h.Bytes < 1 || h.Bytes > driver.MaxHandoffBytes || !ruleHashPattern.MatchString(h.SHA256) ||
		h.ConfirmationSHA256 != confirmed.forBinding(row.OfficialScope, row.Binding).ConfirmationSHA256 {
		return errors.New("handoff does not match the committed source and confirmation")
	}
	source, known := history[s.selection.Driver]
	sameReplacement := h.Action == "replace" && h.Reason == localipc.CodeResumeUnavailable &&
		h.Previous != nil && *h.Previous == h.Source && s.allowsShared()
	if !s.handoffSwitch(next) && !sameReplacement ||
		h.Action != "resume" && s.backendRefUsed("", next, row.OfficialScope) ||
		!history[next.Driver].handoff || !known || !source.handoff && h.Delivery == nil ||
		row.SchedulerVersion != schedulerVersion || row.Rules == nil {
		return errors.New("invalid committed handoff target")
	}
	if err := s.checkHandoffPlan(row, next, history[next.Driver]); err != nil {
		return err
	}
	return history[next.Driver].checkHandoffProfile(row)
}

func (s *treeState) checkHandoffReceipt(row handoffReceiptRecord) error {
	root := s.view.TreeID
	call := s.calls[root]
	attempt, ok := s.handoffs[row.RunID]
	expected := attempt.record.SHA256
	if attempt.record.Action == "replace" {
		if attempt.product == nil {
			return driver.InvalidHandoff
		}
		expected = attempt.product.SHA256
	}
	if !ok || s.active != row.RunID || row.TaskID != root || row.StartSeq != call.seq ||
		row.BackendRef != call.selection.BackendRef || row.SHA256 != expected ||
		attempt.appliedSeq != 0 || call.state != running || s.cancelledScope(root) || !s.rulesReady(root) ||
		call.selection.Driver == v2Antigravity && call.mainCall == 0 {
		return errors.New("handoff receipt does not match the active, unapplied root start and rules")
	}
	return checkV2HandoffConversation(call.selection, row.AgyConversationID, attempt.record.Action == "resume", s.rootBackends)
}

// Use the same frozen eligibility check before previewing Open and on replay.
// Local ACP can disclose the lack of a method only for the current binding.
func (b rootBackend) permitsUnavailableReplacement(next sessionBinding, profile *acpProfileRecord, rule v2DriverRule, current bool) bool {
	return (!rule.nativeResume || current && b.acpProfile.localCommand()) &&
		b.binding.same(next) && b.binding.ACPModeSHA256 == next.ACPModeSHA256 &&
		(profile == nil && b.acpProfile == (acpProfileRecord{}) || profile != nil && *profile == b.acpProfile)
}

func (s *treeState) checkHandoffPlan(row startRecord, next driver.Selection, rule v2DriverRule) error {
	h := row.Handoff
	if err := s.checkHandoffAccess(next, h.RequestSHA256); err != nil {
		return err
	}
	if h.Delivery == nil {
		var rules string
		for _, source := range row.Rules.Sources {
			if source.Level == driver.TurnRules {
				rules = row.Rules.SHA256
				break
			}
		}
		if h.Action != "" || h.Previous != nil || h.Point != nil || h.RequestSHA256 != "" || h.RulesSHA256 != rules || h.Reason != "" {
			return driver.InvalidHandoff
		}
		return nil
	}
	if !s.allowsShared() || next.Role != s.selection.Role || (h.Action == "replace") != (h.Delivery.Import != nil) ||
		!ruleHashPattern.MatchString(h.Delivery.PolicySHA256) || row.Budget == nil || h.Delivery.BudgetSHA256 != row.Budget.handoffHash() {
		return driver.InvalidHandoff
	}
	if err := s.checkSharedDelivery(next, h.Delivery); err != nil {
		return err
	}
	if h.RulesSHA256 != row.Rules.SHA256 || !ruleHashPattern.MatchString(h.RequestSHA256) ||
		row.Input == nil || row.Input.State != inputWithheld && (row.Input.State != inputRecorded || row.Input.Ref == nil ||
		h.RequestSHA256 != handoffQuestion(row.Input.Ref.Bytes, row.Input.Ref.SHA256)) {
		return driver.InvalidHandoff
	}
	old, point := s.resumeTarget(next, rule)
	if old.Seq == 0 {
		if h.Action != "open" || h.Previous != nil || h.Point != nil || h.Reason != "" {
			return driver.InvalidHandoff
		}
		return nil
	}
	if h.Previous == nil || *h.Previous != old {
		return driver.BindingMismatch
	}
	previous := driver.Selection(old.Selection)
	bound := s.rootBackends[identityOf(previous)]
	if bound.binding.PermissionMode == "approval" && row.Binding.PermissionMode != "approval" {
		return driver.PermissionUnsupported
	}
	if bound.scope != row.OfficialScope || bound.binding.check(row.Binding) != nil ||
		next.Driver != driver.NativeID && next.Permission != bound.permission {
		return driver.BindingMismatch
	}
	switch h.Action {
	case "resume":
		if !rule.nativeResume || point == (driver.ResumePoint{}) || h.Reason != "" || h.Point == nil || *h.Point != point || next.BackendRef != previous.BackendRef ||
			!bound.binding.same(row.Binding) {
			return driver.HandoffResumeUnverified
		}
	case "replace":
		if compact := h.Delivery.Import.Compact; compact.Model != "" {
			if next.Driver == driver.NativeID && compact != row.Binding.Compact {
				return driver.BindingMismatch
			}
			provider, _, _ := driver.SplitModelRef(compact.Model)
			if prev, ok := s.sharedTarget(driver.Selection{Driver: driver.NativeID, Provider: provider, Model: compact.Model}); ok {
				if err := s.rootBackends[identityOf(prev)].binding.check(sessionBinding{Identity: compact.Identity, AuthFields: compact.AuthFields}); err != nil {
					return err
				}
			}
		}
		resume := rule.nativeResume
		if h.Reason == localipc.CodeResumeUnavailable {
			if !bound.permitsUnavailableReplacement(row.Binding, row.ACPProfile, rule, old == h.Source) {
				return driver.BindingMismatch
			}
			resume = false
		}
		reason := s.replacementReason(old, point, resume, rule.validProgress != nil)
		// Older Antigravity bindings did not produce progress. Retain their
		// confirmed replacement reason without granting a resume.
		if next.Driver == v2Antigravity && h.Reason == localipc.CodeResumeUnsupported &&
			reason == "resume_point_missing" && bound.progressRun == "" {
			reason = localipc.CodeResumeUnsupported
		}
		if reason == "" {
			reason = string(driver.HandoffResumeUnverified)
		}
		if h.Point != nil || h.Reason != reason {
			return driver.InvalidHandoff
		}
	default:
		return driver.InvalidHandoff
	}
	return nil
}

func (s *treeState) handoffReady() bool {
	attempt, ok := s.handoffs[s.active]
	return !ok || attempt.appliedSeq != 0
}

// For an attempt without a receipt, use the same committed evidence during
// live cleanup and lost-run settlement. RunTurn also includes local setup.
func (s *treeState) handoffMayHaveSent(a handoffAttempt) bool {
	root := s.calls[s.view.TreeID]
	switch {
	case a.record.Action == "replace":
		// The import call alone cannot reach the target. Keep the existing
		// lock once a product has been sealed, including on lost runs.
		return a.product != nil
	case a.target.Driver == driver.NativeID:
		// Native appends the input before its first model call.
		return root.started && s.rulesReady(s.view.TreeID)
	case publishedV2DriverRules[a.target.Driver].official:
		// These drivers commit mainCall before writing any user input, even
		// if they also report inconclusive errors during preparation.
		return root.mainCall != 0
	default:
		return root.started // No known dispatch boundary.
	}
}

func (s *treeState) finishHandoff(row finishRecord) {
	a, ok := s.handoffs[row.RunID]
	if !ok {
		return
	}
	switch {
	case a.appliedSeq != 0:
		if row.Error == string(driver.HandoffHistoryUnverified) {
			a.reason = row.Error
		}
	case row.RunResolution == manualLostRun:
		if s.handoffMayHaveSent(a) {
			a.reason = string(driver.HandoffUnconfirmed)
		}
	default:
		// A committed finish already settled the attempt. In particular,
		// never clear an older unconfirmed verdict on replay.
		switch row.Error {
		case string(driver.HandoffResumeUnverified), string(driver.HandoffContextOverflow), string(driver.HandoffUnconfirmed):
			a.reason = row.Error
		case handoffTurnFailed, string(driver.OfficialPermissionUnavailable):
			// Capture the dispatch boundary while the calls still belong to
			// this run. Cancellation and a bare finish are not a failed send.
			if row.State == failed && a.record.Action != "replace" && !s.handoffMayHaveSent(a) {
				a.reason = localipc.HandoffNotSent
			}
		}
	}
	s.handoffs[row.RunID] = a
}

// The last effective run belongs to this exact reference, even after
// switching away. A failed attempt to replace it cannot change its status.
func (s *treeState) reuseBlock(previous driver.Selection) localipc.CommandError {
	if s.sharedWithdrawn(previous) {
		return errContextWithdrawn
	}
	bound := s.rootBackends[identityOf(previous)]
	if s.handoffs[bound.effectiveRun].reason == string(driver.HandoffHistoryUnverified) {
		return localipc.CommandError(driver.HandoffHistoryUnverified)
	}
	return ""
}

func (s *treeState) backendRefUsed(excludeTask string, selection driver.Selection, scope officialScope) bool {
	key := identityOf(selection)
	if _, known := s.rootBackends[key]; known {
		return true
	}
	alias := func(other backendIdentity, otherScope officialScope) bool {
		return scope != "" && scope == otherScope && other.driver == key.driver && other.ref == key.ref
	}
	if scope != "" {
		for other, bound := range s.rootBackends {
			if alias(other, bound.scope) {
				return true
			}
		}
	}
	for id, node := range s.nodes {
		other := identityOf(node.selection)
		if id != s.view.TreeID && id != excludeTask &&
			(other == key || alias(other, node.scope) || (selection.Driver == driver.NativeID && id == selection.BackendRef)) {
			return true
		}
	}
	return false
}

func (s *treeState) rememberRootBackend(selected driver.Selection, row startRecord) {
	if selected.BackendRef == "" {
		return
	}
	key := identityOf(selected)
	bound, known := s.rootBackends[key]
	if known && row.Handoff != nil {
		// A resume attempt cannot change the old thread before its receipt.
		return
	}
	bound.binding = row.Binding
	if !known {
		bound.toolsSHA256 = row.CodexToolsSHA256
		if publishedV2DriverRules[selected.Driver].registration != nil {
			bound.registrationLanguage = row.PromptLanguage
		}
		bound.initialRole = selected.Role
		bound.scope = row.OfficialScope
		bound.permission = selected.Permission
	}
	if row.ACPProfile != nil {
		bound.acpProfile = *row.ACPProfile
		bound.ruleFree = (!known || bound.ruleFree) && row.Rules.Bytes == 0
	}
	s.rootBackends[key] = bound
}

func (s *treeState) setRootBinding(seq int64, selected driver.Selection) {
	s.selection, s.selectionSeq = selected, seq
	if selected.BackendRef != "" {
		key := identityOf(selected)
		bound := s.rootBackends[key]
		bound.effectiveSeq, bound.effectiveRun = seq, s.active
		bound.nativeTokens = 0
		s.rootBackends[key] = bound
	}
	node := s.nodes[s.view.TreeID]
	node.selection = selected
	s.nodes[s.view.TreeID] = node
}

func (s *treeState) backendUsage(id string) providerapi.Usage {
	if id == s.view.TreeID {
		return s.rootBackends[identityOf(s.calls[id].selection)].usage
	}
	return s.nodes[id].usage
}

func (s *treeState) recordBackendUsage(id string, delta *providerapi.Usage) {
	usage, _ := addBackendUsage(s.backendUsage(id), delta)
	s.setBackendUsage(id, usage)
}

func (s *treeState) setBackendUsage(id string, usage providerapi.Usage) {
	if id == s.view.TreeID {
		key := identityOf(s.calls[id].selection)
		backend := s.rootBackends[key]
		backend.usage = usage
		s.rootBackends[key] = backend
	} else {
		node := s.nodes[id]
		node.usage = usage
		s.nodes[id] = node
	}
}
