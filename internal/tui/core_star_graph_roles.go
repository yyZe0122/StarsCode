package tui

import (
	"context"
	"errors"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// The role manager owns the actual write and its receipt. Return the same
// request pointer to bind with the confirmed reference (nil on cancellation).
type starGraphRoleRequest struct {
	Action    string // create, copy, edit
	Workspace string
	Scope     driver.Scope
	NodeID    string
	Kind      workflow.Kind
	Source    *localipc.ProfileGetResult
}

// A graph may target a different workspace from the Agent underneath it.
// Only a confirmed write from this exact edit can bind its selected node.
func (m *coreModel) openGraphProfile(g *starGraph) tea.Cmd {
	req := g.role
	if m.starProfiles.pending != nil {
		g.bind(m, req, nil)
		return m.openStarProfiles()
	}
	p := m.newProfilePanel(false)
	p.graph, p.graphRole, p.workspace, p.scope = g, req, req.Workspace, req.Scope
	if req.Action == "create" {
		v := starProfilePresets[0].draft("")
		v.Kind, v.DisplayName, v.InitialPrompt = req.Kind, "", ""
		if req.Kind == workflow.Planet {
			v.PermissionCeiling = []string{"file_write", "shell"}
		}
		p.createProfile(v)
	} else {
		p.detail = *req.Source
		p.editExisting(req.Action == "copy")
		p.form.scope = req.Scope
	}
	p.note = "保存后绑定节点 " + starText(req.NodeID)
	if req.Action == "edit" {
		p.note += " · 其他引用此共享角色的节点需要重新绑定"
	}
	return nil
}

func graphLayers(scope driver.Scope) []driver.Scope {
	layers := []driver.Scope{driver.ProjectScope, driver.WorkspaceScope, driver.GlobalScope}
	if !scope.Valid() {
		return nil
	}
	return layers[slices.Index(layers, scope):]
}

// An active definition shadows a lower one even when it has the wrong kind.
// Higher scopes than the physical graph are deliberately excluded.
func graphProfiles(ctx context.Context, c *coreclient.Client, workspace string, scope driver.Scope, kind workflow.Kind) starGraphMsg {
	seen := make(map[string]bool)
	var rows []localipc.ProfileSummary
	for _, layer := range graphLayers(scope) {
		params := localipc.ProfilesListParams{Workspace: workspace, Scope: layer}
		for {
			page, err := c.ProfilesList(ctx, params)
			if err != nil {
				return starGraphMsg{err: err}
			}
			for _, row := range page.Profiles {
				if row.State != agentprofile.Active || seen[row.ProfileID] {
					continue
				}
				seen[row.ProfileID] = true
				if row.Kind == kind {
					rows = append(rows, row)
				}
			}
			if page.NextAfterID == "" {
				break
			}
			params.AfterID = page.NextAfterID
		}
	}
	slices.SortFunc(rows, func(a, b localipc.ProfileSummary) int { return strings.Compare(a.ProfileID, b.ProfileID) })
	return starGraphMsg{roles: rows}
}

func graphResolve(ctx context.Context, c *coreclient.Client, workspace string, scope driver.Scope, ref driver.ProfileRef) (localipc.ProfileGetResult, error) {
	for _, layer := range graphLayers(scope) {
		v, err := c.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: workspace, Scope: layer, ProfileID: ref.ProfileID})
		if problem, ok := errors.AsType[localipc.Error](err); ok && problem.Code == localipc.CodeNotFound {
			continue
		}
		if err != nil {
			return localipc.ProfileGetResult{}, err
		}
		if v.Profile.State == agentprofile.Archived {
			continue
		}
		if v.Scope == ref.Scope && v.Profile.ProfileID == ref.ProfileID && v.Revision == ref.Revision {
			return v, nil
		}
		break
	}
	return localipc.ProfileGetResult{}, driver.ProfileConflict
}

func (p *starGraph) chooseRole(m *coreModel) tea.Cmd {
	if !p.client.Negotiated().Allows(localipc.ProfilesList) {
		p.notice = "无角色读取权限，保留原引用"
		return nil
	}
	workspace, scope, kind := p.workspace, p.scope, p.graph.Nodes[p.cursor].Kind
	return p.run(m, "角色目录", func(ctx context.Context, c *coreclient.Client) starGraphMsg {
		return graphProfiles(ctx, c, workspace, scope, kind)
	})
}

func (p *starGraph) roleAction(m *coreModel, action string) tea.Cmd {
	n := p.graph.Nodes[p.cursor]
	if action != "bind" && !p.manage(m, localipc.ProfileSave) {
		return nil
	}
	if action == "create" {
		p.role = &starGraphRoleRequest{Action: action, Workspace: p.workspace, Scope: p.scope, NodeID: n.NodeID, Kind: n.Kind}
		return nil
	}
	if len(p.roles) == 0 {
		p.notice = "暂无可用角色"
		return nil
	}
	row := p.roles[p.focus]
	ref := driver.ProfileRef{Scope: row.Scope, ProfileID: row.ProfileID, Revision: row.Revision}
	return p.readRole(m, action, ref)
}

func (p *starGraph) readRole(m *coreModel, action string, ref driver.ProfileRef) tea.Cmd {
	n, workspace, scope := p.graph.Nodes[p.cursor], p.workspace, p.scope
	return p.run(m, "角色版本", func(ctx context.Context, c *coreclient.Client) starGraphMsg {
		v, err := graphResolve(ctx, c, workspace, scope, ref)
		if err != nil {
			return starGraphMsg{err: err}
		}
		if n.Kind != v.Profile.Kind {
			return starGraphMsg{err: driver.ProfileConflict}
		}
		if action == "edit" || action == "copy" {
			if action == "edit" {
				scope = ref.Scope
			}
			return starGraphMsg{role: &starGraphRoleRequest{Action: action, Workspace: workspace, Scope: scope, NodeID: n.NodeID, Kind: n.Kind, Source: &v}}
		}
		n.ProfileRef = &ref
		if err := n.ValidateProfile(v.Profile); err != nil {
			return starGraphMsg{err: err}
		}
		return starGraphMsg{ref: ref}
	})
}

func (p *starGraph) bind(m *coreModel, req *starGraphRoleRequest, ref *driver.ProfileRef) tea.Cmd {
	if req == nil || req != p.role || !p.current(m) {
		return nil
	}
	p.role = nil
	if ref == nil {
		return nil
	}
	if !p.nodeSelected() || req.NodeID != p.graph.Nodes[p.cursor].NodeID || req.Workspace != p.workspace ||
		!ref.Valid() || req.Scope != ref.Scope || req.Action == "copy" && req.Source.Profile.ProfileID == ref.ProfileID ||
		req.Action == "edit" && req.Source.Profile.ProfileID != ref.ProfileID {
		p.notice = "角色回执与原操作不一致，请重新选择"
		return nil
	}
	return p.readRole(m, "bind", *ref)
}

func (p *starGraph) validate(m *coreModel) tea.Cmd {
	if err := p.graph.Validate(); err != nil {
		p.locate(err)
		return nil
	}
	if !m.client.Negotiated().Allows(localipc.ProfileGet) {
		p.notice = "图结构通过 · 无权限核对角色"
		return nil
	}
	workspace, scope, nodes := p.workspace, p.scope, p.graph.Nodes
	return p.run(m, "校验角色", func(ctx context.Context, c *coreclient.Client) starGraphMsg {
		cache := make(map[driver.ProfileRef]agentprofile.ProfileV1)
		for _, n := range nodes {
			if n.Kind == workflow.HumanGate {
				continue
			}
			ref := *n.ProfileRef
			role, ok := cache[ref]
			if !ok {
				v, err := graphResolve(ctx, c, workspace, scope, ref)
				if errors.Is(err, driver.ProfileConflict) {
					err = &workflow.ValidationError{NodeID: n.NodeID, Field: "profile_ref", Reason: "profile_conflict"}
				}
				if err != nil {
					return starGraphMsg{err: err}
				}
				role = v.Profile
				cache[ref] = role
			}
			if err := n.ValidateProfile(role); err != nil {
				return starGraphMsg{err: err}
			}
		}
		return starGraphMsg{}
	})
}

func (p *starGraph) chooseModel(m *coreModel) tea.Cmd {
	n, workspace, scope := p.graph.Nodes[p.cursor], p.workspace, p.scope
	if n.ProfileRef == nil {
		p.notice = "先按 R 绑定角色"
		return nil
	}
	return p.run(m, "节点模型", func(ctx context.Context, c *coreclient.Client) starGraphMsg {
		v, err := graphResolve(ctx, c, workspace, scope, *n.ProfileRef)
		if err != nil {
			return starGraphMsg{err: err}
		}
		if v.Profile.Kind != n.Kind || v.Profile.Binding.Slot != agentprofile.DefaultSlot {
			return starGraphMsg{note: "角色已固定模型或种类不符，按 E 可清空节点模型"}
		}
		rows := []string{""}
		params := localipc.ConfigCatalogParams{View: "saved"}
		seen := make(map[string]bool)
		for {
			result, err := c.ConfigCatalog(ctx, params)
			page := result.Catalog
			if err != nil || page.View != params.View || seen[page.NextCursor] {
				return starGraphMsg{note: "模型目录不可用，可按 E 填写完整引用"}
			}
			for _, item := range page.Items {
				if item.Enabled && workflow.ValidModel(item.Model) {
					rows = append(rows, item.Model)
				}
			}
			if page.NextCursor == "" {
				break
			}
			seen[page.NextCursor] = true
			params.Cursor = page.NextCursor
		}
		return starGraphMsg{models: rows}
	})
}
