package core

import (
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowTerminatedRecord struct {
	Control workflow.Control `json:"control"`
}

// Only a default slot without a node model permits an amendment. A supervisor
// keeps its Native session, and a planet keeps its first task binding.
func (s *treeState) checkWorkflowControlModel(c workflow.Control) error {
	if c.Model == "" {
		return nil
	}
	if s.workflow.PendingRequirements() > 0 && c.NodeID == s.workflow.Graph.StarID() && c.Model != s.firstRoot.Model {
		return driver.BindingMismatch
	}
	if s.workflowGrants != nil && s.workflowGrants.grant(c.NodeID).Selection.Model != c.Model {
		return driver.BindingMismatch
	}
	n, _ := s.workflow.Graph.Node(c.NodeID)
	p := s.workflow.Graph.Profile(c.NodeID)
	if n.Model != "" || !p.DefaultSlot || p.Kind == workflow.Star && s.selection.Driver != driver.NativeID ||
		p.Kind == workflow.Planet && s.workflow.Nodes[c.NodeID].TaskID != "" {
		return driver.BindingMismatch
	}
	return nil
}
