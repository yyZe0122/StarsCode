package tui

import (
	"context"
	"math"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

// The overlay never takes ownership of the underlying conversation, model
// picker or workflow browser. A write outlives its originating overlay.
type coreStarProfiles struct {
	panel   *starProfilePanel
	pending *starProfileWrite
}

type starProfilePanel struct {
	client                   *coreclient.Client
	workspace, hostWorkspace string
	language                 promptlang.Language
	graph                    *starGraph
	graphRole                *starGraphRoleRequest
	gen                      uint64
	picker                   bool
	page, note               string
	job                      *starProfileJob
	help                     bool
	scroll, focus, listFocus int
	scope                    driver.Scope // empty means the effective view
	kind                     agentprofile.Kind
	state                    agentprofile.State
	origin, filter           string
	all, rows                []localipc.ProfileSummary
	detail                   localipc.ProfileGetResult
	check                    localipc.ProfilePreflightResult
	checkNote                string
	usage                    localipc.UsagePage
	form                     starProfileForm
	editor                   *coreAnswerEditor
	field                    string
	armed                    bool
	action                   string
	start                    localipc.StartTurnParams
	selection                coreTurnSelection
}

type starProfileJob struct {
	name string
	stop context.CancelFunc
}

type starProfileMsg struct {
	job       *starProfileJob
	err       error
	rows      []localipc.ProfileSummary
	detail    localipc.ProfileGetResult
	check     localipc.ProfilePreflightResult
	checkNote string
	usage     localipc.UsagePage
	models    []localipc.CatalogItem
	roles     []string
	note      string
	receipt   coreclient.ProfileReceipt
}

func (m *coreModel) openStarProfiles() tea.Cmd { return m.openProfilePanel(false) }
func (m *coreModel) openStarPicker() tea.Cmd   { return m.openProfilePanel(true) }

func (m *coreModel) newProfilePanel(picker bool) *starProfilePanel {
	m.closeStarProfiles()
	p := &starProfilePanel{client: m.client, workspace: m.cfg.Workspace, hostWorkspace: m.cfg.Workspace, gen: m.gen, picker: picker, page: "list", language: m.promptLanguage()}
	m.starProfiles.panel = p
	m.motion.openPanel()
	return p
}

func (m *coreModel) openProfilePanel(picker bool) tea.Cmd {
	p := m.newProfilePanel(picker)
	if w := m.starProfiles.pending; w != nil {
		if w.hostWorkspace != p.hostWorkspace || !p.client.Negotiated().Supports(localipc.GroupProfiles) || !p.client.Negotiated().Allows(w.method) {
			p.page, p.note = "stop", "原请求仍锁定，请返回原工作区并恢复相应授权后核实"
			return nil
		}
		p.workspace = w.workspace
		p.picker = picker && w.method == "start_turn"
		p.page = "receipt"
		return nil
	}
	if picker {
		if !m.blankStarDraft() || !m.readyToWrite() {
			p.page, p.note = "stop", "仅空白新对话可选恒星，续轮由 Core 沿用冻结角色"
			return nil
		}
		p.kind = agentprofile.Star
	}
	return p.load(m.ctx)
}

func (p *starProfilePanel) current(m *coreModel) bool {
	return p.gen == m.gen && p.client == m.client && p.hostWorkspace == m.cfg.Workspace &&
		(p.graph == nil || p.graph.current(m) && p.graph.role == p.graphRole)
}

func (p *starProfilePanel) canManage(m *coreModel, method string) bool {
	return !p.picker && p.current(m) && m.cfg.Persistent && p.client.Negotiated().Allows(method)
}

func (m *coreModel) closeStarProfiles() {
	if p := m.starProfiles.panel; p != nil {
		if p.graph != nil {
			p.graph.bind(m, p.graphRole, nil)
		}
		if w := m.starProfiles.pending; p.job != nil && (w == nil || w.job != p.job) {
			p.job.stop()
		}
		m.starProfiles.panel = nil
	}
}

func (p *starProfilePanel) read(parent context.Context, name string, fn func(context.Context) starProfileMsg) tea.Cmd {
	ctx, stop := context.WithTimeout(parent, 45*time.Second)
	job := &starProfileJob{name, stop}
	p.job, p.note = job, ""
	return func() tea.Msg {
		defer stop()
		msg := fn(ctx)
		msg.job = job
		return msg
	}
}

func (m *coreModel) receiveStarProfile(msg starProfileMsg) tea.Cmd {
	p, w := m.starProfiles.panel, m.starProfiles.pending
	if msg.job == nil {
		return nil
	}
	current := p != nil && p.current(m) && p.job == msg.job
	if w != nil && msg.job == w.job {
		return m.finishStarProfileWrite(msg, current)
	}
	if !current {
		return nil
	}
	p.job = nil
	if p.page == "start" {
		return m.finishStarPreflight(p, msg)
	}
	if msg.err != nil {
		p.note = starProfileError(msg.err)
		if p.page == "detail" {
			p.check = localipc.ProfilePreflightResult{}
			p.checkNote = p.note
		}
		return nil
	}
	switch msg.job.name {
	case "角色目录":
		p.all = msg.rows
		p.applyFilter()
	case "角色详情":
		p.page, p.scroll = "detail", 0
		p.detail, p.check, p.checkNote = msg.detail, msg.check, msg.checkNote
	case "用量":
		p.page, p.scroll, p.usage = "usage", 0, msg.usage
	case "已登记职责":
		p.form.roles = msg.roles
		p.page, p.focus = "roles", max(0, slices.Index(msg.roles, p.form.profile.Role))
	case "模型目录":
		p.form.models = msg.models
		if msg.note != "" || len(msg.models) == 0 {
			p.note = "模型目录不可用，可按 Enter 手填完整引用"
			return nil
		}
		p.page, p.focus = "models", 0
	case "最新版本":
		p.form.latest = msg.detail
		p.page, p.scroll = "compare", 0
	}
	return nil
}

func (p *starProfilePanel) load(ctx context.Context) tea.Cmd {
	p.page, p.scroll, p.listFocus = "list", 0, 0
	p.detail, p.check = localipc.ProfileGetResult{}, localipc.ProfilePreflightResult{}
	p.all, p.rows = nil, nil
	c, workspace, scope := p.client, p.workspace, p.scope
	if !c.Negotiated().Allows(localipc.ProfilesList) {
		p.page, p.note = "stop", "缺少 profiles 读取权限"
		return nil
	}
	return p.read(ctx, "角色目录", func(ctx context.Context) (msg starProfileMsg) {
		msg.rows, msg.err = readStarProfiles(ctx, c, workspace, scope)
		return
	})
}

// Follow the exclusive cursor even when a large name shortened the page.
// Only summaries are retained until the user opens a specific revision.
func readStarProfiles(ctx context.Context, c *coreclient.Client, workspace string, scope driver.Scope) ([]localipc.ProfileSummary, error) {
	req := localipc.ProfilesListParams{Workspace: workspace, Scope: scope, Limit: localipc.ProfilesListLimit}
	var rows []localipc.ProfileSummary
	for {
		page, err := c.ProfilesList(ctx, req)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page.Profiles...)
		if !page.Truncated {
			return rows, nil
		}
		if page.NextAfterID <= req.AfterID {
			return nil, localipc.Error{Code: "protocol_error"}
		}
		req.AfterID = page.NextAfterID
	}
}

func (p *starProfilePanel) applyFilter() {
	p.rows, p.listFocus = nil, 0
	terms := strings.Fields(strings.ToLower(p.filter))
	for _, r := range p.all {
		if p.kind != "" && p.kind != r.Kind || p.state != "" && p.state != r.State ||
			p.origin == "-" && r.WorkflowPreset != "" || p.origin != "" && p.origin != "-" && p.origin != r.WorkflowPreset {
			continue
		}
		text := strings.ToLower(r.DisplayName + " " + r.ProfileID + " " + r.WorkflowPreset)
		if !slices.ContainsFunc(terms, func(term string) bool { return !strings.Contains(text, term) }) {
			p.rows = append(p.rows, r)
		}
	}
}

func starSummaryRef(r localipc.ProfileSummary) driver.ProfileRef {
	return driver.ProfileRef{Scope: r.Scope, ProfileID: r.ProfileID, Revision: r.Revision}
}

func starDetailRef(d localipc.ProfileGetResult) driver.ProfileRef {
	return driver.ProfileRef{Scope: d.Scope, ProfileID: d.Profile.ProfileID, Revision: d.Revision}
}

func (p *starProfilePanel) inspect(ctx context.Context) tea.Cmd {
	row := p.rows[p.listFocus]
	c, ws, scope, language := p.client, p.workspace, p.scope, p.language
	return p.read(ctx, "角色详情", func(ctx context.Context) (msg starProfileMsg) {
		d, err := c.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: ws, Scope: scope, ProfileID: row.ProfileID})
		if err != nil {
			msg.err = err
			return
		}
		if starDetailRef(d) != starSummaryRef(row) || row.Kind != d.Profile.Kind || row.State != d.Profile.State ||
			row.DisplayName != d.Profile.DisplayName || row.WorkflowPreset != d.Profile.WorkflowPreset {
			msg.err = localipc.Error{Code: "profile_conflict"}
			return
		}
		msg.detail = d
		if d.Profile.State != agentprofile.Active {
			msg.checkNote = "已归档，不参与预检"
		} else if row.ShadowedBy != "" {
			msg.checkNote = "被" + starScope(row.ShadowedBy) + "层遮蔽，不能选用"
		} else {
			msg.check, msg.checkNote = preflightStarProfile(ctx, c, ws, d, scope != "", language)
		}
		return
	})
}

func preflightStarProfile(ctx context.Context, c *coreclient.Client, workspace string, d localipc.ProfileGetResult, physical bool, language promptlang.Language) (localipc.ProfilePreflightResult, string) {
	ref := starDetailRef(d)
	var zero localipc.ProfilePreflightResult
	if !c.Negotiated().Allows(localipc.ProfilePreflight) {
		return zero, "缺少角色预检权限"
	}
	if physical {
		live, err := c.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: workspace, ProfileID: ref.ProfileID})
		if err != nil {
			return zero, starProfileError(err)
		}
		if starDetailRef(live) != ref {
			return zero, "该版本已失效或被遮蔽，请刷新目录"
		}
	}
	v, err := c.ProfilePreflight(ctx, localipc.ProfilePreflightParams{Workspace: workspace, Ref: ref, IncludeBudget: true, PromptLanguage: language})
	if err != nil {
		return zero, starProfileError(err)
	}
	if v.Ref != ref || v.PermissionCeiling != d.Profile.Permissions() {
		return zero, "预检版本或权限与角色不符，请刷新目录"
	}
	return v, ""
}

func (p *starProfilePanel) loadUsage(ctx context.Context) tea.Cmd {
	c := p.client
	if !c.Negotiated().Allows(localipc.ProfileUsage) {
		p.note = "缺少角色用量权限"
		return nil
	}
	return p.read(ctx, "用量", func(ctx context.Context) (msg starProfileMsg) {
		msg.usage, msg.err = readStarProfileUsage(ctx, c)
		return
	})
}

// ProfileUsage pages over trees. A role may occur on many pages and local
// roles with identical IDs can belong to different workspaces.
func readStarProfileUsage(ctx context.Context, c *coreclient.Client) (localipc.UsagePage, error) {
	var result localipc.UsagePage
	index := map[localipc.ProfileUsageKey]int{}
	req := localipc.ProfileUsageParams{Limit: localipc.WorkspaceIndexLimit}
	for {
		page, err := c.ProfileUsage(ctx, req)
		if err != nil {
			return localipc.UsagePage{}, err
		}
		result.Partial = result.Partial || page.Partial
		for _, row := range page.Usage {
			i, found := index[row.ProfileUsageKey]
			if !found {
				index[row.ProfileUsageKey] = len(result.Usage)
				result.Usage = append(result.Usage, row)
				continue
			}
			total := &result.Usage[i]
			if row.Calls > math.MaxInt64-total.Calls || row.TotalTokens > math.MaxInt64-total.TotalTokens {
				return localipc.UsagePage{}, localipc.Error{Code: "invalid_result"}
			}
			total.Calls += row.Calls
			total.ReportedCalls += row.ReportedCalls
			total.TotalTokens += row.TotalTokens
		}
		if page.NextAfterID == "" {
			return result, nil
		}
		if page.NextAfterID <= req.AfterID {
			return localipc.UsagePage{}, localipc.Error{Code: "protocol_error"}
		}
		req.AfterID = page.NextAfterID
	}
}

func starProfileError(err error) string {
	switch code := coreErrorCode(err); code {
	case "profile_conflict", "not_found":
		return "角色已变更、移除或被遮蔽，请核对原版本 · " + code
	case "permission_escalation":
		return "项目角色不能扩大上层权限或模式 · " + code
	case "binding_mismatch":
		return "请核对职责、后端、模型、强度、目录及上层同名版本 · " + code
	case "unsupported_command", "instance_changed":
		return "连接或权限已变更，请重新打开 · " + code
	case "profile_invalid", "rules_error":
		return "角色格式、提示词或共享内容未通过检查 · " + code
	case "run_unresolved":
		return "结果未知，锁定原请求，请核实回执"
	}
	if problem, ok := err.(localipc.Error); ok {
		return "Core 拒绝操作 · " + localipc.SafeProfileUseError(problem).Code
	}
	return "未取得结果，请检查 Core 连接"
}
