package core

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Reconstruct the execution policy from the original graph for each node,
// never from a shared profile key or a profile supplied by the caller.
func (p *workflowPermissions) profile(g workflow.ExecutionGraph, id string) profileRecord {
	original := workflowProfileRecord(g.Profile(id))
	if p == nil {
		return original
	}
	n := p.grant(id)
	coverChild := original.Kind == workflow.Star && slices.ContainsFunc(p.Nodes, func(child workflowNodeGrant) bool {
		return child.NodeID != id && publishedV2DriverRules[child.Selection.Driver].workflow == driver.WorkflowRequiresMutating
	})
	return workflowPolicy(original, n.Intent, publishedV2DriverRules[n.Selection.Driver].workflow, coverChild)
}

func (p *workflowPermissions) check(id string, actual driver.Selection, b sessionBinding) error {
	if p == nil {
		return nil
	}
	n := p.grant(id)
	first := driver.Selection(n.Selection)
	if n.NodeID == "" || actual.Driver != first.Driver || actual.Provider != first.Provider || actual.Model != first.Model ||
		actual.Role != first.Role || actual.RequestedMode != first.RequestedMode || b.Identity == "" {
		return driver.BindingMismatch
	}
	if n.PermissionMode == "approval" && !b.honorsApproval(actual) {
		return driver.PermissionEscalation
	}
	return actual.CheckPermissionCeiling(first)
}

func (p *workflowPermissions) validate(row startRecord) error {
	g := *row.WorkflowGraph
	if p.Version != workflowPermissionVersion || !ruleHashPattern.MatchString(p.Domain) || row.Binding.Identity == "" ||
		p.MainModel != "" && (!workflow.ValidModel(p.MainModel) || p.MainModel != row.Selection.Model) ||
		p.Digest != p.digest(row.WorkflowRef, row.Workspace, row.WorkspaceID, g, row.Binding, row.WorkflowModels) {
		return driver.BindingMismatch
	}
	root := driver.Selection(row.Selection)
	root.BackendRef = ""
	nodes, models := p.Nodes, row.WorkflowModels
	explicit := p.Share
	for _, node := range g.Nodes {
		if node.Kind == workflow.HumanGate {
			continue
		}
		if len(nodes) == 0 || nodes[0].NodeID != node.NodeID {
			return driver.BindingMismatch
		}
		n := nodes[0]
		nodes = nodes[1:]
		switch n.Intent {
		case "":
		case localipc.WorkflowStrictReadOnly, localipc.WorkflowPreferReadOnly, localipc.WorkflowExecute:
			explicit = true
		default:
			return driver.InvalidSelection
		}
		s := driver.Selection(n.Selection)
		if s.BackendRef != "" || validateRecordedSelection(s) != nil ||
			n.Added != workflowDelta(workflowProfileRecord(g.Profile(n.NodeID)), s.Permission) {
			return driver.PermissionEscalation
		}
		ancestor := driver.AllEffects
		if node.Kind == workflow.Star {
			if s != root || n.PermissionMode != row.Binding.PermissionMode {
				return driver.BindingMismatch
			}
		} else {
			if len(models) == 0 || models[0].NodeID != node.NodeID || models[0].Driver != s.Driver ||
				models[0].Model != s.Model || models[0].Binding.Identity == "" {
				return driver.BindingMismatch
			}
			models = models[1:]
			ancestor = root.Permission &^ driver.Task
			if err := s.CheckPermissionCeiling(root); err != nil {
				return err
			}
			if row.Binding.PermissionMode == "approval" && !(sessionBinding{PermissionMode: n.PermissionMode}).honorsApproval(s) {
				return driver.PermissionEscalation
			}
		}
		rule, known := publishedV2DriverRules[s.Driver]
		if !known || !rule.workflow.Supported() || rule.checkSelection != nil && rule.checkSelection(s) != nil ||
			rule.official && n.PermissionMode != "full" && n.PermissionMode != "approval" || !rule.official && n.PermissionMode != "" {
			return driver.PermissionUnsupported
		}
		if err := p.profile(g, node.NodeID).checkSelection(s, driver.Selection{}, ancestor); err != nil {
			return err
		}
	}
	if !explicit || len(nodes) != 0 || len(models) != 0 {
		return driver.BindingMismatch
	}
	return nil
}

// Under the tree lock, an empty port asks about the short report. Consumers
// still check the committed attempt, artifact version and digest before read.
func (s *treeState) canShareTaskReport(caller ParentRef, nodeID, portID string) bool {
	p := s.workflowGrants
	if p == nil || !p.Share || s.workflow == nil || caller != s.workflow.Root || s.active != caller.RunID ||
		s.selection.BackendRef != s.firstRoot.BackendRef || !s.rootEvidence().same(s.firstBinding) ||
		p.check(s.workflow.Graph.StarID(), s.selection, s.rootEvidence()) != nil {
		return false
	}
	node, ok := s.workflow.Graph.Node(nodeID)
	if !ok || node.Kind != workflow.Planet || p.grant(nodeID).NodeID == "" {
		return false
	}
	return portID == "" || slices.ContainsFunc(node.Outputs, func(port workflow.Port) bool {
		return port.PortID == portID && port.Modality == agentprofile.Text
	})
}
