package workflow

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func (r *Ref) UnmarshalJSON(raw []byte) error {
	var next Ref
	if !json.Valid(raw) || decodeFields(raw, map[string]any{
		"scope": &next.Scope, "workflow_id": &next.WorkflowID, "revision": &next.Revision,
	}) != nil || !next.Valid() {
		return driver.InvalidSelection
	}
	*r = next
	return nil
}

// Skip escaped backslashes and paired surrogates. A lone surrogate would
// otherwise be silently replaced with U+FFFD before computing the revision.
var unicodeEscapes = regexp.MustCompile(`(?i)\\\\|\\u(?:d[89ab][0-9a-f]{2}\\ud[c-f][0-9a-f]{2}|d[89a-f][0-9a-f]{2})`)

// Decode accepts a bounded, strictly typed declaration for physical reads.
// Save and preflight must also call Validate and resolve each profile.
func Decode(raw []byte) (WorkflowV1, error) {
	if len(raw) > MaxWorkflowBytes || !utf8.Valid(raw) || !json.Valid(raw) {
		return WorkflowV1{}, invalid("workflow", "expected one UTF-8 object within 128 KiB")
	}
	for _, escape := range unicodeEscapes.FindAll(raw, -1) {
		if len(escape) == 6 {
			return WorkflowV1{}, invalid("workflow", "invalid Unicode escape")
		}
	}
	var w WorkflowV1
	if err := decodeFields(raw, map[string]any{
		"schema_version": &w.SchemaVersion, "workflow_id": &w.WorkflowID, "display_name": &w.DisplayName,
		"state": &w.State, "nodes": &w.Nodes, "edges": &w.Edges, "terminal_ids": &w.TerminalIDs, "limits": &w.Limits,
	}); err != nil {
		return WorkflowV1{}, err
	}
	normalized, _, err := w.canonical()
	return normalized, err
}

func (w *WorkflowV1) UnmarshalJSON(raw []byte) error {
	next, err := Decode(raw)
	if err == nil {
		*w = next
	}
	return err
}

// raw is one syntax-checked value. Consume exact, non-null fields only once.
func decodeFields(raw []byte, fields map[string]any, optional ...string) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return invalid("object", "expected an object")
	}
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return invalid("object", "expected a field name")
		}
		dst, ok := fields[key]
		if !ok {
			return invalid("object", "unknown or repeated field")
		}
		delete(fields, key)
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) || bytes.Equal(value, []byte(`""`)) {
			return invalid(key, "expected a non-empty value")
		}
		if err := json.Unmarshal(value, dst); err != nil {
			if _, ok := err.(*ValidationError); ok {
				return err
			}
			return invalid(key, "invalid value")
		}
	}
	for _, key := range optional {
		delete(fields, key)
	}
	for key := range fields {
		return invalid(key, "missing field")
	}
	return nil
}

func (l *Limits) UnmarshalJSON(raw []byte) error {
	return decodeFields(raw, map[string]any{
		"default_node_retries": &l.DefaultNodeRetries, "max_reworks_per_edge": &l.MaxReworksPerEdge,
		"max_total_attempts": &l.MaxTotalAttempts,
	})
}

func (l *Layout) UnmarshalJSON(raw []byte) error {
	return decodeFields(raw, map[string]any{"x": &l.X, "y": &l.Y})
}

func (p *Port) UnmarshalJSON(raw []byte) error {
	return decodeFields(raw, map[string]any{"port_id": &p.PortID, "type_id": &p.TypeID, "modality": &p.Modality})
}

func (n *Node) UnmarshalJSON(raw []byte) error {
	var next Node
	err := decodeFields(raw, map[string]any{
		"node_id": &next.NodeID, "kind": &next.Kind, "profile_ref": &next.ProfileRef, "model": &next.Model, "required": &next.Required,
		"max_retries": &next.MaxRetries, "inputs": &next.Inputs, "outputs": &next.Outputs, "layout": &next.Layout,
	}, "profile_ref", "model", "required", "max_retries", "inputs", "outputs", "layout")
	if err != nil {
		if v, ok := err.(*ValidationError); ok {
			return next.invalid(v.Field, v.Reason)
		}
		return err
	}
	*n = next
	return nil
}

func (e *Edge) UnmarshalJSON(raw []byte) error {
	var next Edge
	var count *int
	err := decodeFields(raw, map[string]any{
		"edge_id": &next.EdgeID, "kind": &next.Kind, "from": &next.From, "to": &next.To,
		"output_port": &next.OutputPort, "input_port": &next.InputPort, "on": &next.On, "max_reworks": &count,
	}, "output_port", "input_port", "on", "max_reworks")
	if err != nil {
		if v, ok := err.(*ValidationError); ok {
			return next.invalid(v.Field, v.Reason)
		}
		return err
	}
	if count != nil {
		if next.Kind != Rework {
			return next.invalid("max_reworks", "only a rework edge has a budget")
		}
		next.MaxReworks = *count
	}
	*e = next
	return nil
}

func (w WorkflowV1) canonical() (WorkflowV1, []byte, error) {
	if err := w.normalize(); err != nil {
		return WorkflowV1{}, nil, err
	}
	type wire WorkflowV1
	raw, err := json.Marshal(wire(w))
	if err != nil {
		return WorkflowV1{}, nil, err
	}
	if len(raw) > MaxWorkflowBytes {
		return WorkflowV1{}, nil, invalid("workflow", "normalized JSON exceeds 128 KiB")
	}
	return w, raw, nil
}

func (w WorkflowV1) MarshalJSON() ([]byte, error) {
	_, raw, err := w.canonical()
	return raw, err
}

func (w WorkflowV1) Ref(scope driver.Scope) (Ref, error) {
	if !scope.Valid() {
		return Ref{}, driver.InvalidSelection
	}
	raw, err := w.MarshalJSON()
	if err != nil {
		return Ref{}, err
	}
	return Ref{Scope: scope, WorkflowID: w.WorkflowID, Revision: fmt.Sprintf("%x", sha256.Sum256(raw))}, nil
}

func (w *WorkflowV1) normalize() error {
	switch {
	case w.SchemaVersion != 1:
		return invalid("schema_version", "expected version 1")
	case !driver.ValidProfileID(w.WorkflowID):
		return invalid("workflow_id", "invalid identifier")
	case !utf8.ValidString(w.DisplayName) || strings.TrimSpace(w.DisplayName) == "":
		return invalid("display_name", "invalid name")
	case w.State != Active && w.State != Archived:
		return invalid("state", "invalid state")
	case w.Nodes == nil || len(w.Nodes) > 64:
		return invalid("nodes", "expected at most 64 nodes")
	case w.Edges == nil || len(w.Edges) > 256:
		return invalid("edges", "expected at most 256 edges")
	case w.TerminalIDs == nil:
		return invalid("terminal_ids", "missing field")
	}
	w.Nodes = slices.Clone(w.Nodes)
	for i := range w.Nodes {
		n := &w.Nodes[i]
		switch {
		case !driver.ValidProfileID(n.NodeID):
			return invalid("node_id", "invalid identifier")
		case n.Kind != Star && n.Kind != Planet && n.Kind != HumanGate:
			return n.invalid("kind", "invalid node kind")
		case n.ProfileRef != nil && !n.ProfileRef.Valid():
			return n.invalid("profile_ref", "invalid reference")
		case n.Model != "" && (n.Kind == HumanGate || !ValidModel(n.Model)):
			return n.invalid("model", "invalid reference")
		case n.Layout != nil && (n.Layout.X < -32768 || n.Layout.X > 32767 || n.Layout.Y < -32768 || n.Layout.Y > 32767):
			return n.invalid("layout", "coordinate out of range")
		}
		if n.Kind != Star && n.Required == nil {
			n.Required = new(true)
		}
		if n.Kind == Planet && n.MaxRetries == nil {
			n.MaxRetries = new(w.Limits.DefaultNodeRetries)
		}
		for _, ports := range []*[]Port{&n.Inputs, &n.Outputs} {
			if len(*ports) == 0 {
				*ports = nil
				continue
			}
			for _, p := range *ports {
				if !driver.ValidProfileID(p.PortID) || !driver.ValidProfileID(p.TypeID) ||
					p.Modality != agentprofile.Text && p.Modality != agentprofile.Image && p.Modality != agentprofile.Video {
					return n.invalid("ports", "invalid port declaration")
				}
			}
			*ports = slices.Clone(*ports)
			slices.SortStableFunc(*ports, func(a, b Port) int { return strings.Compare(a.PortID, b.PortID) })
		}
	}
	w.Edges = slices.Clone(w.Edges)
	for _, e := range w.Edges {
		switch {
		case !driver.ValidProfileID(e.EdgeID):
			return invalid("edge_id", "invalid identifier")
		case !driver.ValidProfileID(e.From) || !driver.ValidProfileID(e.To):
			return e.invalid("endpoints", "invalid identifier")
		case e.Kind != Delegate && e.Kind != Precedes && e.Kind != Artifact && e.Kind != Rework:
			return e.invalid("kind", "invalid edge kind")
		case e.OutputPort != "" && !driver.ValidProfileID(e.OutputPort) || e.InputPort != "" && !driver.ValidProfileID(e.InputPort):
			return e.invalid("ports", "invalid identifier")
		case e.On != "" && e.On != ChangesRequested:
			return e.invalid("on", "invalid trigger")
		}
	}
	w.TerminalIDs = slices.Clone(w.TerminalIDs)
	for _, id := range w.TerminalIDs {
		if !driver.ValidProfileID(id) {
			return invalid("terminal_ids", "invalid identifier")
		}
	}
	slices.SortStableFunc(w.Nodes, func(a, b Node) int { return strings.Compare(a.NodeID, b.NodeID) })
	slices.SortStableFunc(w.Edges, func(a, b Edge) int { return strings.Compare(a.EdgeID, b.EdgeID) })
	slices.Sort(w.TerminalIDs)
	return nil
}
