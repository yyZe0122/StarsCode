package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	AgentProfilesUse = "agent_profiles_use"
	ProfilePreflight = "profile_preflight"
)

type profileUseHost interface {
	ProfilePreflight(context.Context, ProfilePreflightParams) (ProfilePreflightResult, error)
}

func (h HelloAck) supportsProfileUse() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, AgentProfilesUse)
}

// A session can carry a frozen profile even when the turn names a driver.
func (p StartTurnParams) MayUseProfileCandidates() bool {
	return p.ProfileRef != nil || p.SessionID != nil
}

// Profile and media turns can require several independent capabilities.
// Defer the strict object error and field decoding until after all gates.
type gatedTurnFields struct {
	fields       object
	err          error
	payloadBytes int
}

type ProfilePreflightParams struct {
	PromptLanguage promptlang.Language     `json:"prompt_language,omitempty"`
	Workspace      string                  `json:"workspace"`
	Ref            driver.ProfileRef       `json:"ref"`
	Parent         *ProfilePreflightParent `json:"parent,omitempty"`

	NoProfileCandidates bool `json:"-"`
	NoAntigravity       bool `json:"-"`
}

// Only the host can resolve an admission's selection and permissions.
type ProfilePreflightParent struct {
	TreeID       string `json:"tree_id"`
	RunID        string `json:"run_id"`
	TaskID       string `json:"task_id"`
	AdmissionSeq int64  `json:"admission_seq,string"`
}

func decodeProfilePreflightParams(raw json.RawMessage) (ProfilePreflightParams, error) {
	var p ProfilePreflightParams
	var parent json.RawMessage
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"workspace": (*unicodeText)(&p.Workspace), "ref": &p.Ref},
		map[string]any{"parent": &parent, "prompt_language": &p.PromptLanguage}) != nil ||
		strings.TrimSpace(p.Workspace) == "" || strings.ContainsRune(p.Workspace, 0) {
		return ProfilePreflightParams{}, errProfileParams
	}
	if parent != nil {
		var a ProfilePreflightParent
		fields, err := parseObject(parent)
		if err != nil || fields.decode(map[string]any{
			"tree_id": &a.TreeID, "run_id": &a.RunID, "task_id": &a.TaskID,
			"admission_seq": (*wireSequence)(&a.AdmissionSeq),
		}, nil) != nil || !hexIDPattern.MatchString(a.TreeID) || !hexIDPattern.MatchString(a.RunID) ||
			!hexIDPattern.MatchString(a.TaskID) || a.AdmissionSeq <= 0 {
			return ProfilePreflightParams{}, errProfileParams
		}
		p.Parent = &a
	}
	return p, nil
}

// Selection is absent if the binding could not be resolved. The ceiling is
// the profile's declared mask, including zero, before admission narrows it.
type ProfilePreflightResult struct {
	Failure           *providerapi.Failure `json:"failure,omitempty"`
	Ref               driver.ProfileRef    `json:"ref"`
	Basis             string               `json:"basis"`
	State             string               `json:"state"`
	Reason            string               `json:"reason"`
	PermissionCeiling driver.Permission    `json:"permission_ceiling"`
	Selection         *HandoffSelection    `json:"selection,omitempty"`
}

func decodeProfilePreflightResult(o object, frameBytes int) (ProfilePreflightResult, error) {
	var v ProfilePreflightResult
	if frameBytes > MaxPayloadBytes {
		return v, ErrFrameSize
	}
	var selection json.RawMessage
	if o.decode(map[string]any{
		"ref": &v.Ref, "basis": &v.Basis, "state": &v.State, "reason": &v.Reason, "permission_ceiling": &v.PermissionCeiling,
	}, map[string]any{"selection": &selection, "failure": &v.Failure}) != nil {
		return ProfilePreflightResult{}, errProfileResult
	}
	if selection != nil {
		// Preflight has no backend session. Reject even an empty backend_ref.
		var s HandoffSelection
		fields, err := parseObject(selection)
		if err != nil || !pairedSurrogates(selection) || fields.decode(map[string]any{
			"driver": &s.Driver, "provider": &s.Provider, "model": &s.Model, "role": &s.Role,
			"requested_mode": &s.RequestedMode, "effective_mode": &s.Mode, "effective_permission": &s.Permission,
		}, nil) != nil {
			return ProfilePreflightResult{}, errProfileResult
		}
		v.Selection = &s
	}
	return v, v.validate()
}

func (v ProfilePreflightResult) validate() error {
	if v.Failure != nil && (v.State != "blocked" || !v.Failure.Valid()) || !v.Ref.Valid() || v.Basis != "running" && v.Basis != "prospective" || v.PermissionCeiling&^driver.AllEffects != 0 {
		return errProfileResult
	}
	switch v.State {
	case "allowed":
		if v.Reason != "supported" || v.Selection == nil {
			return errProfileResult
		}
	case "conditional":
		if v.Reason != "parent_required" && (v.Reason != "worktree_checkout_required" || v.Selection == nil) {
			return errProfileResult
		}
	case "blocked":
		if !profileBlockedReason(v.Reason) {
			return errProfileResult
		}
	default:
		return errProfileResult
	}
	if s := v.Selection; s != nil {
		if err := checkHandoffSelection(*s); err != nil {
			return err
		}
		provider, model, ok := driver.SplitModelRef(s.Model)
		requested, effective := driver.Mode(s.RequestedMode), driver.Mode(s.Mode)
		permission := driver.Permission(s.Permission)
		if !ok || provider != s.Provider || !tokenPattern.MatchString(s.Driver) || !driver.ValidRole(s.Role) ||
			!requested.Valid() || !effective.Valid() || s.BackendRef != "" || permission&^v.PermissionCeiling != 0 ||
			(requested == driver.Plan || s.Role == driver.RoleExplore) && effective != driver.Plan ||
			effective == driver.Plan && permission&driver.MutatingEffects != 0 ||
			strings.ContainsAny(s.Model, "\\{}") || strings.Contains(s.Model, ":/") || strings.HasPrefix(model, "/") ||
			strings.Contains("/"+s.Model+"/", "/../") || strings.IndexFunc(s.Model, unicode.IsControl) >= 0 {
			return errProfileResult
		}
	}
	return nil
}

func profileBlockedReason(reason string) bool {
	switch driver.SelectionError(reason) {
	case driver.InvalidSelection, driver.UnknownDriver, driver.UnknownProvider, driver.UnknownModel, driver.UnknownRole,
		driver.ModelUnavailable, driver.BindingMismatch, driver.PermissionEscalation, driver.StrictPlanUnsupported,
		driver.PermissionUnsupported, driver.ApprovalUnavailable, driver.ResumeUnsupported, driver.ModalityUnsupported,
		driver.TaskParentMismatch, driver.TreeDepthLimit, driver.TreeNodeLimit, driver.TaskBudgetExceeded, driver.RulesError,
		driver.WorktreeRequiresHost, driver.WorktreeNested, driver.WorktreeBindingMismatch, driver.WorktreeUnresolved,
		"worktree_invalid_root", "worktree_invalid_repository", "worktree_invalid_base", "worktree_checkout_failed",
		"worktree_unavailable", "step_limit_unsupported", "config_error", "config_invalid", "config_unsafe",
		"config_io_error", "credential_unavailable", "profile_candidates_exhausted":
		return true
	}
	return false
}

// Only retain the expected result type and reference, never the workspace,
// user input, or parent invocation.
type profileUseReply struct {
	method string
	ref    driver.ProfileRef
}

func (want profileUseReply) matches(value any) bool {
	switch v := value.(type) {
	case ProfilePreflightResult:
		return want.method == ProfilePreflight && v.Ref == want.ref
	case StartTurnResult:
		return want.method == methodStartTurn
	}
	return false
}

func startTurnCode(code string) bool {
	switch driver.SelectionError(code) {
	case driver.InvalidHandoff, driver.HandoffUnsupported, driver.HandoffContextOverflow, driver.HandoffUnconfirmed,
		"handoff_resume_unverified", "context_withdrawn", "invalid_shared_context",
		"media_not_found", "unsupported_command",
		"invalid_input", "invalid_timeout", "unsupported_session", "workspace_mismatch", "run_busy", "run_unresolved",
		"engine_error", "deadline_exceeded", "auth_required", "unknown_session",
		"session_binding_missing", "session_connection_changed", "runtime_directory_error", "official_permission_unavailable",
		"model_route_failed":
		return true
	}
	return profileBlockedReason(code)
}

// A sanitized error from another method cannot settle a protected start_turn.
func validStartTurnError(e Error) bool {
	return e == (Error{Failure: e.Failure, RequestID: e.RequestID, Code: e.Code}) &&
		(startTurnCode(e.Code) || SafeProfileError(e).Code == e.Code)
}

func profileUseCode(code string) bool {
	switch code {
	case "media_quota_exceeded", "invalid_media", "invalid_offset", "export_conflict", "invalid_path", "permission_denied", "interaction_not_pending":
		return true
	}
	return startTurnCode(code)
}

// Private receipts must never retain DetailedError, even with turn_rules.
func profileUseError(err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	var selection driver.SelectionError
	if !errors.As(err, &code) && errors.As(err, &selection) {
		code = CommandError(selection)
	}
	if profileUseCode(string(code)) {
		return scopedError(code, err)
	}
	return profileError(err)
}

// SafeProfileUseError drops peer diagnostics and unknown error codes.
func SafeProfileUseError(e Error) Error {
	if profileUseCode(e.Code) {
		return Error{Failure: e.Failure, RequestID: e.RequestID, Code: e.Code}
	}
	return SafeProfileError(e)
}
