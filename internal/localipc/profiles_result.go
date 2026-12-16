package localipc

import (
	"cmp"
	"encoding/json"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type ProfilesListResult struct {
	Profiles    []ProfileSummary `json:"profiles"`
	Truncated   bool             `json:"truncated"`
	NextAfterID string           `json:"next_after_id,omitempty"`
}

// The effective row lists the active lower scopes it shadows, low to high.
// A hidden physical row names the winner instead. Archived rows participate
// in neither relation and are only returned by physical-scope queries.
type ProfileSummary struct {
	ProfileID      string             `json:"profile_id"`
	DisplayName    string             `json:"display_name"`
	Kind           agentprofile.Kind  `json:"kind,omitempty"`
	Scope          driver.Scope       `json:"scope"`
	Revision       string             `json:"revision"`
	State          agentprofile.State `json:"state"`
	Shadows        []driver.Scope     `json:"shadows,omitempty"`
	ShadowedBy     driver.Scope       `json:"shadowed_by,omitempty"`
	WorkflowPreset string             `json:"workflow_preset,omitempty"`
}

type ProfileGetResult struct {
	Scope    driver.Scope           `json:"scope"`
	Revision string                 `json:"revision"`
	Profile  agentprofile.ProfileV1 `json:"profile"`
}

type ProfileWriteResult struct {
	ProfileWrite ProfileWriteReceipt `json:"profile_write"`
}

type ProfileWriteReceipt struct {
	Scope     driver.Scope       `json:"scope"`
	ProfileID string             `json:"profile_id"`
	Revision  string             `json:"revision"`
	State     agentprofile.State `json:"state,omitempty"`
}

var errProfileResult = errors.New("localipc: invalid profile result")

func (v ProfilesListResult) MarshalJSON() ([]byte, error) {
	if v.Profiles == nil {
		v.Profiles = []ProfileSummary{}
	}
	type page ProfilesListResult
	return json.Marshal(page(v))
}

func (s *ProfileSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var item ProfileSummary
	if err != nil || o.decode(map[string]any{
		"profile_id": (*unicodeText)(&item.ProfileID), "display_name": (*unicodeText)(&item.DisplayName),
		"scope": &item.Scope, "revision": &item.Revision, "state": &item.State,
	}, map[string]any{
		"kind": &item.Kind, "shadows": &item.Shadows, "shadowed_by": &item.ShadowedBy, "workflow_preset": &item.WorkflowPreset,
	}) != nil ||
		o["kind"] != nil && item.Kind != agentprofile.Star && item.Kind != agentprofile.Planet ||
		o["workflow_preset"] != nil && !agentprofile.ValidWorkflowPreset(item.WorkflowPreset) ||
		o["shadows"] != nil && len(item.Shadows) == 0 || o["shadowed_by"] != nil && item.ShadowedBy == "" {
		return errProfileResult
	}
	*s = item
	return nil
}

func (v ProfilesListResult) validate() error {
	var last string
	for _, item := range v.Profiles {
		if err := checkFrameStrings(item.DisplayName); err != nil {
			return err
		}
		if item.ProfileID <= last || !driver.ValidProfileID(item.ProfileID) || !driver.ValidProfileRevision(item.Revision) ||
			!item.Scope.Valid() || strings.TrimSpace(item.DisplayName) == "" || !item.validLayers() ||
			item.WorkflowPreset != "" && !agentprofile.ValidWorkflowPreset(item.WorkflowPreset) {
			return errProfileResult
		}
		last = item.ProfileID
	}
	if checkIndexPage(len(v.Profiles), v.Truncated, last, v.NextAfterID) != nil {
		return errProfileResult
	}
	return nil
}

func (s ProfileSummary) validLayers() bool {
	if s.State == agentprofile.Archived {
		return len(s.Shadows) == 0 && s.ShadowedBy == ""
	}
	if s.State != agentprofile.Active {
		return false
	}
	rank := map[driver.Scope]int{driver.GlobalScope: 1, driver.WorkspaceScope: 2, driver.ProjectScope: 3}
	if s.ShadowedBy != "" {
		return len(s.Shadows) == 0 && rank[s.ShadowedBy] > rank[s.Scope]
	}
	last := 0
	for _, lower := range s.Shadows {
		if rank[lower] <= last || rank[lower] >= rank[s.Scope] {
			return false
		}
		last = rank[lower]
	}
	return true
}

func decodeProfileResult(o object, frameBytes int) (any, error) {
	if frameBytes > MaxPayloadBytes || o["profile_write"] != nil && frameBytes > maxReceiptBytes {
		return nil, ErrFrameSize
	}
	if o["profiles"] != nil {
		var v ProfilesListResult
		if o.decode(map[string]any{"profiles": &v.Profiles, "truncated": &v.Truncated},
			map[string]any{"next_after_id": (*unicodeText)(&v.NextAfterID)}) != nil || (o["next_after_id"] != nil) != v.Truncated {
			return nil, errProfileResult
		}
		return v, v.validate()
	}
	if o["profile"] != nil {
		var v ProfileGetResult
		if o.decode(map[string]any{"scope": &v.Scope, "revision": &v.Revision, "profile": &v.Profile}, nil) != nil {
			return nil, errProfileResult
		}
		ref, err := v.Profile.Ref(v.Scope)
		if err != nil || ref.Revision != v.Revision {
			return nil, errProfileResult
		}
		return v, nil
	}
	var r ProfileWriteReceipt
	fields, err := parseObject(o["profile_write"])
	if len(o) != 1 || err != nil || fields.decode(map[string]any{
		"scope": &r.Scope, "profile_id": (*unicodeText)(&r.ProfileID), "revision": &r.Revision,
	}, map[string]any{"state": &r.State}) != nil || !r.Scope.Valid() || !driver.ValidProfileID(r.ProfileID) {
		return nil, errProfileResult
	}
	if r.Revision == ProfileAbsent {
		if fields["state"] != nil {
			return nil, errProfileResult
		}
	} else if !driver.ValidProfileRevision(r.Revision) || r.State != agentprofile.Active && r.State != agentprofile.Archived {
		return nil, errProfileResult
	}
	return ProfileWriteResult{ProfileWrite: r}, nil
}

// Display names can fill a frame before the item limit. Measure the real
// envelope and cursor, keeping the largest prefix that makes progress.
func (v ProfilesListResult) fit(id string) (ProfilesListResult, error) {
	if _, err := EncodeFrame(Result{RequestID: id, Value: v}); err == nil {
		return v, nil
	} else if !errors.Is(err, ErrFrameSize) {
		return ProfilesListResult{}, CommandError("invalid_result")
	}
	var best ProfilesListResult
	for lo, hi := 1, len(v.Profiles)-1; lo <= hi; {
		n := (lo + hi) / 2
		page := ProfilesListResult{Profiles: v.Profiles[:n], Truncated: true, NextAfterID: v.Profiles[n-1].ProfileID}
		if _, err := EncodeFrame(Result{RequestID: id, Value: page}); err == nil {
			best, lo = page, n+1
		} else {
			hi = n - 1
		}
	}
	if len(best.Profiles) == 0 {
		return ProfilesListResult{}, CommandError("receipt_too_large")
	}
	return best, nil
}

// Both ends bind the reply to the requested window or target. Keep only
// identifiers and the expected outcome, never the save body or workspace.
type profileParams interface {
	reply() profileReply
}

type profileReply struct {
	method    string
	scope     driver.Scope
	afterID   string
	limit     int
	profileID string
	revision  string
	state     agentprofile.State
}

func (p ProfilesListParams) reply() profileReply {
	return profileReply{method: ProfilesList, scope: p.Scope, afterID: p.AfterID, limit: cmp.Or(p.Limit, ProfilesListLimit)}
}

func (p ProfileGetParams) reply() profileReply {
	return profileReply{method: ProfileGet, scope: p.Scope, profileID: p.ProfileID}
}

func (p ProfileSaveParams) reply() profileReply {
	// Only reached after the complete request passed the strict wire codec.
	ref, _ := p.Profile.Ref(p.Scope)
	return profileReply{method: ProfileSave, scope: p.Scope, profileID: p.ProfileID, revision: ref.Revision, state: p.Profile.State}
}

func (p ProfileArchiveParams) reply() profileReply {
	return profileReply{method: ProfileArchive, scope: p.Scope, profileID: p.ProfileID, state: agentprofile.Archived}
}

func (p ProfileDeleteParams) reply() profileReply {
	return profileReply{method: ProfileDelete, scope: p.Scope, profileID: p.ProfileID, revision: ProfileAbsent}
}

func (want profileReply) matches(value any) bool {
	switch v := value.(type) {
	case ProfilesListResult:
		if want.method != ProfilesList || len(v.Profiles) > want.limit {
			return false
		}
		for _, row := range v.Profiles {
			if row.ProfileID <= want.afterID || want.scope != "" && row.Scope != want.scope ||
				want.scope == "" && (row.State != agentprofile.Active || row.ShadowedBy != "") {
				return false
			}
		}
		return true
	case ProfileGetResult:
		return want.method == ProfileGet && v.Profile.ProfileID == want.profileID &&
			(want.scope == v.Scope || want.scope == "" && v.Profile.State == agentprofile.Active)
	case ProfileWriteResult:
		r := v.ProfileWrite
		return profileCapability(want.method) == AgentProfilesManage && r.Scope == want.scope && r.ProfileID == want.profileID &&
			r.State == want.state && (want.method == ProfileArchive || r.Revision == want.revision)
	}
	return false
}
