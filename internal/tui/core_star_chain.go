package tui

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// The library outlives a panel. Neither switching workspaces nor closing the
// workbench discards unresolved commands or lends a task the Agent composer.
type starChains struct {
	panel    *starChain
	dir      chainDirectory
	scope    driver.Scope
	drafts   map[chainTarget]*chainDraft
	launches []*chainLaunch
	batch    *chainBatch
	graph    *starGraph
}

func (s *starChains) pendingCount() int {
	n := 0
	for _, l := range s.launches {
		if l.started.TreeID == "" {
			n++
		}
	}
	if s.batch != nil && s.batch.pending != nil {
		n++
	}
	if s.graph != nil && s.graph.locked() {
		n++
	}
	return n
}

type starChain struct {
	*starChains
	language                            promptlang.Language
	client                              *coreclient.Client
	gen                                 uint64
	host                                string
	job                                 *chainJob
	page, note, filter, field           string
	editor                              *coreAnswerEditor
	help, armed, archived               bool
	focus, scroll, listFocus, selection int
	rows, shown                         []localipc.WorkflowSummary
	dirs                                []chainDirectory
	directoryBack                       string
	detail                              localipc.WorkflowGetResult
	draft                               *chainDraft
	models                              []string
	report                              localipc.WorkflowPreflightResult
	reviewed                            localipc.WorkflowStartParams
	reviewedSeed                        starSeed
	preset                              chainPreset
	matches                             []localipc.WorkflowGetResult
	proposal                            *chainBatch
}

type chainJob struct {
	name   string
	stop   context.CancelFunc
	write  *chainWrite
	lookup bool
}

type chainMsg struct {
	media   *starMediaStart
	job     *chainJob
	err     error
	apply   func(*starChain, *coreModel) tea.Cmd
	receipt coreclient.ProfileReceipt
	started localipc.StartTurnResult
}

func (p *starChain) current(m *coreModel) bool {
	return p == m.stars.chains.panel && m.stars.open && p.client == m.client && p.gen == m.gen && p.host == m.cfg.Workspace
}

func (p *starChain) accessible(m *coreModel) bool {
	ack := m.client.Negotiated()
	return p.current(m) && ack.Allows(localipc.WorkflowGet) && (p.page != "batch" || ack.Allows(localipc.ProfileGet))
}

func (s *starChains) close() {
	if p := s.panel; p != nil {
		p.stop()
		if p.field == "task" && p.editor != nil && !starSensitive(p.editor.text) {
			p.draft.task = p.editor.text
		}
		if s.batch != nil {
			s.batch.run = false
		}
		if p.page == "graph" {
			s.graph.close()
		}
		s.panel = nil
	}
}

func (p *starChain) stop() {
	if p.job != nil && p.job.write == nil {
		p.job.stop()
	}
	p.job = nil
}

func (p *starChain) show(page string) {
	p.stop()
	p.page, p.focus, p.scroll, p.note, p.help, p.armed, p.editor, p.field = page, 0, 0, "", false, false, nil, ""
}

func (p *starChain) run(m *coreModel, name string, write *chainWrite, lookup bool, fn func(context.Context, *coreclient.Client) chainMsg) tea.Cmd {
	ctx, stop := context.WithTimeout(m.ctx, 45*time.Second)
	job, c := &chainJob{name: name, stop: stop, write: write, lookup: lookup}, m.client
	p.job, p.note, p.armed = job, "", false
	if write != nil {
		write.busy = true
	}
	return func() tea.Msg {
		defer stop()
		v := fn(ctx, c)
		v.job = job
		return v
	}
}

func (p *starChain) read(m *coreModel, name string, fn func(context.Context, *coreclient.Client) chainMsg) tea.Cmd {
	return p.run(m, name, nil, false, fn)
}

func (m *coreModel) receiveChain(v chainMsg) tea.Cmd {
	p := m.stars.chains.panel
	job := v.job
	if job.write != nil {
		job.write.busy = false
		// ProfileSaveOnce assigns its ID inside the call. Preserve just the
		// lookup token on a late reply. It cannot settle an abandoned step.
		if v.receipt.Query().RequestID != "" {
			job.write.profile = v.receipt
		}
	}
	active := p != nil && p.job == job && p.current(m) && m.starProfiles.panel == nil
	if v.media != nil && (!active || v.err != nil) {
		_ = v.media.client.Close()
	}
	if !active {
		return nil
	}
	p.job = nil
	if v.media != nil && v.err == nil {
		return p.nextMedia(m, v.media)
	}
	if job.write != nil {
		return p.written(m, v)
	}
	if v.err != nil {
		if v.media != nil {
			p.invalidate()
		}
		p.note = job.name + "失败 · " + chainError(v.err)
		return nil
	}
	return v.apply(p, m)
}

func chainError(err error) string {
	switch coreErrorCode(err) {
	case localipc.CodeInvalidMedia:
		return "种子已变或格式、大小、时长不符，按 A 重选原件"
	case localipc.CodeInstanceChanged:
		return "Core 实例已变，请重新连接"
	case "workflow_conflict", "profile_conflict", "not_found":
		return "版本已变、被遮蔽或不存在，请重选"
	case "permission_escalation":
		return "权限或模型已变，重新预检"
	case "unsupported_command":
		return "授权不足或临时模式不支持"
	case "invalid_workspace", "worktree_cleaned", "worktree_unavailable":
		return "目录失效，请按 W 重选"
	case "":
		if errors.Is(err, driver.ProfileConflict) {
			return "角色版本失效，请重新核对"
		}
		return "请核对目录、连接与授权"
	}
	return coreErrorCode(err)
}

func (m *coreModel) openChain(row *localipc.WorkflowSessionSummary) tea.Cmd {
	s := &m.stars
	s.leave()
	m.motion.openPanel()
	lib := &s.chains
	if lib.drafts == nil {
		lib.drafts = make(map[chainTarget]*chainDraft)
	}
	p := &starChain{starChains: lib, client: m.client, gen: m.gen, host: m.cfg.Workspace, page: "list", language: m.promptLanguage()}
	lib.panel = p
	if row != nil {
		if row.WorkflowRef == nil || !row.WorkflowRef.Valid() {
			return p.sourceTask(m, *row)
		}
		lib.dir = chainDirectory{path: row.Workspace, label: "来源项目", branch: row.Branch, worktree: row.WorktreeID != "", cleaned: row.WorktreeState == "cleaned"}
	} else if lib.dir.path == "" {
		lib.dir = chainDirectory{path: m.cfg.Workspace, label: "当前项目"}
	}
	if row == nil && p.resumeGraph(m) {
		return nil
	}
	if row == nil && lib.batch != nil && lib.batch.pending != nil {
		p.show("batch")
		return nil
	}
	if row == nil {
		for i, w := range lib.launches {
			if w.started.TreeID == "" {
				p.show("receipt")
				p.focus = i
				return nil
			}
		}
	}
	dir, err := lib.dir.resolve()
	if err != nil {
		p.note = "目录不可用 · W 重选，不会改投其他目录"
		return nil
	}
	lib.dir = dir
	if row != nil {
		return p.inspect(m, *row.WorkflowRef, "", "prepare")
	}
	return p.load(m)
}

func (m *coreModel) prepareSimilar() tea.Cmd {
	s := &m.stars
	row := s.current()
	if s.watch != nil {
		if !m.starsGraphCurrent() {
			s.note = "请先按 R 核对执行图"
			return nil
		}
		row = s.watch.row
	} else if !m.starsRowReady() {
		s.note = "请先按 R 核对任务"
		return nil
	}
	if (row.WorkflowRef == nil || !row.WorkflowRef.Valid()) && (s.watch == nil || row.WorkspaceKey != "") {
		s.note = "没有可核实的星链版本，请按 2 重选"
		return nil
	}
	return m.openChain(&row)
}

// A tree opened from the Agent has no library row. Only the sanitized
// session index may supply its source. Do not infer an ID from a title.
func (p *starChain) sourceTask(m *coreModel, row localipc.WorkflowSessionSummary) tea.Cmd {
	return p.read(m, "核实来源任务", func(ctx context.Context, c *coreclient.Client) chainMsg {
		for _, view := range starsViews {
			q := localipc.ListWorkflowSessionsParams{View: view, Limit: localipc.WorkspaceIndexLimit}
			for {
				page, err := c.ListWorkflowSessions(ctx, q)
				if err != nil {
					return chainMsg{err: err}
				}
				for _, r := range page.WorkflowSessions {
					if r.TreeID == row.TreeID && sameStarsPath(r.Workspace, row.Workspace) && r.HeadSeq >= row.HeadSeq && r.WorkflowRef != nil && r.WorkflowRef.Valid() {
						return chainMsg{apply: func(_ *starChain, m *coreModel) tea.Cmd { return m.openChain(&r) }}
					}
				}
				if page.NextAfterID == "" || page.NextAfterID >= row.TreeID {
					break
				}
				q.AfterID = page.NextAfterID
			}
		}
		return chainMsg{err: localipc.Error{Code: localipc.CodeNotFound}}
	})
}

func chainList(ctx context.Context, c *coreclient.Client, workspace string, scope driver.Scope) ([]localipc.WorkflowSummary, error) {
	params := localipc.WorkflowsListParams{Workspace: workspace, Scope: scope, Limit: localipc.WorkflowsListLimit}
	var rows []localipc.WorkflowSummary
	for {
		page, err := c.WorkflowsList(ctx, params)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page.Workflows...)
		if !page.Truncated {
			return rows, nil
		}
		if page.NextAfterID <= params.AfterID {
			return nil, localipc.Error{Code: localipc.CodeProtocolError}
		}
		params.AfterID = page.NextAfterID
	}
}

func (p *starChain) load(m *coreModel) tea.Cmd {
	p.show("list")
	p.rows, p.shown, p.detail, p.proposal, p.draft = nil, nil, localipc.WorkflowGetResult{}, nil, nil
	dir, scope := p.dir, p.scope
	if !m.client.Negotiated().Allows(localipc.WorkflowsList) {
		p.note = starsUnavailable
		return nil
	}
	if dir.check() != nil {
		p.note = "目录失效 · W 重选"
		return nil
	}
	return p.read(m, "读取星链", func(ctx context.Context, c *coreclient.Client) chainMsg {
		rows, err := chainList(ctx, c, dir.path, scope)
		return chainMsg{err: err, apply: func(p *starChain, m *coreModel) tea.Cmd {
			p.rows = rows
			p.filterRows()
			return nil
		}}
	})
}

func (p *starChain) filterRows() {
	p.shown = nil
	for _, r := range p.rows {
		if p.archived && r.State != workflow.Archived || !strings.Contains(strings.ToLower(r.DisplayName+" "+r.WorkflowID), strings.ToLower(p.filter)) {
			continue
		}
		p.shown = append(p.shown, r)
	}
	p.listFocus = max(0, min(p.listFocus, len(p.shown)-1))
}

func readChain(ctx context.Context, c *coreclient.Client, workspace string, ref workflow.Ref, scope driver.Scope) (localipc.WorkflowGetResult, error) {
	v, err := c.WorkflowGet(ctx, localipc.WorkflowGetParams{Workspace: workspace, Scope: scope, WorkflowID: ref.WorkflowID})
	if err == nil && (chainRef(v) != ref || scope == "" && v.Workflow.State != workflow.Active) {
		err = localipc.Error{Code: localipc.CodeWorkflowConflict}
	}
	// Physical declarations may be intentionally opened for repair. Only
	// a complete executable graph can feed the launch form.
	if err == nil && scope == "" && v.Diagnostic == nil && v.Workflow.Validate() != nil {
		err = localipc.Error{Code: localipc.CodeWorkflowInvalid}
	}
	return v, err
}

func (p *starChain) inspect(m *coreModel, ref workflow.Ref, scope driver.Scope, action string) tea.Cmd {
	dir := p.dir
	prepare := action == "prepare"
	if dir.check() != nil {
		p.note = "目录失效 · W 重选"
		return nil
	}
	if prepare && p.existing(chainTarget{dir.path, ref}) {
		return nil
	}
	return p.read(m, "核对星链", func(ctx context.Context, c *coreclient.Client) chainMsg {
		v, err := readChain(ctx, c, dir.path, ref, scope)
		var intents map[string]string
		if err == nil && prepare && v.Diagnostic == nil {
			intents, err = chainSuggestions(ctx, c, dir.path, v)
		}
		return chainMsg{err: err, apply: func(p *starChain, m *coreModel) tea.Cmd {
			p.show("detail")
			p.detail = v
			if action == "edit" {
				return p.editGraph(m, &p.detail, false)
			}
			if prepare {
				if v.Diagnostic != nil {
					p.note = "角色或图未生效，按 E 编辑原层"
					return nil
				}
				return p.prepare(m, v, intents)
			}
			return nil
		}}
	})
}

func (p *starChain) directories(m *coreModel) tea.Cmd {
	config, host := m.cfg.ConfigDir, m.cfg.Workspace
	p.directoryBack = p.page
	return p.read(m, "读取项目和工作树", func(ctx context.Context, c *coreclient.Client) chainMsg {
		dirs, note := chainDirectories(ctx, c, config, host)
		return chainMsg{apply: func(p *starChain, m *coreModel) tea.Cmd {
			p.show("dirs")
			p.dirs, p.note = dirs, note
			p.focus = max(0, slices.IndexFunc(dirs, func(d chainDirectory) bool { return sameStarsPath(d.path, p.dir.path) }))
			return nil
		}}
	})
}

func (p *starChain) selectDirectory(m *coreModel, d chainDirectory) tea.Cmd {
	if d.global && d.info == nil {
		if !m.cfg.Persistent || m.client.Negotiated().Mode == localipc.ModeEphemeral {
			p.note = "临时模式不能创建目录"
			return nil
		}
		if p.page != "createDir" {
			p.page, p.scroll, p.armed = "createDir", 0, false
			return nil
		}
		v, err := chainGlobal(m.cfg.ConfigDir, d.path)
		if err != nil {
			p.note = "目录不可创建，核对路径、权限与安装目录"
			return nil
		}
		d = v
	}
	dir, err := d.resolve()
	if err != nil {
		p.note = "目录失效或工作树已清理，请重新选择"
		return nil
	}
	p.dir = dir
	p.listFocus = 0
	if p.directoryBack == "prepare" || p.directoryBack == "detail" {
		ref := chainRef(p.detail)
		p.show("list")
		p.shown, p.rows, p.draft = nil, nil, nil
		return p.inspect(m, ref, "", p.directoryBack)
	}
	return p.load(m)
}

// A similar task can open another project's preparation page while a
// previous edit is hidden. Keep that edit until saved or discarded.
func (p *starChain) resumeGraph(m *coreModel) bool {
	g := p.graph
	if g == nil || !g.locked() && !g.dirty() {
		return false
	}
	g.resume(m)
	p.show("graph")
	if !g.locked() {
		g.notice = "已恢复未保存的草稿 · " + g.workspace
	}
	return true
}

func (p *starChain) editGraph(m *coreModel, source *localipc.WorkflowGetResult, basic bool) tea.Cmd {
	if !m.cfg.Persistent || !m.client.Negotiated().Allows(localipc.WorkflowSave) {
		p.note = "临时模式或当前授权不可编辑星链"
		return nil
	}
	if p.batch != nil && p.batch.pending != nil {
		p.note = "先按 B 核实预设写入"
		return nil
	}
	if p.resumeGraph(m) {
		return nil
	}
	if p.dir.check() != nil {
		p.note = "目录失效 · W 重选"
		return nil
	}
	p.graph = newStarGraph(m, p.dir.path, cmp.Or(p.scope, driver.GlobalScope), source, basic)
	p.show("graph")
	return nil
}

func (p *starChain) graphAfter(m *coreModel, cmd tea.Cmd) tea.Cmd {
	g := p.graph
	if g.role != nil {
		return tea.Batch(cmd, m.openGraphProfile(g))
	}
	if saved := g.takeSaved(); saved != nil {
		p.scope = saved.Scope
	}
	if g.closed {
		if !g.locked() {
			p.graph = nil
		}
		return p.load(m)
	}
	return cmd
}

func (m *coreModel) receiveChainGraph(v starGraphMsg) tea.Cmd {
	p := m.stars.chains.panel
	if p == nil || p.page != "graph" || !p.current(m) {
		return nil
	}
	if cmd, ok := p.graph.update(m, v); ok {
		return p.graphAfter(m, cmd)
	}
	return nil
}
