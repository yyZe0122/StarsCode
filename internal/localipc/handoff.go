package localipc

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	HandoffPending     = "pending"
	HandoffApplied     = "applied"
	HandoffUnconfirmed = "unconfirmed"

	// Receipt detail only. This is never a start_turn refusal.
	HandoffNotSent = "handoff_not_sent"
)

// BindHandoffTree pins the preview's generation. Core calls it under the
// tree lock after a possible cold Seed. Direct host calls have no IPC reply.
func (s *Server) BindHandoffTree(p PrepareHandoffParams) bool {
	if p.history == nil {
		return true
	}
	value, ok := s.trees.Load(p.TreeID)
	if !ok {
		return false
	}
	if p.history.tree == nil {
		p.history.tree = value.(*tree)
	}
	return p.history.tree == value
}

type handoffHost interface {
	PrepareHandoff(PrepareHandoffParams) (PrepareHandoffResult, error)
	GetTurnHandoff(RunParams) (TurnHandoffResult, error)
}

func handoffQuery(method string) bool {
	return method == HandoffCapabilities || method == PrepareHandoff || method == GetTurnHandoff
}

func validHandoffBody(body string) bool {
	_, err := driver.NewHandoff(body)
	return err == nil
}

func (p StartTurnParams) handoffError() string {
	if !p.Handoff.Confirmed || !validHandoffBody(p.Handoff.Body) {
		return string(driver.InvalidHandoff)
	}
	if len(p.Input) > driver.MaxHandoffInputBytes || strings.TrimSpace(p.Input) == "" {
		return "invalid_input"
	}
	if ctx := p.Handoff.Context; ctx != nil && (ctx.InputBytes != len(p.Input) || ctx.InputSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(p.Input)))) {
		return string(driver.InvalidHandoff)
	}
	return ""
}

func decodePrepareHandoff(o object) (PrepareHandoffParams, error) {
	var p PrepareHandoffParams
	if err := o.takeTurnOverrides(&p.SystemPrompt, &p.SubagentModel, &p.SkipHistoryMedia); err != nil {
		return p, err
	}
	var body *unicodeText
	if !validHandoffTargetText(o) {
		return p, errFrameUTF8
	}
	if err := o.decode(map[string]any{"workspace": &p.Workspace, "tree_id": &p.TreeID, "driver": &p.Driver, "model": &p.Model},
		map[string]any{"provider": &p.Provider, "mode": &p.Mode, "permission_tier": &p.PermissionTier, "effort": &p.Effort, "body": &body, "context": &p.Context,
			"prompt_language": &p.PromptLanguage}); err != nil {
		return p, err
	}
	if err := (StartTurnParams{PermissionTier: p.PermissionTier, Mode: p.Mode}).ValidatePermissionTier(); err != nil {
		return p, err
	}
	if p.Effort != nil && !pairedSurrogates(o["effort"]) {
		return p, errFrameUTF8
	}
	if !validTurnEffort(&p.Driver, p.Effort) {
		return p, CommandError(driver.InvalidSelection)
	}
	if body != nil {
		p.Body = new(string(*body))
	}
	return p, checkTreeID(p.TreeID)
}

// The preview and its confirmation must address the exact same recipient.
// Do not let encoding/json replace a malformed UTF-16 escape with U+FFFD.
func validHandoffTargetText(o object) bool {
	for _, key := range []string{"workspace", "driver", "provider", "model", "mode"} {
		if !pairedSurrogates(o[key]) {
			return false
		}
	}
	return true
}

// Keep quotes, field names, and all whitespace in the ordinary envelope.
// The typed decoders below still require valid Unicode strings.
func encodedTextBytes(raw []byte) int {
	if len(raw) < 2 || raw[0] != '"' {
		return 0
	}
	return len(raw) - 2
}

func (p *HandoffConfirmation) decode(raw []byte, withoutInput int) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if withoutInput-encodedTextBytes(o["body"]) > MaxPayloadBytes {
		return ErrFrameSize
	}
	*p = HandoffConfirmation{}
	if err := o.decode(map[string]any{
		"base_seq": (*wireSequence)(&p.BaseSeq), "body": (*unicodeText)(&p.Body), "confirmation_sha256": &p.ConfirmationSHA256,
	}, map[string]any{"confirmed": &p.Confirmed, "context": &p.Context, "action": &p.Action, "confirm_new": &p.ConfirmNew}); err != nil {
		return err
	}
	if p.Context == nil {
		if o["action"] != nil || o["confirm_new"] != nil {
			return errSharedContext
		}
		return nil
	}
	if !p.Confirmed || p.BaseSeq < 1 || !driver.ValidProfileRevision(p.ConfirmationSHA256) ||
		!validHandoffAction(p.Action) || (p.Action == "replace") != p.ConfirmNew ||
		o["confirm_new"] != nil && !p.ConfirmNew || p.Context.Fresh && !p.ConfirmNew ||
		!validSharedRefs(p.BaseSeq, p.Context.Include, p.Context.Exclude) {
		return errSharedContext
	}
	return nil
}

func (p *HandoffConfirmation) UnmarshalJSON(raw []byte) error {
	return p.decode(raw, 0)
}

func (s *HandoffSelection) UnmarshalJSON(raw []byte) error {
	return s.decode(raw, false)
}

type negotiatedHandoffTarget HandoffSelection

func (s *negotiatedHandoffTarget) UnmarshalJSON(raw []byte) error {
	return (*HandoffSelection)(s).decode(raw, true)
}

func (s *HandoffSelection) decode(raw []byte, negotiatedTarget bool) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if !pairedSurrogates(raw) {
		return errFrameUTF8
	}
	if err := o.decode(map[string]any{
		"driver": &s.Driver, "provider": &s.Provider, "model": &s.Model, "role": (*unicodeText)(&s.Role),
		"requested_mode": &s.RequestedMode, "effective_mode": &s.Mode, "effective_permission": &s.Permission,
		"permission_tier": &s.PermissionTier, "permission_rules": (*PermissionRuleSummary)(&s.PermissionRules),
	}, map[string]any{"backend_ref": &s.BackendRef}); err != nil {
		return err
	}
	// Once decoded, an explicit empty reference would look like an omission.
	if negotiatedTarget && o["backend_ref"] != nil && strings.TrimSpace(s.BackendRef) == "" {
		return errContinuity
	}
	return checkHandoffSelection(*s)
}

func (b *HandoffBinding) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	return o.decode(map[string]any{"seq": (*wireSequence)(&b.Seq), "selection": &b.Selection}, nil)
}

func (m *HandoffMetadata) fields() map[string]any {
	return map[string]any{
		"source": &m.Source, "target": &m.Target, "base_seq": (*wireSequence)(&m.BaseSeq),
		"bytes": &m.Bytes, "sha256": &m.SHA256, "confirmation_sha256": &m.ConfirmationSHA256,
	}
}

func decodePreparedHandoff(o object) (PrepareHandoffResult, error) {
	var p PrepareHandoffResult
	fields := p.HandoffMetadata.fields()
	if o["continuity"] != nil {
		fields["target"] = (*negotiatedHandoffTarget)(&p.Target)
	}
	fields["body"] = (*unicodeText)(&p.Body)
	if err := o.decode(fields, map[string]any{"plan": &p.Plan, "continuity": &p.Continuity}); err != nil {
		return p, err
	}
	if err := p.checkContinuity(); err != nil {
		return p, err
	}
	if err := checkHandoffMetadata(p.HandoffMetadata); err != nil {
		return p, err
	}
	if plan := p.Plan; plan != nil && (p.BaseSeq < 1 || p.Source.Seq < 1 || p.Source.Seq > p.BaseSeq ||
		!driver.ValidProfileRevision(p.ConfirmationSHA256) || !validSharedRefs(p.BaseSeq, plan.selected(), plan.Skipped)) {
		return PrepareHandoffResult{}, errSharedContext
	}
	body, err := driver.NewHandoff(p.Body)
	if err != nil || p.Bytes != body.Bytes() || p.SHA256 != body.SHA256() {
		return PrepareHandoffResult{}, errors.New("localipc: invalid handoff preview")
	}
	return p, nil
}

func (r *TurnHandoffRecord) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	fields := r.HandoffMetadata.fields()
	fields["state"], fields["effective_binding"] = &r.State, &r.Effective
	r.Reason, r.Import = "", nil
	if err := o.decode(fields, map[string]any{"reason": &r.Reason, "import": &r.Import}); err != nil {
		return err
	}
	if err := checkHandoffMetadata(r.HandoffMetadata); err != nil {
		return err
	}
	if r.Reason == HandoffNotSent {
		source := r.Source.Selection
		if r.State != HandoffUnconfirmed || r.Import != nil || strings.TrimSpace(source.BackendRef) == "" ||
			strings.TrimSpace(r.Target.BackendRef) == "" || source.Role != r.Target.Role ||
			source.Driver == r.Target.Driver && source.Model == r.Target.Model {
			return errSharedContext
		}
	} else if r.Reason == string(driver.HandoffHistoryUnverified) {
		if r.State != HandoffApplied || r.Import != nil || r.Target.Driver != "codex" ||
			r.Source.Selection.Driver == r.Target.Driver && r.Source.Selection.Model == r.Target.Model {
			return errSharedContext
		}
	} else if o["reason"] != nil && (r.State != HandoffUnconfirmed || r.Reason != "handoff_resume_unverified" &&
		r.Reason != string(driver.HandoffContextOverflow) && r.Reason != string(driver.HandoffUnconfirmed)) {
		return errSharedContext
	}
	if r.Source.Seq < 1 || r.Source.Seq > r.BaseSeq || r.Bytes < 1 || r.Bytes > driver.MaxHandoffBytes ||
		!driver.ValidProfileRevision(r.SHA256) || !driver.ValidProfileRevision(r.ConfirmationSHA256) ||
		r.Import != nil && (r.Reason == "handoff_resume_unverified" || r.State == HandoffApplied && r.Import.Result == nil) {
		return errSharedContext
	}
	switch r.State {
	case HandoffPending, HandoffUnconfirmed:
		if r.Effective != r.Source {
			return errSharedContext
		}
	case HandoffApplied:
		// The first event after the preview is run.started. Both sequences
		// are nonnegative, so subtracting also works at the int64 limit.
		if r.Effective.Seq-r.BaseSeq <= 1 || r.Effective.Selection != r.Target || r.Target.BackendRef == "" {
			return errSharedContext
		}
	default:
		return errors.New("localipc: invalid handoff delivery state")
	}
	return nil
}

func checkHandoffSelection(s HandoffSelection) error {
	if !driver.Mode(s.RequestedMode).Valid() || !s.PermissionTier.Valid() || s.PermissionTier.Mode() != driver.Mode(s.Mode) ||
		driver.Permission(s.Permission)&^driver.AllEffects != 0 ||
		(s.RequestedMode == "plan" || s.Role == driver.RoleExplore) && s.PermissionTier != driver.TierPlan ||
		s.PermissionTier == driver.TierPlan && driver.Permission(s.Permission)&driver.MutatingEffects != 0 ||
		!PermissionRuleSummary(s.PermissionRules).Valid() {
		return driver.InvalidSelection
	}
	return checkFrameStrings(s.Driver, s.Provider, s.Model, s.Role, s.RequestedMode, s.Mode, s.BackendRef)
}

func checkHandoffMetadata(m HandoffMetadata) error {
	if err := checkHandoffSelection(m.Source.Selection); err != nil {
		return err
	}
	if err := checkHandoffSelection(m.Target); err != nil {
		return err
	}
	// A manual root handoff can renew authority, but cannot replace the
	// explicit rule set. Descendants keep their own admission ceilings.
	if m.Target.PermissionRules != m.Source.Selection.PermissionRules {
		return driver.PermissionEscalation
	}
	return checkFrameStrings(m.SHA256, m.ConfirmationSHA256)
}
