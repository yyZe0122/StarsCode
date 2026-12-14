package workflow

import (
	"reflect"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// ExecutionGraph is the public part of the frozen snapshot. Profiles are
// deduplicated in first-use order over the canonical node list.
type ExecutionGraph struct {
	Nodes       []Node             `json:"nodes"`
	Profiles    []ExecutionProfile `json:"profiles"`
	Edges       []Edge             `json:"edges"`
	TerminalIDs []string           `json:"terminal_ids"`
	Limits      Limits             `json:"limits"`
}

type ExecutionProfile struct {
	Ref               driver.ProfileRef     `json:"ref"`
	Kind              Kind                  `json:"kind"`
	Role              string                `json:"role"`
	Mode              driver.Mode           `json:"mode"`
	PermissionCeiling driver.Permission     `json:"permission_ceiling"`
	Worktree          agentprofile.Worktree `json:"worktree"`
	DefaultSlot       bool                  `json:"default_slot"`
}

// MediaRequirements describes only the media a model must consume or
// generate. The host supplies seed outputs and forwards existing video.
type MediaRequirements struct {
	Input  string
	Output string
}

func (n Node) MediaRequirements() (MediaRequirements, error) {
	var need MediaRequirements
	if n.Kind == HumanGate {
		return need, nil
	}
	for _, port := range n.Inputs {
		if port.Modality == agentprofile.Text {
			continue
		}
		if need.Input != "" {
			return MediaRequirements{}, driver.ModalityUnsupported
		}
		need.Input = port.Modality
	}
	var output string
	for _, port := range n.Outputs {
		if port.Modality == agentprofile.Text {
			continue
		}
		if output != "" {
			return MediaRequirements{}, driver.ModalityUnsupported
		}
		output = port.Modality
	}
	if n.Kind == Planet {
		switch output {
		case agentprofile.Image:
			need.Output = output
		case agentprofile.Video:
			if need.Input != agentprofile.Video {
				return MediaRequirements{}, driver.ModalityUnsupported
			}
		}
	}
	return need, nil
}

func NewExecutionGraph(w WorkflowV1, profiles map[driver.ProfileRef]agentprofile.ProfileV1) (ExecutionGraph, error) {
	if err := w.Validate(); err != nil {
		return ExecutionGraph{}, err
	}
	if w.State != Active {
		return ExecutionGraph{}, ErrConflict
	}
	if err := w.normalize(); err != nil {
		return ExecutionGraph{}, err
	}
	g := ExecutionGraph{Nodes: w.Nodes, Edges: w.Edges, TerminalIDs: w.TerminalIDs, Limits: w.Limits}
	seen := make(map[driver.ProfileRef]bool)
	for i := range g.Nodes {
		n := &g.Nodes[i]
		n.Layout = nil
		if n.Kind == HumanGate {
			continue
		}
		key := *n.ProfileRef
		p, ok := profiles[key]
		if !ok {
			return ExecutionGraph{}, driver.ProfileConflict
		}
		if !seen[key] {
			if ref, err := p.Ref(key.Scope); err != nil || ref != key || p.State != Active {
				return ExecutionGraph{}, driver.ProfileConflict
			}
			seen[key] = true
			g.Profiles = append(g.Profiles, ExecutionProfile{
				Ref: key, Kind: p.Kind, Role: p.Role, Mode: p.Mode, PermissionCeiling: p.Permissions(),
				Worktree: p.Worktree, DefaultSlot: p.Binding.Slot == agentprofile.DefaultSlot,
			})
		}
		if err := n.ValidateProfile(p); err != nil {
			return ExecutionGraph{}, err
		}
	}
	if len(seen) != len(profiles) {
		return ExecutionGraph{}, driver.ProfileConflict
	}
	return g.checkedCopy()
}

func (g ExecutionGraph) Validate() error {
	_, err := g.checkedCopy()
	return err
}

// Reuse the template validator without carrying the template's name, layout
// or any profile text into the ledger. Defaults must already be resolved.
func (g ExecutionGraph) checkedCopy() (ExecutionGraph, error) {
	w := WorkflowV1{SchemaVersion: 1, WorkflowID: "w", DisplayName: "w", State: Active,
		Nodes: g.Nodes, Edges: g.Edges, TerminalIDs: g.TerminalIDs, Limits: g.Limits}
	if err := w.normalize(); err != nil {
		return ExecutionGraph{}, err
	}
	if !reflect.DeepEqual(w.Nodes, g.Nodes) || !slices.Equal(w.Edges, g.Edges) || !slices.Equal(w.TerminalIDs, g.TerminalIDs) {
		return ExecutionGraph{}, invalid("execution_graph", "expected canonical nodes, edges and terminals")
	}
	if err := w.Validate(); err != nil {
		return ExecutionGraph{}, err
	}
	if err := g.validateProfiles(); err != nil {
		return ExecutionGraph{}, err
	}
	// normalize copied the slices. Detach the remaining optional fields from
	// the caller before sharing this graph between immutable projections.
	for i := range w.Nodes {
		n := &w.Nodes[i]
		if n.Required != nil {
			n.Required = new(*n.Required)
		}
		if n.MaxRetries != nil {
			n.MaxRetries = new(*n.MaxRetries)
		}
		if n.ProfileRef != nil {
			n.ProfileRef = new(*n.ProfileRef)
		}
	}
	return ExecutionGraph{w.Nodes, slices.Clone(g.Profiles), w.Edges, w.TerminalIDs, w.Limits}, nil
}

func (g ExecutionGraph) validateProfiles() error {
	seen := make(map[driver.ProfileRef]ExecutionProfile)
	for _, n := range g.Nodes {
		if n.Layout != nil {
			return n.invalid("layout", "unexpected layout in execution graph")
		}
		if _, err := n.MediaRequirements(); err != nil {
			return err
		}
		if n.Kind == HumanGate {
			continue
		}
		key := *n.ProfileRef
		if _, ok := seen[key]; !ok {
			if len(seen) >= len(g.Profiles) {
				return n.invalid("profile_ref", "missing execution profile")
			}
			p := g.Profiles[len(seen)]
			if p.Ref != key || !driver.ValidRole(p.Role) || !p.Mode.Valid() || p.PermissionCeiling&^driver.AllEffects != 0 ||
				p.Worktree != agentprofile.Inherit && !(n.Kind == Planet && p.Worktree == agentprofile.Isolated) {
				return n.invalid("profile_ref", "invalid execution profile")
			}
			seen[key] = p
		}
		if seen[key].Kind != n.Kind {
			return n.invalid("profile_ref", "wrong execution profile kind")
		}
		if n.Model != "" && !seen[key].DefaultSlot {
			return n.invalid("model", "invalid value")
		}
	}
	if len(g.Profiles) != len(seen) {
		return invalid("profiles", "unexpected execution profile")
	}
	return nil
}

func (g ExecutionGraph) StarID() string {
	for _, n := range g.Nodes {
		if n.Kind == Star {
			return n.NodeID
		}
	}
	return ""
}

func (g ExecutionGraph) Node(id string) (Node, bool) {
	i, found := slices.BinarySearchFunc(g.Nodes, id, func(n Node, id string) int { return strings.Compare(n.NodeID, id) })
	if !found {
		return Node{}, false
	}
	return g.Nodes[i], true
}

func (g ExecutionGraph) Profile(id string) ExecutionProfile {
	n, ok := g.Node(id)
	if ok && n.ProfileRef != nil {
		for _, p := range g.Profiles {
			if p.Ref == *n.ProfileRef {
				return p
			}
		}
	}
	return ExecutionProfile{}
}

func (g *ExecutionGraph) UnmarshalJSON(raw []byte) error {
	var next ExecutionGraph
	if err := decodeFields(raw, map[string]any{
		"nodes": &next.Nodes, "profiles": &next.Profiles, "edges": &next.Edges,
		"terminal_ids": &next.TerminalIDs, "limits": &next.Limits,
	}); err != nil {
		return err
	}
	checked, err := next.checkedCopy()
	if err != nil {
		return err
	}
	*g = checked
	return nil
}

func (p *ExecutionProfile) UnmarshalJSON(raw []byte) error {
	return decodeFields(raw, map[string]any{
		"ref": &p.Ref, "kind": &p.Kind, "role": &p.Role, "mode": &p.Mode,
		"permission_ceiling": &p.PermissionCeiling, "worktree": &p.Worktree, "default_slot": &p.DefaultSlot,
	})
}
