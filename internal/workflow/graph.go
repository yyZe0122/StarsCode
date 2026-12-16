// Package workflow describes versioned workflow templates and their static constraints.
package workflow

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type State = agentprofile.State
type Kind = agentprofile.Kind

const (
	MaxWorkflowBytes = 128 << 10

	Active   = agentprofile.Active
	Archived = agentprofile.Archived

	Star           = agentprofile.Star
	Planet         = agentprofile.Planet
	HumanGate Kind = "human_gate"

	Delegate         = "delegate"
	Precedes         = "precedes"
	Artifact         = "artifact"
	Rework           = "rework"
	ChangesRequested = "changes_requested"
)

type Ref struct {
	Scope      driver.Scope `json:"scope"`
	WorkflowID string       `json:"workflow_id"`
	Revision   string       `json:"revision"`
}

func (r Ref) Valid() bool {
	return r.Scope.Valid() && driver.ValidProfileID(r.WorkflowID) && driver.ValidProfileRevision(r.Revision)
}

// Field order is part of the revision. The host supplies scope and revision.
type WorkflowV1 struct {
	SchemaVersion  int      `json:"schema_version"`
	WorkflowID     string   `json:"workflow_id"`
	DisplayName    string   `json:"display_name"`
	State          State    `json:"state"`
	Nodes          []Node   `json:"nodes"`
	Edges          []Edge   `json:"edges"`
	TerminalIDs    []string `json:"terminal_ids"`
	Limits         Limits   `json:"limits"`
	WorkflowPreset string   `json:"workflow_preset,omitempty"`
}

type Node struct {
	NodeID     string             `json:"node_id"`
	Kind       Kind               `json:"kind"`
	ProfileRef *driver.ProfileRef `json:"profile_ref,omitempty"`
	Model      string             `json:"model,omitempty"`
	Required   *bool              `json:"required,omitempty"`
	MaxRetries *int               `json:"max_retries,omitempty"`
	Inputs     []Port             `json:"inputs,omitempty"`
	Outputs    []Port             `json:"outputs,omitempty"`
	Layout     *Layout            `json:"layout,omitempty"`
}

// ValidModel accepts a full reference, including nested model keys, but
// never a path or an expansion in a shareable graph or its execution view.
func ValidModel(ref string) bool {
	_, model, ok := driver.SplitModelRef(ref)
	return ok && !strings.ContainsAny(ref, "\\{}") && !strings.Contains(ref, ":/") &&
		!strings.HasPrefix(model, "/") && !strings.Contains("/"+ref+"/", "/../") &&
		strings.IndexFunc(ref, unicode.IsControl) < 0
}

type Port struct {
	PortID   string `json:"port_id"`
	TypeID   string `json:"type_id"`
	Modality string `json:"modality"`
}

type Layout struct {
	X int `json:"x"`
	Y int `json:"y"`
}

type Edge struct {
	EdgeID     string `json:"edge_id"`
	Kind       string `json:"kind"`
	From       string `json:"from"`
	To         string `json:"to"`
	OutputPort string `json:"output_port,omitempty"`
	InputPort  string `json:"input_port,omitempty"`
	On         string `json:"on,omitempty"`
	MaxReworks int    `json:"max_reworks,omitempty"`
}

type Limits struct {
	DefaultNodeRetries int `json:"default_node_retries"`
	MaxReworksPerEdge  int `json:"max_reworks_per_edge"`
	MaxTotalAttempts   int `json:"max_total_attempts"`
}

var ErrInvalid = errors.New("workflow_invalid")

// ValidationError never includes arbitrary values from an untrusted declaration.
type ValidationError struct {
	NodeID string `json:"node_id,omitempty"`
	EdgeID string `json:"edge_id,omitempty"`
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

func (e *ValidationError) Unwrap() error { return ErrInvalid }

func (e *ValidationError) Error() string {
	where := ""
	if e.NodeID != "" {
		where = "node " + e.NodeID + " "
	} else if e.EdgeID != "" {
		where = "edge " + e.EdgeID + " "
	}
	return ErrInvalid.Error() + ": " + where + e.Field + ": " + e.Reason
}

func invalid(field, reason string) *ValidationError {
	return &ValidationError{Field: field, Reason: reason}
}

func (n Node) invalid(field, reason string) *ValidationError {
	err := invalid(field, reason)
	if driver.ValidProfileID(n.NodeID) {
		err.NodeID = n.NodeID
	}
	return err
}

func (e Edge) invalid(field, reason string) *ValidationError {
	err := invalid(field, reason)
	if driver.ValidProfileID(e.EdgeID) {
		err.EdgeID = e.EdgeID
	}
	return err
}

// ValidateProfile checks a profile resolved by the host against this node's
// exact reference. Execution support for non-text modalities is checked later.
func (n Node) ValidateProfile(p agentprofile.ProfileV1) error {
	if n.ProfileRef == nil || p.State != Active || n.Kind != p.Kind || n.ProfileRef.ProfileID != p.ProfileID {
		return n.invalid("profile_ref", "expected an active profile of the same kind")
	}
	if n.Model != "" && p.Binding.Slot != agentprofile.DefaultSlot {
		return n.invalid("model", "invalid value")
	}
	for _, port := range n.Inputs {
		if !supports(p.InputModalities, port.Modality) {
			return n.invalid("inputs", "profile does not accept this modality")
		}
	}
	for _, port := range n.Outputs {
		if !supports(p.OutputModalities, port.Modality) {
			return n.invalid("outputs", "profile does not produce this modality")
		}
	}
	return nil
}

func supports(modalities []string, modality string) bool {
	return modalities == nil && modality == agentprofile.Text || slices.Contains(modalities, modality)
}
