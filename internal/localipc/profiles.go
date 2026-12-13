package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	AgentProfilesRead   = "agent_profiles_read"
	AgentProfilesManage = "agent_profiles_manage"
	ProfilesList        = "profiles_list"
	ProfileGet          = "profile_get"
	ProfileSave         = "profile_save"
	ProfileArchive      = "profile_archive"
	ProfileDelete       = "profile_delete"

	ProfilesListLimit = WorkspaceIndexLimit
	ProfileAbsent     = "absent"
)

type profilesReadHost interface {
	ProfilesList(context.Context, ProfilesListParams) (ProfilesListResult, error)
	ProfileGet(context.Context, ProfileGetParams) (ProfileGetResult, error)
}

type profilesManageHost interface {
	ProfileSave(context.Context, ProfileSaveParams) (ProfileWriteResult, error)
	ProfileArchive(context.Context, ProfileArchiveParams) (ProfileWriteResult, error)
	ProfileDelete(context.Context, ProfileDeleteParams) (ProfileWriteResult, error)
}

// An omitted scope selects the workspace's effective view. Only a physical
// global target can be addressed without a workspace.
type ProfilesListParams struct {
	Workspace string       `json:"workspace,omitempty"`
	Scope     driver.Scope `json:"scope,omitempty"`
	AfterID   string       `json:"after_id,omitempty"`
	Limit     int          `json:"limit,omitempty"`
}

type ProfileGetParams struct {
	Workspace string       `json:"workspace,omitempty"`
	Scope     driver.Scope `json:"scope,omitempty"`
	ProfileID string       `json:"profile_id"`
}

type ProfileSaveParams struct {
	Workspace        string                 `json:"workspace,omitempty"`
	Scope            driver.Scope           `json:"scope"`
	ProfileID        string                 `json:"profile_id"`
	ExpectedRevision string                 `json:"expected_revision"`
	Profile          agentprofile.ProfileV1 `json:"profile"`
}

type ProfileArchiveParams struct {
	Workspace        string       `json:"workspace,omitempty"`
	Scope            driver.Scope `json:"scope"`
	ProfileID        string       `json:"profile_id"`
	ExpectedRevision string       `json:"expected_revision"`
}

type ProfileDeleteParams ProfileArchiveParams

func profileCapability(method string) string {
	switch method {
	case ProfilesList, ProfileGet:
		return AgentProfilesRead
	case ProfileSave, ProfileArchive, ProfileDelete:
		return AgentProfilesManage
	}
	return ""
}

var errProfileParams = errors.New("localipc: invalid profile parameters")

func checkProfileParams(method string, params any) error {
	switch method {
	case ProfilesList:
		return checkTypedRequestParams(params, func(p ProfilesListParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.AfterID)
		})
	case ProfileGet:
		return checkTypedRequestParams(params, func(p ProfileGetParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.ProfileID)
		})
	case ProfileSave:
		return checkTypedRequestParams(params, func(p ProfileSaveParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.ProfileID, p.ExpectedRevision)
		})
	case ProfileArchive:
		return checkTypedRequestParams(params, func(p ProfileArchiveParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.ProfileID, p.ExpectedRevision)
		})
	case ProfileDelete:
		return checkTypedRequestParams(params, func(p ProfileDeleteParams) error {
			return checkFrameStrings(p.Workspace, string(p.Scope), p.ProfileID, p.ExpectedRevision)
		})
	}
	return errProfileParams
}

func decodeProfileParams(method string, raw json.RawMessage) (profileParams, error) {
	o, err := parseObject(raw)
	if err != nil {
		return nil, errProfileParams
	}
	var workspace, id, revision string
	var scope driver.Scope
	if o["scope"] != nil && (o.take("scope", &scope) != nil || !scope.Valid()) {
		return nil, errProfileParams
	}
	if scope != driver.GlobalScope || o["workspace"] != nil {
		if o.take("workspace", (*unicodeText)(&workspace)) != nil || strings.TrimSpace(workspace) == "" || strings.ContainsRune(workspace, 0) {
			return nil, errProfileParams
		}
	}
	if method == ProfilesList {
		p := ProfilesListParams{Workspace: workspace, Scope: scope, Limit: ProfilesListLimit}
		if o.decode(nil, map[string]any{"after_id": &p.AfterID, "limit": &p.Limit}) != nil ||
			o["after_id"] != nil && !driver.ValidProfileID(p.AfterID) || p.Limit < 1 || p.Limit > ProfilesListLimit {
			return nil, errProfileParams
		}
		return p, nil
	}
	if o.take("profile_id", &id) != nil || !driver.ValidProfileID(id) {
		return nil, errProfileParams
	}
	if method == ProfileGet {
		if len(o) != 0 {
			return nil, errProfileParams
		}
		return ProfileGetParams{Workspace: workspace, Scope: scope, ProfileID: id}, nil
	}
	if scope == "" || o.take("expected_revision", &revision) != nil ||
		!driver.ValidProfileRevision(revision) && !(method == ProfileSave && revision == ProfileAbsent) {
		return nil, errProfileParams
	}
	if method == ProfileSave {
		// ProfileV1.UnmarshalJSON delegates the exact nested object to agentprofile.Decode.
		var profile agentprofile.ProfileV1
		if o.take("profile", &profile) != nil || len(o) != 0 || profile.ProfileID != id {
			return nil, errProfileParams
		}
		return ProfileSaveParams{Workspace: workspace, Scope: scope, ProfileID: id, ExpectedRevision: revision, Profile: profile}, nil
	}
	if len(o) != 0 {
		return nil, errProfileParams
	}
	p := ProfileArchiveParams{Workspace: workspace, Scope: scope, ProfileID: id, ExpectedRevision: revision}
	switch method {
	case ProfileArchive:
		return p, nil
	case ProfileDelete:
		return ProfileDeleteParams(p), nil
	}
	return nil, errProfileParams
}

func readProfile(ctx context.Context, host profilesReadHost, id string, params profileParams) (any, error) {
	if p, ok := params.(ProfilesListParams); ok {
		page, err := host.ProfilesList(ctx, p)
		if err != nil {
			return nil, profileError(err)
		}
		if !p.reply().matches(page) {
			return nil, CommandError("invalid_result")
		}
		return page.fit(id)
	}
	result, err := host.ProfileGet(ctx, params.(ProfileGetParams))
	if err == nil && !params.reply().matches(result) {
		return nil, CommandError("invalid_result")
	}
	return result, profileError(err)
}

// Once registered, a write belongs to the server even after the socket closes.
func writeProfile(host profilesManageHost, params profileParams) (ProfileWriteResult, error) {
	want := params.reply()
	ctx := context.Background()
	var result ProfileWriteResult
	var err error
	switch p := params.(type) {
	case ProfileSaveParams:
		result, err = host.ProfileSave(ctx, p)
	case ProfileArchiveParams:
		result, err = host.ProfileArchive(ctx, p)
	case ProfileDeleteParams:
		result, err = host.ProfileDelete(ctx, p)
	}
	if err == nil && !want.matches(result) {
		return ProfileWriteResult{}, CommandError("invalid_result")
	}
	return result, profileError(err)
}

// Retain only stable codes, never paths, prompts or DetailedError diagnostics.
func profileError(err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	var selection driver.SelectionError
	switch {
	case errors.As(err, &code):
		return profileCode(code)
	case errors.As(err, &selection):
		return profileCode(CommandError(selection))
	case errors.Is(err, agentprofile.ErrNotFound):
		return CommandError("not_found")
	}
	return CommandError("command_failed")
}

func profileCode(code CommandError) CommandError {
	switch code {
	case errInvalidWorkspace, "not_found", "storage_error", "core_closing", "profile_invalid", "profile_conflict",
		"profile_unsafe", "profile_io_error", "binding_mismatch", "permission_escalation", "rules_error":
		return code
	}
	return CommandError("command_failed")
}

// SafeProfileError strips peer diagnostics and unrecognized error codes.
func SafeProfileError(e Error) Error {
	switch e.Code {
	case "protocol_error", "unsupported_command", "instance_changed", "request_id_conflict",
		"idempotency_full", "receipt_too_large", "invalid_result", "run_unresolved":
	default:
		e.Code = string(profileCode(CommandError(e.Code)))
	}
	return Error{RequestID: e.RequestID, Code: e.Code}
}
