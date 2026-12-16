package agentprofile

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/injectscan"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
)

var (
	ErrInvalid         = errors.New("profile: invalid declaration")
	ErrModelCandidates = errors.New("profile: model candidates not permitted")
)

// Checks are supplied by the host. Project files require Withhold. Only
// explicit binding saves require CheckInstance against saved declarations.
// Explicit Native effort also requires a compatible saved protocol.
type Checks struct {
	Observe           injectscan.Observer
	Withhold          func(text string) bool
	CheckInstance     func(driverID, instanceID string) error
	CheckNativeEffort func(instanceID string) error
}

type Store struct {
	files      templatestore.Store
	globalOnly bool
	checks     Checks

	NoModelCandidates bool // Restricts both sides of a save, never archive or delete.
}

// NewStore takes canonical roots and the key of a verified workspace. With
// both workspace arguments omitted, only physical global access is possible.
func NewStore(config, workspace, workspaceKey string, writable bool, checks Checks) (Store, error) {
	files, err := templatestore.New(config, workspace, workspaceKey, writable)
	if err != nil {
		return Store{}, err
	}
	return Store{files: files, globalOnly: workspace == "", checks: checks}, nil
}

var configReference = regexp.MustCompile(`\{(?:env|file):[^}]+\}`)

func (s Store) validate(scope driver.Scope, p ProfileV1) error {
	if err := providerconfig.ValidateProfilePrompt(p.InitialPrompt, s.checks.Observe); err != nil {
		// Parser diagnostics can include names from the prompt.
		if errors.Is(err, injectscan.ErrRejected) {
			return errors.Join(driver.RulesError, injectscan.ErrRejected)
		}
		return driver.RulesError
	}
	if scope == driver.ProjectScope && !s.shareable(p) {
		return ErrInvalid
	}
	return nil
}

func (s Store) shareable(p ProfileV1) bool {
	private := func(text string) bool {
		return configReference.MatchString(text) || s.checks.Withhold(text)
	}
	if templatestore.PrivateName(p.ProfileID, s.checks.Withhold) || templatestore.PrivateName(p.Role, s.checks.Withhold) ||
		private(p.DisplayName) || private(p.InitialPrompt) || p.WorkflowPreset != "" && private(p.WorkflowPreset) {
		return false
	}
	for _, b := range p.Bindings() {
		if private(b.Driver) || private(b.Model) || b.Effort != "" && private(b.Effort) {
			return false
		}
	}
	return true
}

func (s Store) decode(scope driver.Scope, id string, raw []byte) (ProfileV1, error) {
	p, err := Decode(raw)
	if err != nil || p.ProfileID != id {
		return ProfileV1{}, ErrInvalid
	}
	if err := s.validate(scope, p); err != nil {
		return ProfileV1{}, err
	}
	return p, nil
}

func (s Store) read(scope driver.Scope, id string) (*ProfileV1, error) {
	raw, exists, err := s.files.Read(scope, id)
	if err != nil || !exists {
		return nil, err
	}
	p, err := s.decode(scope, id, raw)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s Store) hostLayers(id string) (Layers, error) {
	return s.layersThrough(id, driver.WorkspaceScope)
}

func (s Store) layersThrough(id string, ceiling driver.Scope) (l Layers, err error) {
	l.Global, err = s.read(driver.GlobalScope, id)
	if err == nil && !s.globalOnly && ceiling != driver.GlobalScope {
		l.Workspace, err = s.read(driver.WorkspaceScope, id)
	}
	if err == nil && !s.globalOnly && ceiling == driver.ProjectScope {
		l.Project, err = s.read(driver.ProjectScope, id)
	}
	return l, err
}

// Resolve is for execution. A physical lookup never proves that a pinned
// reference is still the active definition in the execution workspace.
func (s Store) Resolve(ref driver.ProfileRef) (ProfileV1, error) {
	return s.ResolveThrough(driver.ProjectScope, ref)
}

// ResolveThrough checks a reference when saving a template. Only profiles
// visible at the template's own scope or below can satisfy its dependency.
func (s Store) ResolveThrough(ceiling driver.Scope, ref driver.ProfileRef) (ProfileV1, error) {
	if !ceiling.Valid() || s.globalOnly && ceiling != driver.GlobalScope || !ref.Valid() {
		return ProfileV1{}, driver.InvalidSelection
	}
	l, err := s.layersThrough(ref.ProfileID, ceiling)
	if err != nil {
		return ProfileV1{}, err
	}
	p, _, err := l.Resolve(ref.ProfileID, &ref)
	return p, err
}

type Summary struct {
	ProfileID      string
	DisplayName    string
	Kind           Kind
	Scope          driver.Scope
	Revision       string
	State          State
	Shadows        []driver.Scope
	ShadowedBy     driver.Scope
	WorkflowPreset string
}

func (l Layers) physical(scope driver.Scope) *ProfileV1 {
	switch scope {
	case driver.GlobalScope:
		return l.Global
	case driver.WorkspaceScope:
		return l.Workspace
	case driver.ProjectScope:
		return l.Project
	}
	return nil
}

// Get returns the effective template for an empty scope. Physical queries
// include archived templates but still validate the complete override chain.
func (s Store) Get(scope driver.Scope, id string) (ProfileV1, Summary, error) {
	if scope != "" && !scope.Valid() || s.globalOnly && scope != driver.GlobalScope {
		return ProfileV1{}, Summary{}, driver.InvalidSelection
	}
	l, err := s.layersThrough(id, driver.ProjectScope)
	if err != nil {
		return ProfileV1{}, Summary{}, err
	}
	p, winner, err := l.Resolve(id, nil)
	if err != nil && (scope == "" || !errors.Is(err, ErrNotFound)) {
		return ProfileV1{}, Summary{}, err
	}
	ref := winner
	if scope != "" && scope != winner.Scope {
		target := l.physical(scope)
		if target == nil {
			return ProfileV1{}, Summary{}, ErrNotFound
		}
		p = *target
		ref, err = p.Ref(scope)
		if err != nil {
			return ProfileV1{}, Summary{}, ErrInvalid
		}
	}
	row := Summary{ProfileID: id, DisplayName: p.DisplayName, Kind: p.Kind, Scope: ref.Scope,
		Revision: ref.Revision, State: p.State, WorkflowPreset: p.WorkflowPreset}
	if ref.Scope == winner.Scope {
		for _, lower := range []driver.Scope{driver.GlobalScope, driver.WorkspaceScope} {
			if lower == winner.Scope {
				break
			}
			if other := l.physical(lower); other != nil && other.State == Active {
				row.Shadows = append(row.Shadows, lower)
			}
		}
	} else if p.State == Active {
		row.ShadowedBy = winner.Scope
	}
	return p, row, nil
}

func (s Store) ids(scope driver.Scope) ([]string, error) {
	if scope != "" {
		return s.files.List(scope)
	}
	if s.globalOnly {
		return nil, driver.InvalidSelection
	}
	return s.layerIDs(driver.GlobalScope, driver.WorkspaceScope, driver.ProjectScope)
}

// HostIDs lists possible host definitions without enumerating project files.
// Each ID still requires Get("", id) to check all layers, including overrides.
func (s Store) HostIDs() ([]string, error) {
	return s.layerIDs(driver.GlobalScope, driver.WorkspaceScope)
}

func (s Store) layerIDs(scopes ...driver.Scope) ([]string, error) {
	var ids []string
	for _, layer := range scopes {
		part, err := s.files.List(layer)
		if err != nil {
			return nil, err
		}
		ids = append(ids, part...)
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

// List retains only IDs and one page of metadata. The cursor is exclusive;
// look past archived-only IDs to decide whether another visible row exists.
func (s Store) List(ctx context.Context, scope driver.Scope, afterID string, limit int) ([]Summary, bool, error) {
	if limit < 1 || afterID != "" && !driver.ValidProfileID(afterID) {
		return nil, false, driver.InvalidSelection
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	ids, err := s.ids(scope)
	if err != nil {
		return nil, false, err
	}
	rows := make([]Summary, 0, min(limit, len(ids)))
	for _, id := range ids {
		if id <= afterID {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		_, row, err := s.Get(scope, id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if len(rows) == limit {
			return rows, true, nil
		}
		rows = append(rows, row)
	}
	return rows, false, nil
}
