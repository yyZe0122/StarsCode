package workflow

import (
	"reflect"
	"slices"
)

type portKey struct{ node, port string }

// Validate checks the complete static graph without consulting the filesystem.
func (w WorkflowV1) Validate() error {
	w, _, err := w.canonical()
	if err != nil {
		return err
	}
	l := w.Limits
	if l.DefaultNodeRetries < 0 || l.DefaultNodeRetries > 8 || l.MaxReworksPerEdge < 0 ||
		l.MaxReworksPerEdge > 8 || l.MaxTotalAttempts < 1 || l.MaxTotalAttempts > 1024 {
		return invalid("limits", "budget out of range")
	}

	var star string
	planets := 0
	nodes := make(map[string]Node)
	inputs, outputs := make(map[portKey]Port), make(map[portKey]Port)
	for _, n := range w.Nodes {
		if _, found := nodes[n.NodeID]; found {
			return n.invalid("node_id", "duplicate node")
		}
		nodes[n.NodeID] = n
		if (n.Kind == HumanGate) != (n.ProfileRef == nil) {
			return n.invalid("profile_ref", "only stars and planets require a profile")
		}
		switch n.Kind {
		case Star:
			if star != "" {
				return n.invalid("kind", "multiple stars")
			}
			star = n.NodeID
			if n.Required != nil || n.MaxRetries != nil || len(n.Inputs) != 0 {
				return n.invalid("star", "cannot declare required, retries or inputs")
			}
		case Planet:
			planets++
			if *n.MaxRetries < 0 || *n.MaxRetries > 8 {
				return n.invalid("max_retries", "budget out of range")
			}
		case HumanGate:
			if n.MaxRetries != nil || len(n.Outputs) != 0 {
				return n.invalid("human_gate", "cannot declare retries or outputs")
			}
		}
		for _, p := range n.Inputs {
			key := portKey{n.NodeID, p.PortID}
			if _, ok := inputs[key]; ok {
				return n.invalid("inputs", "duplicate port")
			}
			inputs[key] = p
		}
		for _, p := range n.Outputs {
			key := portKey{n.NodeID, p.PortID}
			if _, ok := outputs[key]; ok {
				return n.invalid("outputs", "duplicate port")
			}
			outputs[key] = p
		}
	}
	if star == "" || planets == 0 {
		return invalid("nodes", "expected one star and at least one planet")
	}

	edges, delegated := make(map[string]bool), make(map[string]bool)
	next := make(map[string][]string)
	reworks := make(map[[2]string]bool)
	for _, e := range w.Edges {
		from, to := nodes[e.From], nodes[e.To]
		switch {
		case edges[e.EdgeID]:
			return e.invalid("edge_id", "duplicate edge")
		case from.NodeID == "" || to.NodeID == "" || from.NodeID == to.NodeID || to.Kind == Star:
			return e.invalid("endpoints", "missing or forbidden endpoint")
		case e.Kind != Artifact && (e.OutputPort != "" || e.InputPort != ""):
			return e.invalid("ports", "only artifact edges connect ports")
		case e.Kind != Rework && (e.On != "" || e.MaxReworks != 0):
			return e.invalid("on", "only rework edges have a trigger or budget")
		}
		edges[e.EdgeID] = true
		switch e.Kind {
		case Delegate:
			if from.Kind != Star || to.Kind != Planet || delegated[e.To] {
				return e.invalid("delegate", "expected one delegation from the star per planet")
			}
			delegated[e.To] = true
		case Artifact:
			out, ok := outputs[portKey{e.From, e.OutputPort}]
			key := portKey{e.To, e.InputPort}
			in, available := inputs[key]
			if !ok || !available || in.TypeID != out.TypeID || in.Modality != out.Modality {
				return e.invalid("ports", "expected matching output and unconnected input")
			}
			delete(inputs, key)
		case Rework:
			if from.Kind == Star || to.Kind != Planet || e.On != ChangesRequested {
				return e.invalid("rework", "invalid endpoints or trigger")
			}
			if e.MaxReworks < 1 || e.MaxReworks > l.MaxReworksPerEdge {
				return e.invalid("max_reworks", "budget out of range")
			}
			key := [2]string{e.From, e.To}
			if reworks[key] {
				return e.invalid("rework", "duplicate rework")
			}
			reworks[key] = true
			continue
		}
		next[e.From] = append(next[e.From], e.To)
	}
	for _, n := range w.Nodes {
		if n.Kind == Planet && !delegated[n.NodeID] {
			return n.invalid("delegate", "missing delegation")
		}
		for _, p := range n.Inputs {
			if _, missing := inputs[portKey{n.NodeID, p.PortID}]; missing {
				return n.invalid("inputs", "missing producer")
			}
		}
	}
	return w.validatePaths(star, nodes, next)
}

// Only the star can delegate and no edge can target it. Paths starting at
// other nodes therefore contain exclusively precedes and artifact edges.
func (w WorkflowV1) validatePaths(star string, nodes map[string]Node, next map[string][]string) error {
	if len(w.TerminalIDs) == 0 {
		return invalid("terminal_ids", "missing terminal")
	}
	terminal := make(map[string]bool)
	for _, id := range w.TerminalIDs {
		if terminal[id] || nodes[id].NodeID == "" || id == star || len(next[id]) != 0 {
			return Node{NodeID: id}.invalid("terminal_ids", "expected a distinct non-star sink")
		}
		terminal[id] = true
	}
	paths := make(map[string]map[string]bool)
	for _, n := range w.Nodes {
		seen := make(map[string]bool)
		var visit func(string)
		visit = func(id string) {
			for _, to := range next[id] {
				if !seen[to] {
					seen[to] = true
					visit(to)
				}
			}
		}
		visit(n.NodeID)
		if seen[n.NodeID] {
			return n.invalid("edges", "cycle outside rework edges")
		}
		paths[n.NodeID] = seen
	}
	for _, e := range w.Edges {
		if e.Kind == Rework && !paths[e.To][e.From] {
			return e.invalid("to", "expected a strict predecessor")
		}
	}

	// All required stages must lead to a terminal, so the terminals and
	// their ancestors also cover optional prerequisites of required stages.
	attempts := 1
	for _, n := range w.Nodes {
		if n.Kind == Star {
			continue
		}
		if !paths[star][n.NodeID] {
			return n.invalid("edges", "unreachable from star")
		}
		needed := terminal[n.NodeID] || slices.ContainsFunc(w.TerminalIDs, func(id string) bool {
			return paths[n.NodeID][id]
		})
		if *n.Required && !needed {
			return n.invalid("required", "no path to a terminal")
		}
		if needed && n.Kind == Planet {
			attempts++
		}
	}
	if attempts > w.Limits.MaxTotalAttempts {
		return invalid("max_total_attempts", "cannot cover the required stages")
	}
	return nil
}

// CheckOverride compares complete declarations including effective retry
// counts. A project can rename, rearrange and lower budgets only.
func CheckOverride(host, project WorkflowV1) error {
	if err := host.normalize(); err != nil {
		return err
	}
	if err := project.normalize(); err != nil {
		return err
	}
	if host.WorkflowID != project.WorkflowID || host.State != project.State ||
		!slices.Equal(host.TerminalIDs, project.TerminalIDs) || len(host.Nodes) != len(project.Nodes) || len(host.Edges) != len(project.Edges) {
		return invalid("workflow", "project changes the host graph")
	}
	if project.Limits.DefaultNodeRetries > host.Limits.DefaultNodeRetries ||
		project.Limits.MaxReworksPerEdge > host.Limits.MaxReworksPerEdge ||
		project.Limits.MaxTotalAttempts > host.Limits.MaxTotalAttempts {
		return invalid("limits", "project raises a budget")
	}
	for i, n := range project.Nodes {
		base := host.Nodes[i]
		n.Layout = base.Layout
		if n.Kind == Planet && base.Kind == Planet && *n.MaxRetries <= *base.MaxRetries {
			n.MaxRetries = base.MaxRetries
		}
		if !reflect.DeepEqual(n, base) {
			return n.invalid("nodes", "project changes a node or raises retries")
		}
	}
	for i, e := range project.Edges {
		base := host.Edges[i]
		if e.MaxReworks <= base.MaxReworks {
			e.MaxReworks = base.MaxReworks
		}
		if e != base {
			return e.invalid("edges", "project changes an edge or raises reworks")
		}
	}
	return nil
}
