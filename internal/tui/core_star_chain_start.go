package tui

import (
	"context"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type chainTarget struct {
	workspace string
	ref       workflow.Ref
}

type chainDraft struct {
	seed          starSeed
	task, model   string
	share, strict bool
	intents       map[string]string
}

func (d *chainDraft) hasTask() bool {
	return strings.TrimSpace(d.task) != "" && len(d.task) <= localipc.MaxInputBytes && !starUnsafe(d.task, true) && !starSensitive(d.task)
}

func (p *starChain) target() chainTarget { return chainTarget{p.dir.path, chainRef(p.detail)} }

func (p *starChain) useDraft(v localipc.WorkflowGetResult, intents map[string]string) {
	p.detail = v
	target := p.target()
	d := p.drafts[target]
	if d == nil {
		d = &chainDraft{}
		p.drafts[target] = d
	}
	if d.intents == nil {
		d.intents = intents
	}
	p.draft = d
	p.invalidate()
}

func (p *starChain) invalidate() {
	p.armed = false
	p.reviewedSeed = starSeed{}
	p.reviewed = localipc.WorkflowStartParams{}
	p.report = localipc.WorkflowPreflightResult{}
}

func (p *starChain) prepare(m *coreModel, v localipc.WorkflowGetResult, intents map[string]string) tea.Cmd {
	p.show("prepare")
	p.useDraft(v, intents)
	p.selection = -1
	return p.preflight(m)
}

func (p *starChain) roles() []workflow.Node {
	var roles []workflow.Node
	for _, n := range p.detail.Workflow.Nodes {
		if n.Kind == workflow.Star {
			roles = append(roles, n)
		}
	}
	for _, n := range p.detail.Workflow.Nodes {
		if n.Kind == workflow.Planet {
			roles = append(roles, n)
		}
	}
	return roles
}

var chainIntents = []string{"", localipc.WorkflowStrictReadOnly, localipc.WorkflowPreferReadOnly, localipc.WorkflowExecute}

func (p *starChain) changeIntent(back bool) {
	p.selection = max(0, p.selection)
	n := p.roles()[p.selection]
	p.draft.intents[n.NodeID] = connectCycle(chainIntents, p.draft.intents[n.NodeID], back)
	p.invalidate()
}

// A single construction point for saved graphs, preset copies and similar
// tasks. Keep seed upload separate from read-only preflight.
func (p *starChain) startParams() localipc.WorkflowStartParams {
	d := p.draft
	params := localipc.WorkflowStartParams{Workspace: p.dir.path, Ref: chainRef(p.detail), Input: d.task, PromptLanguage: p.language,
		MainModel: d.model, StrictAcceptance: d.strict, ShareTaskReports: d.share}
	for _, n := range p.detail.Workflow.Nodes {
		if intent := d.intents[n.NodeID]; intent != "" {
			params.PermissionIntents = append(params.PermissionIntents, localipc.WorkflowPermissionIntent{NodeID: n.NodeID, Intent: intent})
		}
		if n.Kind == workflow.Planet && slices.ContainsFunc(n.Outputs, func(port workflow.Port) bool { return port.Modality == agentprofile.Image }) {
			params.MediaOutput = true
		}
	}
	params.ReviewSharing = !d.share && len(params.PermissionIntents) == 0
	if plan := p.report.PermissionPlan; plan != nil {
		params.AcceptedPermissionDigest = plan.Digest
	}
	return params
}

func chainPreflightParams(params localipc.WorkflowStartParams) localipc.WorkflowPreflightParams {
	return localipc.WorkflowPreflightParams{Workspace: params.Workspace, Ref: params.Ref, MainModel: params.MainModel,
		PermissionIntents: params.PermissionIntents, ShareTaskReports: params.ShareTaskReports,
		ReviewSharing: params.ReviewSharing, IncludeBudget: true, PromptLanguage: params.PromptLanguage}
}

func (p *starChain) preflight(m *coreModel) tea.Cmd {
	p.invalidate()
	p.scroll = 0
	if p.dir.check() != nil {
		p.note = "目录失效 · W 重选"
		return nil
	}
	if !p.client.Negotiated().Allows(localipc.WorkflowPreflight) {
		p.note = "当前连接没有星链预检权限"
		return nil
	}
	params, seed := p.startParams(), p.draft.seed
	req := chainPreflightParams(params)
	return p.read(m, "逐节点预检（不调用模型）", func(ctx context.Context, c *coreclient.Client) chainMsg {
		if _, err := seed.read(); err != nil {
			return chainMsg{err: err}
		}
		v, err := c.WorkflowPreflight(ctx, req)
		return chainMsg{err: err, apply: func(p *starChain, m *coreModel) tea.Cmd {
			if seed != p.draft.seed || !reflect.DeepEqual(params, p.startParams()) || !chainReportMatches(p.detail, v, params) {
				p.note = "预检不完整或目标已变化，按 R 重检"
				return nil
			}
			p.report = v
			p.reviewedSeed = seed
			p.reviewed = p.startParams()
			if p.blocked() {
				p.note = "存在阻断节点，查看原因后按 R 重检"
				return nil
			}
			p.note = "预检完成 · 核对任务、权限与费用后按 Enter"
			if b := p.batch; b != nil && b.complete && b.run && chainRef(b.graph) == params.Ref && sameStarsPath(b.dir.path, params.Workspace) {
				b.run = false
				return p.review(m)
			}
			return nil
		}}
	})
}

// The IPC codec validates the plan against its own rows. Here bind every row
// (including human gates) to the graph that was shown to the user.
func chainReportMatches(g localipc.WorkflowGetResult, v localipc.WorkflowPreflightResult, params localipc.WorkflowStartParams) bool {
	if chainRef(g) != params.Ref || v.Ref != params.Ref || len(v.Nodes) != len(g.Workflow.Nodes) {
		return false
	}
	seen := make(map[string]bool)
	blocked := false
	for _, r := range v.Nodes {
		i := graphNodeIndex(g.Workflow, r.NodeID)
		if i < 0 || seen[r.NodeID] {
			return false
		}
		seen[r.NodeID] = true
		kind := g.Workflow.Nodes[i].Kind
		if r.State == "blocked" {
			blocked = true
			continue
		}
		if (r.Reason == "human_approval_required") != (kind == workflow.HumanGate) || (r.State == "allowed") != (kind == workflow.Star) {
			return false
		}
	}
	if blocked {
		return v.PermissionPlan == nil
	}
	plan := v.PermissionPlan
	return plan != nil && plan.ShareTaskReports == params.ShareTaskReports && plan.Digest != ""
}

func (p *starChain) blocked() bool {
	return p.report.PermissionPlan == nil || slices.ContainsFunc(p.report.Nodes, func(n localipc.WorkflowNodePreflight) bool { return n.State == "blocked" })
}

func (p *starChain) chooseModel(m *coreModel) tea.Cmd {
	ws, ref := p.dir.path, *p.roles()[0].ProfileRef
	return p.read(m, "读取本次主模型", func(ctx context.Context, c *coreclient.Client) chainMsg {
		role, err := chainProfile(ctx, c, ws, ref)
		if err != nil {
			return chainMsg{err: err}
		}
		if role.Binding.Slot != agentprofile.DefaultSlot {
			return chainMsg{apply: func(p *starChain, m *coreModel) tea.Cmd {
				p.note = "恒星已固定模型，沿用角色绑定"
				return nil
			}}
		}
		rows := []string{""}
		req := localipc.ConfigCatalogParams{View: "running"}
		seen := make(map[string]bool)
		for c.Negotiated().Allows(localipc.ConfigCatalog) {
			v, err := c.ConfigCatalog(ctx, req)
			if err != nil || v.Catalog.View != req.View || seen[v.Catalog.NextCursor] {
				break
			}
			for _, item := range v.Catalog.Items {
				if item.Enabled && workflow.ValidModel(item.Model) && !starUnsafe(item.Model, false) && !starSensitive(item.Model) {
					rows = append(rows, item.Model)
				}
			}
			if v.Catalog.NextCursor == "" {
				break
			}
			seen[v.Catalog.NextCursor] = true
			req.Cursor = v.Catalog.NextCursor
		}
		return chainMsg{apply: func(p *starChain, m *coreModel) tea.Cmd {
			p.show("models")
			p.models, p.focus = rows, max(0, slices.Index(rows, p.draft.model))
			return nil
		}}
	})
}

func (p *starChain) review(m *coreModel) tea.Cmd {
	if p.existing(p.target()) {
		return nil
	}
	if !p.draft.hasTask() {
		p.note = "先按 T 填写本次任务，勿含凭据"
		return nil
	}
	if problem := p.mediaIssue(m); problem != "" {
		p.note = problem
		return nil
	}
	if p.blocked() || p.draft.seed != p.reviewedSeed || !reflect.DeepEqual(p.reviewed, p.startParams()) {
		if p.report.Ref.Valid() {
			p.note = "存在阻断或目标已变化，按 R 重检"
			return nil
		}
		return p.preflight(m)
	}
	p.show("confirm")
	return nil
}

func (p *starChain) launch(m *coreModel) tea.Cmd {
	if p.existing(p.target()) {
		return nil
	}
	params := p.startParams()
	if !p.current(m) || p.client.Disconnected() || p.dir.check() != nil || !p.draft.hasTask() || p.blocked() ||
		p.draft.seed != p.reviewedSeed || !reflect.DeepEqual(p.reviewed, params) || !chainReportMatches(p.detail, p.report, params) || p.mediaIssue(m) != "" {
		p.show("prepare")
		p.invalidate()
		p.note = "授权、任务或目录已变，按 R 重检"
		return nil
	}
	return p.start(m, params)
}

// Reserve the exact target before scheduling any I/O. A successful receipt
// remains available even when following the new tree immediately fails.
func (p *starChain) start(m *coreModel, params localipc.WorkflowStartParams) tea.Cmd {
	if p.existing(chainTarget{params.Workspace, params.Ref}) {
		return nil
	}
	if reason := m.terminalWorkspaceBlock(params.Workspace); reason != "" {
		p.show("prepare")
		p.invalidate()
		p.note = reason
		return nil
	}
	if params.MediaOutput || p.draft.seed.path != "" {
		return p.prepareMediaStart(m, params)
	}
	attempt, err := m.client.PrepareWorkflowStart(params)
	if err != nil {
		p.note = "未启动 · " + chainError(err)
		return nil
	}
	launch := p.reserveLaunch(false)
	launch.attempt = attempt
	launch.write = &chainWrite{launch: launch}
	return p.submitLaunch(m, launch, m.client)
}

func (p *starChain) reserveLaunch(media bool) *chainLaunch {
	launch := &chainLaunch{target: p.target(), name: p.detail.Workflow.DisplayName, media: media, profiles: p.client.Negotiated().Supports(localipc.GroupProfiles)}
	p.launches = append([]*chainLaunch{launch}, p.launches...)
	p.show("receipt")
	return launch
}

func (p *starChain) submitLaunch(m *coreModel, launch *chainLaunch, c *coreclient.Client) tea.Cmd {
	return p.run(m, "启动并等待原回执", launch.write, false, func(ctx context.Context, _ *coreclient.Client) chainMsg {
		if launch.media {
			defer c.Close()
		}
		v, err := launch.attempt.StartOnce(ctx)
		return chainMsg{started: v, err: err}
	})
}
