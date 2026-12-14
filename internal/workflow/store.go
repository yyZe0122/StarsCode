package workflow

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
)

var (
	ErrNotFound = errors.New("workflow: no matching definition")
	ErrConflict = errors.New("workflow_conflict")
)

type Store struct {
	files      templatestore.Store
	profiles   agentprofile.Store
	globalOnly bool
	withhold   func(string) bool
}

// NewStore uses the same verified workspace and privacy checks for the graph
// and its dependencies. No workspace means physical global access only.
func NewStore(config, workspace, workspaceKey string, writable bool, checks agentprofile.Checks) (Store, error) {
	files, err := templatestore.NewWorkflows(config, workspace, workspaceKey, writable)
	if err != nil {
		return Store{}, err
	}
	profiles, err := agentprofile.NewStore(config, workspace, workspaceKey, false, checks)
	if err != nil {
		return Store{}, err
	}
	return Store{files: files, profiles: profiles, globalOnly: workspace == "", withhold: checks.Withhold}, nil
}

type Summary struct {
	WorkflowID  string
	DisplayName string
	Scope       driver.Scope
	Revision    string
	State       State
	Shadows     []driver.Scope
	ShadowedBy  driver.Scope
	Diagnostic  *ValidationError
}

// Only the display name is free text. Check identifiers too, including dangling
// references in a checked-in graph that may be returned for repair.
var privateName = regexp.MustCompile(`(?i)\{(?:env|file):|\\|[a-z]:/|(?:^|[\s=:"'(])(?:[.~]{0,2}/\S|--?[a-z0-9])`)

func (s Store) shareable(w WorkflowV1) bool {
	if s.withhold == nil || privateName.MatchString(w.DisplayName) || s.withhold(w.DisplayName) || s.withhold(w.WorkflowID) {
		return false
	}
	for _, n := range w.Nodes {
		if s.withhold(n.NodeID) || n.Model != "" && s.withhold(n.Model) ||
			n.ProfileRef != nil && (s.withhold(n.ProfileRef.ProfileID) || s.withhold(n.ProfileRef.Revision)) {
			return false
		}
		for _, ports := range [][]Port{n.Inputs, n.Outputs} {
			for _, p := range ports {
				if s.withhold(p.PortID) || s.withhold(p.TypeID) {
					return false
				}
			}
		}
	}
	for _, e := range w.Edges {
		if s.withhold(e.EdgeID) || s.withhold(e.From) || s.withhold(e.To) || s.withhold(e.OutputPort) || s.withhold(e.InputPort) {
			return false
		}
	}
	return !slices.ContainsFunc(w.TerminalIDs, s.withhold)
}

func (s Store) decode(scope driver.Scope, id string, raw []byte) (WorkflowV1, error) {
	w, err := Decode(raw)
	if err != nil || w.WorkflowID != id || scope == driver.ProjectScope && !s.shareable(w) {
		return WorkflowV1{}, ErrInvalid
	}
	return w, nil
}

// The shared physical lock and publication primitives use the profile
// conflict code. A collision here always concerns the workflow itself.
func storageError(err error) error {
	if errors.Is(err, driver.ProfileConflict) {
		return ErrConflict
	}
	return err
}

func (s Store) read(scope driver.Scope, id string) (WorkflowV1, error) {
	raw, exists, err := s.files.Read(scope, id)
	if err != nil || !exists {
		return WorkflowV1{}, storageError(err)
	}
	return s.decode(scope, id, raw)
}

var scopes = []driver.Scope{driver.GlobalScope, driver.WorkspaceScope, driver.ProjectScope}

type layers map[driver.Scope]WorkflowV1

func (s Store) load(id string, through driver.Scope) (layers, error) {
	l := make(layers)
	var firstErr error
	for _, scope := range scopes {
		w, err := s.read(scope, id)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		l[scope] = w
		if s.globalOnly || scope == through {
			break
		}
	}
	return l, firstErr
}

func (l layers) validate(scope driver.Scope, w WorkflowV1) error {
	if err := w.Validate(); err != nil {
		return err
	}
	if scope == driver.ProjectScope && w.State == Active {
		for _, lower := range []driver.Scope{driver.WorkspaceScope, driver.GlobalScope} {
			if host := l[lower]; host.State == Active {
				return CheckOverride(host, w)
			}
		}
	}
	return nil
}

func (s Store) validateProfiles(ceiling driver.Scope, w WorkflowV1) error {
	for _, n := range w.Nodes {
		if n.Kind == HumanGate {
			continue
		}
		p, err := s.profiles.ResolveThrough(ceiling, *n.ProfileRef)
		if err != nil {
			return n.invalid("profile_ref", "profile_conflict")
		}
		if err := n.ValidateProfile(p); err != nil {
			return err
		}
	}
	return nil
}

// Resolve checks the exact active graph and its override. Profile conflicts
// are reported per node by ResolveNode so other nodes can still be inspected.
func (s Store) Resolve(ref Ref) (WorkflowV1, error) {
	if s.globalOnly || !ref.Valid() {
		return WorkflowV1{}, driver.InvalidSelection
	}
	w, _, err := s.lookup("", ref.WorkflowID, &ref)
	return w, err
}

func (s Store) ResolveNode(n Node) (agentprofile.ProfileV1, error) {
	if s.globalOnly || n.ProfileRef == nil || n.Kind == HumanGate {
		return agentprofile.ProfileV1{}, driver.InvalidSelection
	}
	p, err := s.profiles.Resolve(*n.ProfileRef)
	if err != nil {
		return agentprofile.ProfileV1{}, driver.ProfileConflict
	}
	if err := n.ValidateProfile(p); err != nil {
		return agentprofile.ProfileV1{}, err
	}
	return p, nil
}

// Get with a physical scope returns even an archived or semantically invalid
// declaration for repair. Unsafe files never cross this boundary.
func (s Store) Get(scope driver.Scope, id string) (WorkflowV1, Summary, error) {
	if scope != "" && !scope.Valid() || s.globalOnly && scope != driver.GlobalScope {
		return WorkflowV1{}, Summary{}, driver.InvalidSelection
	}
	return s.lookup(scope, id, nil)
}

func (s Store) lookup(scope driver.Scope, id string, expected *Ref) (WorkflowV1, Summary, error) {
	l, layerErr := s.load(id, driver.ProjectScope)
	if layerErr != nil && (scope == "" || l[scope].WorkflowID == "") {
		return WorkflowV1{}, Summary{}, layerErr
	}
	var winner driver.Scope
	var active []driver.Scope
	for _, layer := range scopes {
		if l[layer].State == Active {
			winner = layer
			active = append(active, layer)
		}
	}
	target := scope
	if target == "" {
		target = winner
	}
	w := l[target]
	if expected != nil && target != expected.Scope {
		return WorkflowV1{}, Summary{}, ErrConflict
	}
	if w.WorkflowID == "" {
		return WorkflowV1{}, Summary{}, ErrNotFound
	}
	ref, err := w.Ref(target)
	if err != nil {
		return WorkflowV1{}, Summary{}, err
	}
	if expected != nil && ref != *expected {
		return WorkflowV1{}, Summary{}, ErrConflict
	}
	row := Summary{WorkflowID: id, DisplayName: w.DisplayName, Scope: target, Revision: ref.Revision, State: w.State}
	// A broken sibling cannot hide a safe physical repair target. Avoid
	// claiming a winner when the complete chain could not be inspected.
	if layerErr == nil {
		if target == winner {
			row.Shadows = active[:len(active)-1]
		} else if w.State == Active {
			row.ShadowedBy = winner
		}
	}
	err = l.validate(target, w)
	if err != nil && scope == "" {
		return WorkflowV1{}, Summary{}, err
	}
	if err == nil && expected == nil {
		ceiling := scope
		if ceiling == "" {
			ceiling = driver.ProjectScope
		}
		err = s.validateProfiles(ceiling, w)
	}
	if err != nil && !errors.As(err, &row.Diagnostic) {
		return WorkflowV1{}, Summary{}, err
	}
	if err == nil && layerErr != nil {
		row.Diagnostic = invalid("workflow", "invalid value")
	}
	return w, row, nil
}

// List uses an exclusive ID cursor. Only visible rows count toward the page.
func (s Store) List(ctx context.Context, scope driver.Scope, afterID string, limit int) ([]Summary, bool, error) {
	if limit < 1 || afterID != "" && !driver.ValidProfileID(afterID) || scope == "" && s.globalOnly {
		return nil, false, driver.InvalidSelection
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	selected := scopes
	if scope != "" {
		selected = []driver.Scope{scope}
	}
	var ids []string
	for _, layer := range selected {
		part, err := s.files.List(layer)
		if err != nil {
			return nil, false, storageError(err)
		}
		ids = append(ids, part...)
	}
	slices.Sort(ids)
	rows := make([]Summary, 0, min(limit, len(ids)))
	for _, id := range slices.Compact(ids) {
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
