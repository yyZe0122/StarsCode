package agentprofile

import (
	"errors"
	"fmt"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

var ErrNotFound = errors.New("profile: no active definition")

// Layers contains the host's definitions for one ID. Only an absent file
// may be represented by nil. An unreadable file must fail the lookup.
type Layers struct {
	Global    *ProfileV1
	Workspace *ProfileV1
	Project   *ProfileV1
}

// Resolve selects a complete active template. An execution reference pins the
// result of the lookup and never changes which layers participate.
func (l Layers) Resolve(id string, expected *driver.ProfileRef) (ProfileV1, driver.ProfileRef, error) {
	if !driver.ValidProfileID(id) || expected != nil && !expected.Valid() {
		return ProfileV1{}, driver.ProfileRef{}, driver.InvalidSelection
	}
	var selected ProfileV1
	var ref driver.ProfileRef
	for _, layer := range []struct {
		scope driver.Scope
		value *ProfileV1
	}{
		{driver.GlobalScope, l.Global},
		{driver.WorkspaceScope, l.Workspace},
		{driver.ProjectScope, l.Project},
	} {
		if layer.value == nil {
			continue
		}
		p, raw, err := layer.value.canonical()
		if err != nil {
			return ProfileV1{}, driver.ProfileRef{}, fmt.Errorf("%s: %w", layer.scope, err)
		}
		if p.ProfileID != id {
			return ProfileV1{}, driver.ProfileRef{}, fmt.Errorf("%s: profile_id does not match target", layer.scope)
		}
		if p.State == Archived {
			continue
		}
		if layer.scope == driver.ProjectScope && selected.State == Active {
			if err := checkOverride(selected, p); err != nil {
				return ProfileV1{}, driver.ProfileRef{}, err
			}
		}
		selected, ref = p, profileRef(layer.scope, id, raw)
	}
	if expected != nil && ref != *expected {
		return ProfileV1{}, driver.ProfileRef{}, driver.ProfileConflict
	}
	if selected.State != Active {
		return ProfileV1{}, driver.ProfileRef{}, ErrNotFound
	}
	return selected, ref, nil
}

func checkOverride(host, project ProfileV1) error {
	if project.Kind != host.Kind || project.Role != host.Role || project.Worktree != host.Worktree ||
		project.Binding != host.Binding || !slices.Equal(project.Fallbacks, host.Fallbacks) {
		return fmt.Errorf("project profile changes kind, role, binding or worktree: %w", driver.BindingMismatch)
	}
	if host.Mode == driver.Plan && project.Mode != driver.Plan || project.Permissions()&^host.Permissions() != 0 {
		return fmt.Errorf("project profile widens mode or permissions: %w", driver.PermissionEscalation)
	}
	return nil
}
