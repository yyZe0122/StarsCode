package core

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// The zero record means no profile. Together with the admitted selection this
// value pins the node's policy without retaining a template or its prompt.
type profileRecord struct {
	Ref               driver.ProfileRef     `json:"ref"`
	Kind              agentprofile.Kind     `json:"kind"`
	Role              string                `json:"role"`
	Mode              driver.Mode           `json:"mode"`
	PermissionCeiling driver.Permission     `json:"permission_ceiling"`
	Worktree          agentprofile.Worktree `json:"worktree"`
}

// recordProfile takes a verified reference and its resolved or frozen template.
// A resume can compare the result directly with the first admission.
func recordProfile(ref driver.ProfileRef, p agentprofile.ProfileV1) profileRecord {
	return profileRecord{
		Ref: ref, Kind: p.Kind, Role: p.Role, Mode: p.Mode,
		PermissionCeiling: p.Permissions(), Worktree: p.Worktree,
	}
}

func (p *profileRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"ref": &p.Ref, "kind": &p.Kind, "role": &p.Role, "mode": &p.Mode,
		"permission_ceiling": &p.PermissionCeiling, "worktree": &p.Worktree,
	}, nil)
}

// The requested mode is frozen. Admit can still force plan for explore or
// when the intersection of the ancestor and node ceilings is read-only.
func (p profileRecord) checkSelection(next, first driver.Selection, ancestor driver.Permission) error {
	if !p.Ref.Valid() || p.Role != next.Role || p.Mode != next.RequestedMode || p.PermissionCeiling&^driver.AllEffects != 0 {
		return errors.New("invalid committed profile reference, role, mode or permission ceiling")
	}
	limit := ancestor & p.PermissionCeiling
	if first.Driver != "" {
		limit &= first.Permission
	}
	mode := p.Mode
	if p.Role == driver.RoleExplore || limit&driver.MutatingEffects == 0 {
		mode = driver.Plan
	}
	if next.Mode != mode || next.Permission&^limit != 0 {
		return errors.New("committed selection violates frozen profile constraints")
	}
	return nil
}
