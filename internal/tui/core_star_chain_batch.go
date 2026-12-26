package tui

import (
	"context"
	"os"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type chainRoleStep struct {
	profile                agentprofile.ProfileV1
	ref                    driver.ProfileRef
	reuse, saved, verified bool
}

type chainBatch struct {
	dir                       chainDirectory
	preset                    chainPreset
	roles                     []chainRoleStep
	graph                     localipc.WorkflowGetResult
	graphSaved, complete, run bool
	index                     int
	pending                   *chainWrite
	rejected                  string
}

// The step stays pinned until its write settles, including before the
// receipt has an ID. A new revision still writes the same physical role.
func (s *starChains) locksProfile(workspace string, target driver.ProfileRef) bool {
	b := s.batch
	if b == nil || b.pending == nil || b.pending.edit != nil {
		return false
	}
	ref := b.roles[b.index].ref
	if ref.Scope != target.Scope || ref.ProfileID != target.ProfileID {
		return false
	}
	if ref.Scope == driver.GlobalScope || sameStarsPath(b.dir.path, workspace) {
		return true
	}
	// The Agent's working directory may still use an alias of the resolved path.
	info, err := os.Stat(workspace)
	return err == nil && os.SameFile(b.dir.info, info)
}

func chainProfile(ctx context.Context, c *coreclient.Client, ws string, ref driver.ProfileRef) (agentprofile.ProfileV1, error) {
	v, err := c.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: ws, ProfileID: ref.ProfileID})
	if err != nil {
		return agentprofile.ProfileV1{}, err
	}
	if starDetailRef(v) != ref || v.Profile.State != agentprofile.Active {
		return agentprofile.ProfileV1{}, driver.ProfileConflict
	}
	return v.Profile, nil
}

// Permission suggestions only apply to the exact current route and roles.
// An ordinary hand-built graph keeps its original permission ceiling.
func chainSuggestions(ctx context.Context, c *coreclient.Client, ws string, v localipc.WorkflowGetResult) (map[string]string, error) {
	if c.Negotiated().Allows(localipc.ProfileGet) {
		for _, t := range chainPresets {
			refs := t.match(v)
			if refs == nil {
				continue
			}
			return t.intents(ctx, c, ws, refs)
		}
	}
	return make(map[string]string), nil
}

func (t chainPreset) intents(ctx context.Context, c *coreclient.Client, ws string, refs []driver.ProfileRef) (map[string]string, error) {
	choices := make(map[string]string)
	ids := append([]string{"coordinator"}, t.path...)
	for i, spec := range t.specs() {
		v, err := chainProfile(ctx, c, ws, refs[i])
		if err != nil {
			return nil, err
		}
		if !t.exact(spec, v) {
			continue
		}
		intent := localipc.WorkflowExecute
		if v.Mode == driver.Plan || v.Role == "explore" {
			intent = localipc.WorkflowPreferReadOnly
		}
		choices[ids[i]] = intent
	}
	return choices, nil
}

func findChains(ctx context.Context, c *coreclient.Client, ws string, t chainPreset) ([]localipc.WorkflowGetResult, error) {
	rows, err := chainList(ctx, c, ws, "")
	if err != nil {
		return nil, err
	}
	var matches []localipc.WorkflowGetResult
	for _, row := range rows {
		ref := workflow.Ref{Scope: row.Scope, WorkflowID: row.WorkflowID, Revision: row.Revision}
		v, err := readChain(ctx, c, ws, ref, "")
		if err != nil {
			return nil, err
		}
		refs := t.match(v)
		if refs == nil {
			continue
		}
		intents, err := t.intents(ctx, c, ws, refs)
		if err != nil {
			return nil, err
		}
		if len(intents) == len(refs) {
			matches = append(matches, v)
		}
	}
	return matches, nil
}

func (p *starChain) matchPreset(m *coreModel) tea.Cmd {
	if p.dir.check() != nil {
		p.note = "目录失效，请重选"
		return nil
	}
	t, ws := chainPresets[p.focus], p.dir.path
	return p.read(m, "跨页匹配生效图和角色", func(ctx context.Context, c *coreclient.Client) chainMsg {
		matches, err := findChains(ctx, c, ws, t)
		return chainMsg{err: err, apply: func(p *starChain, m *coreModel) tea.Cmd {
			p.preset, p.matches = t, matches
			p.show("matches")
			return nil
		}}
	})
}

// Read every physical layer below the proposed graph. Archived IDs are
// occupied, but only the first active and currently effective version wins.
func proposeChain(ctx context.Context, c *coreclient.Client, dir chainDirectory, scope driver.Scope, t chainPreset) (*chainBatch, error) {
	ws := dir.path
	used := make(map[string]bool)
	for _, layer := range []driver.Scope{"", scope} {
		rows, err := chainList(ctx, c, ws, layer)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if layer != "" && r.State == workflow.Active && !used[r.WorkflowID] {
				return nil, localipc.Error{Code: localipc.CodeWorkflowConflict}
			}
			used[r.WorkflowID] = true
		}
	}
	graphID := chainID(t.name, used)
	occupied := make(map[string]bool)
	live, err := readStarProfiles(ctx, c, ws, "")
	if err != nil {
		return nil, err
	}
	layers := graphLayers(scope)
	winners := make(map[string]driver.ProfileRef)
	for _, layer := range layers {
		rows, err := readStarProfiles(ctx, c, ws, layer)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			occupied[r.ProfileID] = true
			if r.State == agentprofile.Active && winners[r.ProfileID].Scope == "" {
				winners[r.ProfileID] = starSummaryRef(r)
			}
		}
	}
	specs := t.specs()
	matches := make([][]chainRoleStep, len(specs))
	for _, r := range live {
		occupied[r.ProfileID] = true
		winner := winners[r.ProfileID]
		delete(winners, r.ProfileID)
		if !slices.Contains(layers, r.Scope) {
			continue
		}
		if winner != starSummaryRef(r) {
			return nil, driver.ProfileConflict
		}
		role, err := chainProfile(ctx, c, ws, winner)
		if err != nil {
			return nil, err
		}
		if role.Binding.Slot != agentprofile.DefaultSlot || len(role.Fallbacks) != 0 {
			continue
		}
		for i, s := range specs {
			if t.exact(s, role) {
				matches[i] = append(matches[i], chainRoleStep{profile: role, ref: winner, reuse: true})
			}
		}
	}
	if len(winners) != 0 {
		return nil, driver.ProfileConflict
	}
	b := &chainBatch{dir: dir, preset: t}
	var refs []driver.ProfileRef
	for i, s := range specs {
		var step chainRoleStep
		if len(matches[i]) == 1 {
			step = matches[i][0]
		} else {
			id := chainID(s.names[0], occupied)
			occupied[id] = true
			step.profile = t.profile(s, id)
			step.ref, err = step.profile.Ref(scope)
			if err != nil {
				return nil, err
			}
		}
		b.roles = append(b.roles, step)
		refs = append(refs, step.ref)
	}
	g := t.graph(graphID, t.name, refs)
	if err := g.Validate(); err != nil {
		return nil, err
	}
	ref, err := g.Ref(scope)
	b.graph = localipc.WorkflowGetResult{Scope: scope, Revision: ref.Revision, Workflow: g}
	return b, err
}

func (p *starChain) propose(m *coreModel, scope driver.Scope) tea.Cmd {
	if !m.cfg.Persistent || !p.client.Negotiated().Allows(localipc.WorkflowSave) {
		p.note = "临时模式或授权不足，只能使用生效图"
		return nil
	}
	if p.batch != nil && !p.batch.complete {
		p.note = "已有分步操作，按 B 逐项核实或放弃剩余步骤"
		return nil
	}
	dir, t := p.dir, p.preset
	if dir.check() != nil {
		p.note = "目录失效，请重选"
		return nil
	}
	return p.read(m, "核对保存范围和角色", func(ctx context.Context, c *coreclient.Client) chainMsg {
		b, err := proposeChain(ctx, c, dir, scope, t)
		return chainMsg{err: err, apply: func(p *starChain, m *coreModel) tea.Cmd {
			p.show("propose")
			p.proposal, p.detail = b, b.graph
			p.useDraft(b.graph, nil)
			return nil
		}}
	})
}

func (p *starChain) beginBatch(m *coreModel, run bool) tea.Cmd {
	b := p.proposal
	if p.page == "batch" {
		b = p.batch
	}
	if b.pending != nil || b.complete || p.graph != nil && p.graph.locked() || m.starProfiles.pending != nil {
		p.note = "请先核实星链或角色的原请求"
		return nil
	}
	if !p.current(m) || !m.cfg.Persistent || !m.client.Negotiated().Allows(localipc.WorkflowSave) || b.dir.check() != nil || !sameStarsPath(b.dir.path, p.dir.path) {
		p.note = "请回原目录并核对持久 Core 和模板权限"
		return nil
	}
	if run && (p.draft == nil || !p.draft.hasTask()) {
		p.note = "先按 T 填写任务"
		return nil
	}
	p.show("batch")
	p.batch = b
	b.run, b.index, b.rejected = run, 0, ""
	for i := range b.roles {
		b.roles[i].verified = false
	}
	return p.nextStep(m)
}

// Every step returns to the Bubble Tea loop before the next write. Closing
// stops the sequence. Resume rechecks committed steps, never recreates them.
func (p *starChain) nextStep(m *coreModel) tea.Cmd {
	b := p.batch
	if b.graph.Scope == driver.ProjectScope {
		if reason := m.terminalWorkspaceBlock(b.dir.path); reason != "" {
			p.note = reason
			return nil
		}
	}
	if !p.current(m) || p.client.Disconnected() || b.dir.check() != nil || !sameStarsPath(b.dir.path, p.dir.path) {
		p.note = "目录或连接已变，后续步骤已停止"
		return nil
	}
	if b.pending != nil {
		return nil
	}
	if b.index < len(b.roles) {
		role := b.roles[b.index]
		if role.reuse || role.saved {
			return p.verifyStep(m, true)
		}
		params := localipc.ProfileSaveParams{Workspace: b.dir.path, Scope: role.ref.Scope, ProfileID: role.ref.ProfileID, Profile: role.profile, ExpectedRevision: localipc.ProfileAbsent}
		b.pending = &chainWrite{batch: b}
		return p.run(m, "保存角色 "+role.ref.ProfileID, b.pending, false, func(ctx context.Context, c *coreclient.Client) chainMsg {
			receipt, err := c.ProfileSaveOnce(ctx, params)
			return chainMsg{receipt: receipt, err: err}
		})
	}
	if b.graphSaved {
		return p.verifyStep(m, true)
	}
	g := b.graph
	edit, err := p.client.PrepareWorkflowEdit(localipc.WorkflowSave, localipc.WorkflowSaveParams{
		Workspace: b.dir.path, Scope: g.Scope, WorkflowID: g.Workflow.WorkflowID, Workflow: g.Workflow, ExpectedRevision: localipc.WorkflowAbsent})
	if err != nil {
		p.note = "未创建星链 · " + chainError(err)
		return nil
	}
	b.pending = &chainWrite{batch: b, edit: edit}
	return p.run(m, "保存星链", b.pending, false, func(ctx context.Context, _ *coreclient.Client) chainMsg {
		_, err := edit.WriteOnce(ctx)
		return chainMsg{err: err}
	})
}

func (p *starChain) verifyStep(m *coreModel, advance bool) tea.Cmd {
	b := p.batch
	ws, index := b.dir.path, b.index
	if b.dir.check() != nil {
		p.note = "原目录失效，回执已保留，未继续"
		return nil
	}
	if index < len(b.roles) {
		ref := b.roles[index].ref
		return p.read(m, "回读角色 "+ref.ProfileID, func(ctx context.Context, c *coreclient.Client) chainMsg {
			_, err := chainProfile(ctx, c, ws, ref)
			return chainMsg{err: err, apply: func(p *starChain, m *coreModel) tea.Cmd {
				b.roles[index].verified = true
				if !advance {
					p.note = "已核实这一步，未继续写入或启动"
					return nil
				}
				b.index++
				return p.nextStep(m)
			}}
		})
	}
	ref := chainRef(b.graph)
	return p.read(m, "回读原层和当前生效图", func(ctx context.Context, c *coreclient.Client) chainMsg {
		for _, scope := range []driver.Scope{ref.Scope, ""} {
			v, err := readChain(ctx, c, ws, ref, scope)
			if err != nil {
				return chainMsg{err: err}
			}
			if v.Diagnostic != nil {
				return chainMsg{err: driver.ProfileConflict}
			}
		}
		return chainMsg{apply: func(p *starChain, m *coreModel) tea.Cmd {
			b.complete = true
			if !advance || !sameStarsPath(p.dir.path, ws) {
				p.note = "已核实创建结果，未启动"
				return nil
			}
			return p.inspect(m, ref, "", "prepare")
		}}
	})
}
