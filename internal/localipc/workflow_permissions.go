package localipc

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	WorkflowStrictReadOnly = "strict_read_only"
	WorkflowPreferReadOnly = "prefer_read_only"
	WorkflowExecute        = "execute"
)

func validIntent(intent string) bool {
	return intent == WorkflowStrictReadOnly || intent == WorkflowPreferReadOnly || intent == WorkflowExecute
}

func checkWorkflowIntentStrings(intents []WorkflowPermissionIntent) error {
	for _, item := range intents {
		if err := checkFrameStrings(item.NodeID, item.Intent); err != nil {
			return err
		}
	}
	return nil
}

func (i *WorkflowPermissionIntent) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"node_id": (*unicodeText)(&i.NodeID), "intent": &i.Intent}, nil) != nil ||
		!driver.ValidProfileID(i.NodeID) || !validIntent(i.Intent) {
		return errWorkflowParams
	}
	return nil
}

// WorkflowIntents also validates direct in-process callers. Core checks
// membership and node kinds against the exact resolved graph.
func WorkflowIntents(items []WorkflowPermissionIntent) (map[string]string, error) {
	if len(items) > 64 {
		return nil, CommandError(driver.InvalidSelection)
	}
	out := make(map[string]string, len(items))
	for _, item := range items {
		if !driver.ValidProfileID(item.NodeID) || !validIntent(item.Intent) || out[item.NodeID] != "" {
			return nil, CommandError(driver.InvalidSelection)
		}
		out[item.NodeID] = item.Intent
	}
	return out, nil
}

func takeWorkflowPermissions(o object, intents *[]WorkflowPermissionIntent, share, review *bool) bool {
	if o["review_sharing"] != nil && o.take("review_sharing", review) != nil {
		return false
	}
	if o["share_task_reports"] != nil && o.take("share_task_reports", share) != nil {
		return false
	}
	if o["permission_intents"] == nil {
		return true
	}
	if o.take("permission_intents", intents) != nil {
		return false
	}
	_, err := WorkflowIntents(*intents)
	return err == nil
}

func (p *WorkflowPermissionPlan) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"digest": &p.Digest, "share_scope": &p.ShareScope, "requires_confirmation": &p.RequiresConfirmation,
		"share_task_reports": &p.ShareTaskReports, "nodes": &p.Nodes,
	}, nil) != nil || !driver.ValidProfileRevision(p.Digest) || !driver.ValidProfileRevision(p.ShareScope) || len(p.Nodes) == 0 || len(p.Nodes) > 64 {
		return errWorkflowResult
	}
	return nil
}

func (n *WorkflowNodePermission) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"node_id": (*unicodeText)(&n.NodeID), "driver": &n.Driver, "model": (*unicodeText)(&n.Model),
		"mode": &n.Mode, "permissions": &n.Permissions, "added_permissions": &n.AddedPermissions,
		"read_only": &n.ReadOnly,
	}, map[string]any{"intent": &n.Intent}) != nil || o["intent"] != nil && !validIntent(n.Intent) ||
		!driver.ValidProfileID(n.NodeID) || !workflow.ValidModel(n.Model) ||
		n.Driver != driver.NativeID && n.Driver != "codex" && n.Driver != "claude" {
		return errWorkflowResult
	}
	return nil
}

func validWorkflowEffects(names []string, allowed []string) bool {
	for i, effect := range names {
		if !slices.Contains(allowed, effect) || i > 0 && names[i-1] >= effect {
			return false
		}
	}
	return true
}

func (p WorkflowPermissionPlan) valid(rows []WorkflowNodePreflight) bool {
	nodes := p.Nodes
	var added bool
	var parent []string
	officialChild := slices.ContainsFunc(nodes, func(n WorkflowNodePermission) bool {
		return (n.Driver == "codex" || n.Driver == "claude") && !slices.Contains(n.Permissions, "task")
	})
	for _, row := range rows {
		if row.Reason == "human_approval_required" {
			continue
		}
		if row.State == "blocked" || len(nodes) == 0 {
			return false
		}
		n := nodes[0]
		nodes = nodes[1:]
		if n.NodeID != row.NodeID || n.Driver != row.Driver ||
			!validWorkflowEffects(n.Permissions, []string{"file_write", "mcp", "shell", "task"}) ||
			!validWorkflowEffects(n.AddedPermissions, n.Permissions) || slices.Contains(n.AddedPermissions, "task") ||
			(row.State == "allowed") != slices.Contains(n.Permissions, "task") {
			return false
		}
		if row.State == "allowed" {
			if parent != nil {
				return false
			}
			parent = n.Permissions
		}
		official := n.Driver == "codex" || n.Driver == "claude"
		if len(n.AddedPermissions) != 0 {
			parentGrant := n.Driver == "native" && row.State == "allowed" && n.Intent == WorkflowExecute && officialChild
			if !official && !parentGrant || n.Intent == "" || n.Mode != "agent" {
				return false
			}
			added = true
		}
		switch n.Mode {
		case "plan":
			if n.ReadOnly != "enforced" || official || len(n.Permissions) > 1 || row.State != "allowed" && len(n.Permissions) != 0 {
				return false
			}
		case "agent":
			if n.Intent == WorkflowStrictReadOnly || official && !validWorkflowEffects([]string{"file_write", "mcp", "shell"}, n.Permissions) ||
				n.Intent == WorkflowPreferReadOnly && (!official || n.ReadOnly != "instruction") ||
				n.Intent != WorkflowPreferReadOnly && n.ReadOnly != "none" {
				return false
			}
		default:
			return false
		}
	}
	return len(nodes) == 0 && parent != nil && p.RequiresConfirmation == added &&
		!slices.ContainsFunc(p.Nodes, func(n WorkflowNodePermission) bool { return !validWorkflowEffects(n.Permissions, parent) })
}

func (want workflowReply) matchesPermissions(v WorkflowPreflightResult) bool {
	p := v.PermissionPlan
	requested := want.review || want.share || len(want.intents) > 0
	if p == nil {
		return !requested || slices.ContainsFunc(v.Nodes, func(n WorkflowNodePreflight) bool { return n.State == "blocked" })
	}
	if !requested || p.ShareTaskReports != want.share {
		return false
	}
	intents, err := WorkflowIntents(want.intents)
	if err != nil {
		return false
	}
	for _, n := range p.Nodes {
		if n.Intent != intents[n.NodeID] || slices.Contains(n.Permissions, "task") && want.mainModel != "" && n.Model != want.mainModel {
			return false
		}
		delete(intents, n.NodeID)
	}
	return len(intents) == 0
}
