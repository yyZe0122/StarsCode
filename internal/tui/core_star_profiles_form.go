package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type starProfileForm struct {
	scope        driver.Scope
	base         string
	baseState    agentprofile.State
	copyFrom     string
	profile      agentprofile.ProfileV1
	back         string
	manual       []agentprofile.Binding
	models       []localipc.CatalogItem
	roles        []string
	fromRow      int
	manualDriver string
	conflict     bool
	latest       localipc.ProfileGetResult
}

func (p *starProfilePanel) openForm(f starProfileForm) {
	f.back = p.page
	p.page, p.focus, p.note, p.form = "form", 0, "", f
}

func (p *starProfilePanel) createProfile(profile agentprofile.ProfileV1) {
	scope := p.scope
	if scope == "" {
		scope = driver.GlobalScope
	}
	p.openForm(starProfileForm{scope: scope, base: localipc.ProfileAbsent, profile: profile})
}

func (f *starProfileForm) saveParams(ws string) localipc.ProfileSaveParams {
	return localipc.ProfileSaveParams{Workspace: ws, Scope: f.scope, ProfileID: f.profile.ProfileID,
		ExpectedRevision: f.base, Profile: cloneStarProfile(f.profile)}
}

func (f *starProfileForm) problem() string {
	v := f.profile
	switch {
	case !driver.ValidProfileID(v.ProfileID):
		return "请填写 1–64 字符的角色 ID，不能只含空白或包含控制符"
	case v.ProfileID == f.copyFrom:
		return "请为副本另选角色 ID"
	case strings.TrimSpace(v.DisplayName) == "":
		return "请填写角色名称"
	case !starProfileReadable(v):
		return "请移除疑似凭据、控制符或不可见格式，再核对保存"
	case !driver.ValidRole(v.Role) || v.Kind == agentprofile.Star && v.Role == driver.RoleWeb:
		return "请填写已登记的职责，web 只可用于行星"
	case !driver.BuiltinRole(v.Role) && !providerconfig.ValidCustomRole(v.Role):
		return "自定义职责名称无效"
	case v.Worktree == agentprofile.Isolated && (v.Kind != agentprofile.Planet || v.Mode != driver.Agent ||
		v.Role == driver.RoleExplore || v.Permissions()&driver.MutatingEffects != driver.FileWrite):
		return "独立检出仅供可写 Native 行星，需写文件、禁 Shell 和 MCP"
	case len(v.InputModalities) == 0 || len(v.OutputModalities) == 0:
		return "输入与输出各须选择至少一种模态"
	}
	seen := map[agentprofile.Binding]bool{}
	for i, b := range v.Bindings() {
		if !b.Valid() || seen[b] {
			return fmt.Sprintf("候选 %d · 请核对后端、实例/模型键、强度及重复项", i+1)
		}
		seen[b] = true
		if b.Slot != "" || b.Driver == driver.NativeID {
			continue
		}
		if v.Worktree == agentprofile.Isolated || v.Mode == driver.Plan || v.Role == driver.RoleExplore ||
			v.Permissions()&driver.MutatingEffects != driver.MutatingEffects {
			return "官方后端无法保证只读、部分写权限或独立检出，请调整模型或手动核对权限"
		}
		if (b.Driver == providerconfig.ACPDriver || b.Driver == providerconfig.AntigravityDriver) &&
			(v.Kind != agentprofile.Star || v.Permissions()&driver.Task != 0) {
			return "ACP 与 Antigravity 只支持不分派子任务的恒星"
		}
	}
	if _, err := v.Ref(f.scope); err != nil {
		return "角色声明无效或超过大小限制"
	}
	return ""
}

type starFormRow struct {
	key, label, value string
	index             int
}

func (f *starProfileForm) rows() []starFormRow {
	v := &f.profile
	var rows []starFormRow
	add := func(key, label, value string) { rows = append(rows, starFormRow{key, label, value, -1}) }
	add("scope", "保存层", starScope(f.scope))
	add("id", "角色 ID", v.ProfileID)
	add("name", "名称", v.DisplayName)
	add("kind", "类型", starKind(v.Kind))
	add("role", "职责", v.Role)
	add("prompt", "初始提示词", v.InitialPrompt)
	add("state", "状态", starState(v.State))
	add("mode", "请求模式", string(v.Mode))
	for _, item := range []struct{ key, label string }{{"file_write", "写文件"}, {"shell", "Shell"}, {"mcp", "MCP"}, {"task", "分派子任务"}} {
		add(item.key, "上限 · "+item.label, starOn(slices.Contains(v.PermissionCeiling, item.key)))
	}
	add("worktree", "工作目录", starWorktree(v.Worktree))
	for i, media := range starModalities {
		add("in", "输入 · "+media, starOn(slices.Contains(v.InputModalities, media)))
		rows[len(rows)-1].index = i
		add("out", "输出 · "+media, starOn(slices.Contains(v.OutputModalities, media)))
		rows[len(rows)-1].index = i
	}
	add("auto", "自动分配模型", starOn(v.Binding.Slot != ""))
	if v.Binding.Slot == "" {
		for i, b := range v.Bindings() {
			name := "首选"
			if i > 0 {
				name = fmt.Sprintf("备用 %d", i)
			}
			effort := b.Effort
			if effort == "" {
				effort = "继承"
			}
			rows = append(rows, starFormRow{"driver", name + " · 后端", b.Driver, i},
				starFormRow{"model", name + " · 模型", b.Model, i},
				starFormRow{"effort", name + " · 强度", effort, i})
		}
		add("add", "＋ 添加备用模型", "")
	}
	add("review", "核对并保存", "S")
	return rows
}

var starModalities = []string{agentprofile.Text, agentprofile.Image, agentprofile.Video}
var starScopes = []string{"", string(driver.GlobalScope), string(driver.WorkspaceScope), string(driver.ProjectScope)}

func starToggle(set []string, key string) []string {
	if i := slices.Index(set, key); i >= 0 {
		return slices.Delete(set, i, i+1)
	}
	return append(set, key)
}

func (f *starProfileForm) binding(i int) *agentprofile.Binding {
	if i == 0 {
		return &f.profile.Binding
	}
	return &f.profile.Fallbacks[i-1]
}

func (p *starProfilePanel) editField(key, value string) {
	p.field, p.editor, p.note = key, &coreAnswerEditor{text: value, cursor: len(value)}, ""
}

func (p *starProfilePanel) commitField() {
	text := p.editor.text
	v := &p.form.profile
	switch p.field {
	case "search":
		p.filter = text
		p.applyFilter()
	case "id":
		if !driver.ValidProfileID(text) {
			p.note = "无效 ID，需 1–64 字符"
			return
		}
		v.ProfileID = text
	case "name":
		if v.ProfileID == "" && p.form.base == localipc.ProfileAbsent && driver.ValidProfileID(text) {
			v.ProfileID = text
		}
		v.DisplayName = text
	case "role":
		v.Role = text
	case "prompt":
		v.InitialPrompt = text
	case "model", "effort":
		b := p.form.binding(p.form.rows()[p.focus].index)
		if p.field == "model" {
			if driverID := p.form.manualDriver; driverID != "" && (b.Driver != driverID || b.Model != text) {
				*b = agentprofile.Binding{Driver: driverID}
			}
			p.form.manualDriver = ""
			b.Model = text
		} else {
			b.Effort = text
		}
	}
	p.field, p.editor, p.note = "", nil, ""
}

func (p *starProfilePanel) loadRoles(ctx context.Context) tea.Cmd {
	c := p.client
	if !c.Negotiated().Allows(localipc.ConfigGet) {
		p.note = "无职责目录权限，请按 Enter 手填已登记的职责"
		return nil
	}
	p.form.fromRow = p.focus
	kind := p.form.profile.Kind
	return p.read(ctx, "已登记职责", func(ctx context.Context) (msg starProfileMsg) {
		result, err := c.ConfigGet(ctx, localipc.ConfigGetParams{Roles: true})
		if err != nil {
			msg.err = err
			return
		}
		if result.Config.State != "editable" {
			msg.err = localipc.Error{Code: "config_error"}
			return
		}
		msg.roles = []string{driver.RoleGeneral, driver.RoleExplore}
		if kind == agentprofile.Planet {
			msg.roles = append(msg.roles, driver.RoleWeb)
		}
		for _, role := range result.Config.Roles {
			if providerconfig.ValidCustomRole(role) && !starSensitive(role) && !starUnsafe(role, false) {
				msg.roles = append(msg.roles, role)
			}
		}
		return
	})
}

func (p *starProfilePanel) loadModels(ctx context.Context) tea.Cmd {
	c := p.client
	if !c.Negotiated().Allows(localipc.ConfigCatalog) {
		p.note = "无目录权限，请按 Enter 手填模型"
		return nil
	}
	p.form.fromRow = p.focus
	return p.read(ctx, "模型目录", func(ctx context.Context) (msg starProfileMsg) {
		items, note := connectCatalog(ctx, c)
		msg.note = note
		for _, item := range items {
			if item.Enabled && (item.Model != "" || item.Manual) {
				msg.models = append(msg.models, item)
			}
		}
		return
	})
}

func (p *starProfilePanel) selectModel() {
	f := &p.form
	item := f.models[p.focus]
	p.page, p.focus = "form", f.fromRow
	if item.Model == "" {
		f.manualDriver = item.Driver
		p.editField("model", item.ProviderID+"/")
		return
	}
	b := f.binding(f.rows()[p.focus].index)
	if item.Driver != b.Driver || item.Model != b.Model {
		*b = agentprofile.Binding{Driver: item.Driver, Model: item.Model}
	}
}

func (p *starProfilePanel) changeCandidate(row starFormRow, key string) {
	f := &p.form
	v := &f.profile
	i := row.index
	switch key {
	case "+", "shift++":
		v.Fallbacks = append(v.Fallbacks, agentprofile.Binding{Driver: driver.NativeID})
		p.focus = len(f.rows()) - 4 // new model reference
	case "-", "delete":
		if i == 0 && len(v.Fallbacks) == 0 {
			p.note = "至少保留一个模型，或改为自动分配"
			return
		}
		if i == 0 {
			v.Binding = v.Fallbacks[0]
			i = 1
		}
		v.Fallbacks = slices.Delete(v.Fallbacks, i-1, i)
		if len(v.Fallbacks) == 0 {
			v.Fallbacks = nil
		}
		p.focus = min(p.focus, len(f.rows())-3)
	case "[", "]":
		delta := 1
		if key == "[" {
			delta = -1
		}
		if j := i + delta; j >= 0 && j <= len(v.Fallbacks) {
			a, b := f.binding(i), f.binding(j)
			*a, *b = *b, *a
			p.focus += delta * 3
		}
	}
}

func (p *starProfilePanel) formKey(ctx context.Context, key string, page int) tea.Cmd {
	f := &p.form
	v := &f.profile
	rows := f.rows()
	r := rows[p.focus]
	if key == "s" || key == "ctrl+s" || key == "enter" && r.key == "review" {
		if p.note = f.problem(); p.note == "" {
			p.reviewChange(localipc.ProfileSave)
		}
		return nil
	}
	if key == "r" && f.conflict {
		c := p.client
		req := localipc.ProfileGetParams{Workspace: p.workspace, Scope: f.scope, ProfileID: v.ProfileID}
		return p.read(ctx, "最新版本", func(ctx context.Context) (msg starProfileMsg) {
			msg.detail, msg.err = c.ProfileGet(ctx, req)
			return
		})
	}
	if v.Binding.Slot == "" && ((key == "+" || key == "shift++") ||
		r.index >= 0 && r.key != "in" && r.key != "out" && (key == "-" || key == "delete" || key == "[" || key == "]")) {
		p.changeCandidate(r, key)
		return nil
	}
	switch key {
	case "tab":
		key = "down"
	case "shift+tab":
		key = "up"
	}
	switch key {
	case "enter", "space", "left", "right":
	default:
		p.focus = starsMove(key, p.focus, len(rows), page)
		return nil
	}
	back := key == "left"
	if p.graph != nil && (r.key == "scope" || r.key == "kind" || r.key == "state") {
		p.note = "从星链绑定时保存层、节点类型和启用状态固定"
		return nil
	}
	switch r.key {
	case "scope", "id":
		if f.base != localipc.ProfileAbsent {
			p.note = "编辑时保存层与 ID 固定。请用复制另建"
			return nil
		}
		if r.key == "scope" {
			f.scope = driver.Scope(connectCycle(starScopes[1:], string(f.scope), back))
		} else {
			p.editField("id", v.ProfileID)
		}
	case "role":
		if key == "space" {
			return p.loadRoles(ctx)
		}
		if key == "enter" {
			p.editField("role", v.Role)
		} else {
			roles := []string{driver.RoleGeneral, driver.RoleExplore}
			if v.Kind == agentprofile.Planet {
				roles = append(roles, driver.RoleWeb)
			}
			v.Role = connectCycle(roles, v.Role, back)
		}
	case "name", "prompt":
		p.editField(r.key, r.value)
	case "kind":
		v.Kind = agentprofile.Kind(connectCycle([]string{"star", "planet"}, string(v.Kind), back))
	case "mode":
		v.Mode = driver.Mode(connectCycle([]string{"plan", "agent"}, string(v.Mode), back))
	case "state":
		v.State = agentprofile.State(connectCycle([]string{"active", "archived"}, string(v.State), back))
	case "worktree":
		v.Worktree = agentprofile.Worktree(connectCycle([]string{"inherit", "isolated"}, string(v.Worktree), back))
	case "file_write", "shell", "mcp", "task":
		v.PermissionCeiling = starToggle(v.PermissionCeiling, r.key)
	case "in":
		v.InputModalities = starToggle(v.InputModalities, starModalities[r.index])
	case "out":
		v.OutputModalities = starToggle(v.OutputModalities, starModalities[r.index])
	case "auto":
		if v.Binding.Slot == "" {
			f.manual = v.Bindings()
			v.Binding, v.Fallbacks = agentprofile.Binding{Slot: agentprofile.DefaultSlot}, nil
		} else if len(f.manual) > 0 {
			v.Binding = f.manual[0]
			if len(f.manual) > 1 {
				v.Fallbacks = slices.Clone(f.manual[1:])
			}
		} else {
			v.Binding = agentprofile.Binding{Driver: driver.NativeID}
		}
	case "driver":
		b := f.binding(r.index)
		b.Driver = connectCycle(coreModelDrivers[:], b.Driver, back)
	case "model":
		if key == "space" {
			return p.loadModels(ctx)
		}
		p.editField("model", r.value)
	case "effort":
		b := f.binding(r.index)
		if key != "enter" {
			for _, item := range f.models {
				if item.Driver == b.Driver && item.Model == b.Model && len(item.Efforts) > 0 {
					b.Effort = connectCycle(append([]string{""}, item.Efforts...), b.Effort, back)
					return nil
				}
			}
		}
		p.editField("effort", b.Effort)
	case "add":
		p.changeCandidate(r, "+")
	}
	return nil
}
