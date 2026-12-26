package tui

import (
	"context"
	"errors"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type graphJob struct {
	panel *starGraph
	name  string
	stop  context.CancelFunc
}

type starGraphMsg struct {
	job                 *graphJob
	err                 error
	note                string
	roles               []localipc.ProfileSummary
	role                *starGraphRoleRequest
	models              []string
	ref                 driver.ProfileRef
	receipt             localipc.WorkflowWriteReceipt
	physical, effective *localipc.WorkflowGetResult
}

func (p *starGraph) current(m *coreModel) bool {
	return !p.closed && p.client == m.client && p.gen == m.gen && p.hostWorkspace == m.cfg.Workspace
}

func (p *starGraph) locked() bool { return p.edit != nil }

func (p *starGraph) takeSaved() *localipc.WorkflowWriteReceipt {
	v := p.saved
	p.saved = nil
	return v
}

func (p *starGraph) close() {
	if p.job != nil {
		if p.job.name != "写入" {
			p.job.stop()
		}
		p.job = nil
	}
	p.root()
	p.closed, p.role, p.notice = true, nil, ""
}

func (p *starGraph) resume(m *coreModel) {
	p.close()
	p.closed, p.client, p.gen, p.hostWorkspace = false, m.client, m.gen, m.cfg.Workspace
}

func (p *starGraph) run(m *coreModel, name string, fn func(context.Context, *coreclient.Client) starGraphMsg) tea.Cmd {
	ctx, stop := context.WithTimeout(m.ctx, 45*time.Second)
	job, c := &graphJob{panel: p, name: name, stop: stop}, m.client
	p.job, p.notice, p.scroll = job, "", 0
	return func() tea.Msg {
		defer stop()
		msg := fn(ctx, c)
		msg.job = job
		return msg
	}
}

func (p *starGraph) update(m *coreModel, msg tea.Msg) (tea.Cmd, bool) {
	v, ok := msg.(starGraphMsg)
	if !ok || v.job == nil || v.job.panel != p {
		return nil, false
	}
	if v.job != p.job {
		return nil, true
	}
	if !p.current(m) {
		p.close()
		return nil, true
	}
	p.job = nil
	if v.job.name == "写入" || v.job.name == "回执" {
		if coreErrorCode(v.err) == localipc.CodeRunUnresolved {
			p.notice = "结果未知，原请求已锁定"
			return nil, true
		}
		p.edit = nil
		if v.err == nil {
			p.saved = &v.receipt
			if v.receipt.Revision == localipc.WorkflowAbsent {
				p.close()
				return nil, true
			}
			p.graph = p.submitted
			p.base = &localipc.WorkflowGetResult{Scope: p.scope, Workflow: cloneStarGraph(p.graph), Revision: v.receipt.Revision}
			p.undo, p.conflict = nil, false
			return p.versions(m, true), true
		}
	}
	if v.err != nil {
		problem, _ := errors.AsType[localipc.Error](v.err)
		switch {
		case problem.Code == localipc.CodeWorkflowConflict:
			p.conflict = p.base != nil
			p.notice = "版本冲突 · 草稿保留，F5 核对原层，未覆盖"
		case problem.Diagnostic != nil:
			p.locate(problem.Diagnostic)
		case errors.Is(v.err, workflow.ErrInvalid):
			p.locate(v.err)
		case errors.Is(v.err, driver.ProfileConflict):
			p.notice = "角色版本失效或被遮蔽，请按 R 重选"
		default:
			p.notice = v.job.name + "失败 · " + graphCode(v.err)
		}
		return nil, true
	}
	if v.note != "" {
		p.notice = v.note
		return nil, true
	}
	switch v.job.name {
	case "角色目录":
		p.page, p.focus, p.roles = "roles", 0, v.roles
		if ref := p.graph.Nodes[p.cursor].ProfileRef; ref != nil {
			for i, row := range p.roles {
				if row.ProfileID == ref.ProfileID && row.Scope == ref.Scope && row.Revision == ref.Revision {
					p.focus = i
					break
				}
			}
		}
	case "角色版本":
		if v.role != nil {
			p.role = v.role
			break
		}
		w := cloneStarGraph(p.graph)
		w.Nodes[p.cursor].ProfileRef = &v.ref
		p.apply(w, p.cursor)
	case "节点模型":
		p.page, p.focus, p.models = "models", 0, v.models
	case "校验角色":
		p.notice = "图结构、角色版本和端口通过 · 尚未运行预检"
	case "未结束实例":
		return p.submit(m, localipc.WorkflowDelete), true
	case "原层与生效版", "写后回读":
		p.showVersions(v)
	}
	return nil, true
}

func graphCode(err error) string {
	if e, ok := errors.AsType[localipc.Error](err); ok {
		return localipc.SafeWorkflowError(e).Code
	}
	return "无法核实，请检查连接与授权"
}

// A running tree keeps its original revision. Deletion affects the entire
// template, including other revisions, and a global template spans projects.
func (p *starGraph) sameTemplate(t chainTarget) bool {
	return t.ref.Scope == p.scope && t.ref.WorkflowID == p.graph.WorkflowID &&
		(p.scope == driver.GlobalScope || sameStarsPath(t.workspace, p.workspace))
}

func (p *starGraph) manage(m *coreModel, method string) bool {
	if !p.current(m) || !m.cfg.Persistent || !m.client.Negotiated().Allows(method) {
		p.notice = "当前连接不能管理模板，需要持久 Core 及对应权限"
		return false
	}
	if m.client.Disconnected() {
		p.notice = "连接已断开，先重新连接"
		return false
	}
	if method == localipc.WorkflowDelete {
		for _, l := range m.stars.chains.launches {
			if l.started.TreeID == "" && p.sameTemplate(l.target) {
				p.notice = "启动结果待核实，禁止删除 · 返回星链目录按 U 查回执"
				return false
			}
		}
	}
	return true
}

func (p *starGraph) review(m *coreModel, method string) {
	if !p.manage(m, method) {
		return
	}
	if p.conflict {
		p.notice = "版本冲突，F5 核对后从目录重新打开，草稿未覆盖"
		return
	}
	if p.base == nil && method != localipc.WorkflowSave {
		p.notice = "新图请先保存"
		return
	}
	if method == localipc.WorkflowSave {
		if err := p.graph.Validate(); err != nil {
			p.locate(err)
			return
		}
	} else if p.dirty() {
		p.notice = "请先保存或撤销草稿修改"
		return
	}
	if method == localipc.WorkflowDelete && !m.client.Negotiated().Allows(localipc.ListWorkflowSessions) {
		p.notice = "无权限核查未结束实例，禁止删除"
		return
	}
	p.confirm, p.armed, p.scroll = method, false, 0
}

func (p *starGraph) expected() string {
	if p.base == nil {
		return localipc.WorkflowAbsent
	}
	return p.base.Revision
}

func (p *starGraph) submit(m *coreModel, method string) tea.Cmd {
	if p.locked() || !p.manage(m, method) {
		return nil
	}
	if p.scope == driver.ProjectScope {
		if reason := m.terminalWorkspaceBlock(p.workspace); reason != "" {
			p.notice = reason
			return nil
		}
	}
	w := cloneStarGraph(p.graph)
	if method == localipc.WorkflowSave {
		w.State = workflow.Active
	}
	params := localipc.WorkflowSaveParams{Workspace: p.workspace, Scope: p.scope, WorkflowID: w.WorkflowID, ExpectedRevision: p.expected(), Workflow: w}
	edit, err := m.client.PrepareWorkflowEdit(method, params)
	if err != nil {
		p.notice = "未提交 · " + graphCode(err)
		return nil
	}
	if method == localipc.WorkflowArchive {
		w.State = workflow.Archived
	}
	p.edit, p.submitted = edit, w
	return p.run(m, "写入", func(ctx context.Context, _ *coreclient.Client) starGraphMsg {
		result, err := edit.WriteOnce(ctx)
		return starGraphMsg{receipt: result.WorkflowWrite, err: err}
	})
}

func (p *starGraph) checkReceipt(m *coreModel) tea.Cmd {
	edit, dial := p.edit, m.cfg.Redial
	return p.run(m, "回执", func(ctx context.Context, c *coreclient.Client) starGraphMsg {
		if c.Disconnected() && dial != nil {
			next, _, err := redialCore(ctx, c, dial)
			if err != nil {
				return starGraphMsg{err: localipc.Error{RequestID: edit.Key().RequestID, Code: localipc.CodeRunUnresolved}}
			}
			defer next.Close()
			c = next
		}
		result, err := c.CheckWorkflowWrite(ctx, edit)
		return starGraphMsg{receipt: result.WorkflowWrite, err: err}
	})
}

func (p *starGraph) checkDelete(m *coreModel) tea.Cmd {
	workspace, scope, id := p.workspace, p.scope, p.graph.WorkflowID
	return p.run(m, "未结束实例", func(ctx context.Context, c *coreclient.Client) starGraphMsg {
		params := localipc.ListWorkflowSessionsParams{View: "active"}
		for {
			page, err := c.ListWorkflowSessions(ctx, params)
			if err != nil || page.Partial {
				return starGraphMsg{note: "运行记录不完整，禁止删除"}
			}
			for _, row := range page.WorkflowSessions {
				if scope != driver.GlobalScope && !sameStarsPath(workspace, row.Workspace) {
					continue
				}
				if row.WorkflowRef == nil {
					return starGraphMsg{note: "存在来源未核实的实例，禁止删除"}
				}
				if row.WorkflowRef.Scope == scope && row.WorkflowRef.WorkflowID == id {
					return starGraphMsg{note: "存在未结束实例，禁止删除 · " + row.TreeID}
				}
			}
			if page.NextAfterID == "" {
				return starGraphMsg{}
			}
			params.AfterID = page.NextAfterID
		}
	})
}

// A physical read can return an invalid or shadowed graph for repair. Only a
// separate effective read in the target workspace establishes what would run.
func (p *starGraph) versions(m *coreModel, afterWrite bool) tea.Cmd {
	params := localipc.WorkflowGetParams{Workspace: p.workspace, Scope: p.scope, WorkflowID: p.graph.WorkflowID}
	name := "原层与生效版"
	if afterWrite {
		name = "写后回读"
	}
	return p.run(m, name, func(ctx context.Context, c *coreclient.Client) starGraphMsg {
		var v starGraphMsg
		if physical, err := c.WorkflowGet(ctx, params); err == nil {
			v.physical = &physical
		}
		if params.Workspace != "" {
			params.Scope = ""
			if effective, err := c.WorkflowGet(ctx, params); err == nil {
				v.effective = &effective
			}
		}
		return v
	})
}

func (p *starGraph) showVersions(v starGraphMsg) {
	p.details = nil
	info := func(title string, g *localipc.WorkflowGetResult) string {
		if g == nil {
			return title + "未核实"
		}
		line := fmt.Sprintf("%s %s · %s · %s · %s", title, g.Scope, g.Workflow.WorkflowID, g.Workflow.State, g.Revision)
		if g.Diagnostic != nil {
			line += " · " + graphIssue(g.Diagnostic)
		}
		return line
	}
	p.details = append(p.details, info("原层", v.physical), info("生效版", v.effective))
	if v.physical != nil && p.base != nil && v.physical.Revision != p.base.Revision {
		p.conflict = true
		p.notice = "原层已有其他版本 · 草稿保留，未改用新版本"
	}
	if v.job.name == "写后回读" && !p.conflict {
		switch {
		case v.physical == nil:
			p.notice = "已收到写入回执 · 原层未核实，F5 回读"
		case p.graph.State == workflow.Archived:
			p.notice = "已归档 · A 恢复，F5 查看生效版"
		case v.effective != nil && v.effective.Scope == p.scope && v.effective.Revision == p.expected() && v.effective.Diagnostic == nil:
			p.notice = "已保存 · 当前项目生效版一致，未启动"
		default:
			p.notice = "已保存到原层 · 未确认在当前项目生效，F5 查看"
		}
		return
	}
	p.page, p.focus = "versions", 0
	if v.physical != nil {
		p.details = append(p.details, graphDescription(v.physical.Workflow)...)
	}
}
