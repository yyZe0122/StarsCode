package core

import (
	"encoding/json"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Only an explicit launch intent can change a template. The original profile
// stays in the frozen store and supplies the rule source, even for explore.
func workflowPolicy(p profileRecord, intent string, policy driver.WorkflowPolicy, coverChild bool) profileRecord {
	switch {
	case intent == localipc.WorkflowStrictReadOnly || intent == localipc.WorkflowPreferReadOnly && policy != driver.WorkflowRequiresMutating:
		p.Mode = driver.Plan
	case intent == localipc.WorkflowPreferReadOnly || intent == localipc.WorkflowExecute && p.Role != driver.RoleExplore:
		if policy == driver.WorkflowRequiresMutating {
			if p.Role == driver.RoleExplore {
				p.Role = driver.RoleGeneral
			}
			p.Mode = driver.Agent
			p.PermissionCeiling |= driver.MutatingEffects
		} else if policy == driver.WorkflowScoped && coverChild && p.Kind == workflow.Star && p.Mode == driver.Agent && p.PermissionCeiling&driver.MutatingEffects != 0 {
			// A writable Native supervisor must cover the actual official
			// child. Never add Task, or promote a read-only supervisor.
			p.PermissionCeiling |= driver.MutatingEffects
		}
	}
	return p
}

func workflowEffects(mask driver.Permission) []string {
	out := []string{}
	for _, effect := range []struct {
		bit  driver.Permission
		name string
	}{{driver.FileWrite, "file_write"}, {driver.MCP, "mcp"}, {driver.Shell, "shell"}, {driver.Task, "task"}} {
		if mask&effect.bit != 0 {
			out = append(out, effect.name)
		}
	}
	return out
}

func workflowDelta(p profileRecord, actual driver.Permission) driver.Permission {
	if p.Mode == driver.Plan || p.Role == driver.RoleExplore {
		p.PermissionCeiling &^= driver.MutatingEffects
	}
	return actual &^ p.PermissionCeiling
}

func workflowExecutionProfile(p agentprofile.ProfileV1, intent string, policy driver.WorkflowPolicy) agentprofile.ProfileV1 {
	if intent != "" {
		r := workflowPolicy(recordProfile(driver.ProfileRef{}, p), intent, policy, false)
		p.Role, p.Mode, p.PermissionCeiling = r.Role, r.Mode, workflowEffects(r.PermissionCeiling)
	}
	return p
}

func (w *resolvedWorkflow) setPermissions(items []localipc.WorkflowPermissionIntent, share, review bool) error {
	if len(items) == 0 && !share && !review {
		return nil
	}
	intents, err := localipc.WorkflowIntents(items)
	if err != nil {
		return err
	}
	count := 0
	for _, n := range w.graph.Nodes {
		if n.Kind != workflow.HumanGate && intents[n.NodeID] != "" {
			count++
		}
	}
	if count != len(intents) {
		return selectionFailure(driver.InvalidSelection)
	}
	_, id, err := directoryInfo(w.workspace)
	if err != nil {
		return errInvalidWorkspace
	}
	w.workspaceID, w.intents, w.share = id, intents, share
	w.reviewOnly = len(items) == 0 && !share
	return nil
}

const workflowPermissionVersion = 1

// A private first-admission record. The immutable graph and the pinned
// candidate prefixes in the same event already carry all profile references,
// connection identities, text ports and delegation edges.
type workflowPermissions struct {
	Version   int                 `json:"version"`
	Domain    string              `json:"domain"`
	MainModel string              `json:"main_model"`
	Share     bool                `json:"share_task_reports"`
	Nodes     []workflowNodeGrant `json:"nodes"`
	Digest    string              `json:"digest"`
}

type workflowNodeGrant struct {
	NodeID         string            `json:"node_id"`
	Intent         string            `json:"intent"`
	Selection      selectionRecord   `json:"selection"`
	PermissionMode string            `json:"permission_mode"`
	Added          driver.Permission `json:"added"`
}

func (p *workflowPermissions) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"version": &p.Version, "domain": &p.Domain, "main_model": &p.MainModel, "share_task_reports": &p.Share,
		"nodes": &p.Nodes, "digest": &p.Digest,
	}, nil)
}

func (n *workflowNodeGrant) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"node_id": &n.NodeID, "intent": &n.Intent, "selection": &n.Selection,
		"permission_mode": &n.PermissionMode, "added": &n.Added,
	}, nil)
}

func (p *workflowPermissions) grant(id string) workflowNodeGrant {
	if p != nil {
		for _, n := range p.Nodes {
			if n.NodeID == id {
				return n
			}
		}
	}
	return workflowNodeGrant{}
}

func (p *workflowPermissions) add(n workflow.Node, original agentprofile.ProfileV1, intent string, sel driver.Selection, b sessionBinding) {
	if p != nil {
		sel.BackendRef = ""
		p.Nodes = append(p.Nodes, workflowNodeGrant{
			NodeID: n.NodeID, Intent: intent, Selection: selectionRecord(sel), PermissionMode: b.PermissionMode,
			Added: workflowDelta(recordProfile(*n.ProfileRef, original), sel.Permission),
		})
	}
}

func (p *workflowPermissions) expands() bool {
	return slices.ContainsFunc(p.Nodes, func(n workflowNodeGrant) bool { return n.Added != 0 })
}

func (n workflowNodeGrant) readOnly() string {
	if n.Selection.Mode == driver.Plan {
		return "enforced"
	}
	if n.Intent == localipc.WorkflowPreferReadOnly {
		return "instruction"
	}
	return "none"
}

func (n workflowNodeGrant) instruction(lang promptlang.Language) string {
	if n.readOnly() != "instruction" {
		return ""
	}
	return lang.Text("本节点只读。禁止修改文件、执行会改变状态的命令或通过 MCP 等工具产生改动。",
		"This node is read-only. Do not change files, run state-changing commands, or make changes through MCP or other tools.")
}

func (p workflowPermissions) plan(w resolvedWorkflow, graph workflow.ExecutionGraph, root rootChoice) *localipc.WorkflowPermissionPlan {
	plan := &localipc.WorkflowPermissionPlan{Digest: p.Digest, ShareTaskReports: p.Share, RequiresConfirmation: p.expands()}
	// Preferences compare the same candidates with sharing on or off. Keep
	// the key distinct from either launch digest and out of the journal.
	scope := p.Digest
	if p.Share {
		p.Share = false
		scope = p.digest(w.ref, w.workspace, w.workspaceID, graph, root.evidence, root.planets)
	}
	plan.ShareScope = bindingHash("workflow-report-sharing-v1", scope)
	for _, n := range p.Nodes {
		s := n.Selection
		plan.Nodes = append(plan.Nodes, localipc.WorkflowNodePermission{
			NodeID: n.NodeID, Intent: n.Intent, Driver: s.Driver, Model: s.Model, Mode: string(s.Mode),
			Permissions: workflowEffects(s.Permission), AddedPermissions: workflowEffects(n.Added), ReadOnly: n.readOnly(),
		})
	}
	return plan
}

func (c *Core) workflowPermissionDomain() string {
	if c.ephemeral {
		return bindingHash(c.configDir, c.instance)
	}
	return bindingHash(c.configDir)
}

// Use the same canonical input for preflight, start and journal validation.
// Exclude invocation-only backend references, prompts, IDs and credentials.
func (p workflowPermissions) digest(ref workflow.Ref, workspace, id string, graph workflow.ExecutionGraph, root sessionBinding, models []workflowPlanetModel) string {
	p.Digest = ""
	raw, _ := json.Marshal(struct {
		Plan                   workflowPermissions
		Ref                    workflow.Ref
		Workspace, WorkspaceID string
		Graph                  workflow.ExecutionGraph
		Identity, AuthFields   string
		ConfigEffects          driver.Permission
		Root                   *profileCandidate
		Planets                []workflowPlanetModel
	}{p, ref, workspace, id, graph, root.Identity, root.AuthFields, root.ConfigEffects, root.Candidate, models})
	return bindingHash(string(raw))
}

func (p *workflowPermissions) accept(digest string) error {
	// Even within existing grants, changing models can replace enforced
	// read-only mode with an instruction. Pin every preflight plan.
	if p == nil && digest == "" {
		return nil
	}
	if digest != "" && p != nil && digest == p.Digest {
		return nil
	}
	return selectionFailure(driver.PermissionEscalation)
}
