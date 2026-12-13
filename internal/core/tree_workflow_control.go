package core

import (
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowTerminatedRecord struct {
	Control workflow.Control `json:"control"`
}

// Only the frozen default slot permits a model amendment. A supervisor
// keeps its Native session, and a planet keeps its first task binding.
func (s *treeState) checkWorkflowControlModel(c workflow.Control) error {
	if c.Model == "" {
		return nil
	}
	p := s.workflow.Graph.Profile(c.NodeID)
	if !p.DefaultSlot || p.Kind == workflow.Star && s.selection.Driver != driver.NativeID ||
		p.Kind == workflow.Planet && s.workflow.Nodes[c.NodeID].TaskID != "" {
		return driver.BindingMismatch
	}
	return nil
}
