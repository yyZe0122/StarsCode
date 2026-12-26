package tui

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func connectOn(on bool) string {
	return uiLanguage(false).connectOn(on)
}

func (l uiLanguage) connectOn(on bool) string {
	tr := l.text
	if on {
		return tr("开启", "On")
	}
	return tr("关闭", "Off")
}

func (p *connectPanel) readSection(ctx context.Context, mcp bool) tea.Cmd {
	c, revision, lang := p.client, p.view.SavedRevision, p.lang
	title := "读取职责"
	if mcp {
		title = "读取 MCP"
	}
	return p.start(ctx, title, func(ctx context.Context) coreConnectMsg {
		r, err := c.ConfigGet(ctx, localipc.ConfigGetParams{MCP: mcp, Roles: !mcp})
		if err != nil {
			return coreConnectMsg{problem: lang.connectError(err)}
		}
		v := r.Config
		if v.State != "editable" || v.SavedRevision != revision || mcp && v.MCP == nil || !mcp && v.Roles == nil {
			return coreConnectMsg{problem: lang.text("配置或版本已变化，请重新打开核对", "Configuration or revision changed. Reopen to review.")}
		}
		return coreConnectMsg{view: v}
	})
}

func (p *connectPanel) reviewPlan(plan connectPlan) {
	p.plan, p.from, p.page, p.armed, p.scroll = plan, p.page, "review", false, 0
}

func (p *connectPanel) reviewOps(action, target string, ops []providerconfig.Operation, details ...string) {
	if p.view.State != "editable" || p.view.SavedRevision == "" || len(ops) == 0 {
		p.note = p.lang.text("没有可保存的修改", "No changes to save.")
		return
	}
	p.reviewPlan(connectPlan{
		target:  connectTarget{manage: action, id: target, ref: target},
		apply:   localipc.ConfigApplyParams{ExpectedRevision: p.view.SavedRevision, Ops: ops},
		summary: details,
	})
}

func (p *connectPanel) roleOptions() []connectOption {
	tr := p.lang.text
	rows := []connectOption{
		{"role", p.role, tr("新职责名称 · ", "New role name · ") + p.role, tr("只登记职责，不创建角色模板、不更改当前会话。勿填写凭据。", "Register a role only. No profile or session changes. Never enter credentials.")},
		{"addRole", "", tr("复核并登记 ›", "Review and register ›"), tr("登记到本机配置，供各项目使用。", "Register locally for all projects.")},
	}
	for _, name := range p.view.Roles {
		rows = append(rows, connectOption{"savedRole", name, tr("已登记 · ", "Registered · ") + name, tr("在运行规则中使用此名称。", "Use this name in runtime rules.")})
	}
	return rows
}

func (p *connectPanel) reviewRole() {
	tr := p.lang.text
	if !providerconfig.ValidCustomRole(p.role) || !connectLine(p.role) {
		p.note = tr("请输入有效的自定义职责，不能使用 general、explore 或 web", "Enter a valid custom role. The names general, explore and web are reserved.")
		return
	}
	if slices.Contains(p.view.Roles, p.role) {
		p.note = tr("该职责已登记", "Role already registered.")
		return
	}
	p.reviewOps("登记职责", p.role, []providerconfig.Operation{{Op: "add_role", Role: p.role}},
		tr("供本机所有项目使用。不会自动选用，不改变角色模板和已开始的任务。", "Available to all local projects. No automatic selection or changes to profiles or active tasks."))
}

func (m *coreModel) connectPermissions() []string {
	tr := m.ui().text
	describe := func(r driver.PermissionRuleSummary) string {
		if r.SHA256 == "" {
			return tr("未报告", "Not reported")
		}
		s := tr("无额外限制", "No extra restrictions")
		if r.Restricted {
			s = tr("含限制，实际调用可能需要审批或被拒绝", "Restricted. Calls may require approval or be denied.")
		}
		if r.DeniedTools != "" {
			s = tr("无条件禁用 ", "Always denied ") + r.DeniedTools
		}
		return s + " · SHA-256 " + r.SHA256
	}
	p := m.connect.panel
	lines := []string{tr("已保存的工具规则 · ", "Saved tool rules · ") + describe(p.view.PermissionRules)}
	s := m.root.Selection
	if m.root.RunID == "" || s.Driver == "" {
		return append(lines, tr("当前没有可核对的轮次。下一轮由 Core 根据模型、职责与父级权限确定。", "No turn to review. Core determines next-turn permissions from model, role and parent permissions."))
	}
	return append(lines,
		tr("所看轮次 · 上次核实 ", "Displayed turn · Last verified ")+m.root.RunID,
		s.Driver+" · "+s.Provider+" · "+s.Model+tr(" · 职责 ", " · Role ")+s.Role,
		tr("请求模式 ", "Requested mode ")+s.RequestedMode+tr(" · 生效模式 ", " · Effective mode ")+s.Mode+tr(" · 档位 ", " · Tier ")+string(s.PermissionTier),
		tr("允许的操作范围 · ", "Allowed actions · ")+m.ui().coreEffects(driver.Permission(s.Permission)),
		tr("轮次工具规则 · ", "Turn tool rules · ")+describe(s.PermissionRules),
		tr("运行中的轮次不随配置修改而提权。外部程序还受其自身权限策略约束。", "Configuration changes cannot grant more permissions to an active turn. External programs also enforce their own policies."))
}

func (p *connectPanel) openReport(lines []string) {
	p.from, p.page, p.scroll, p.report = p.page, "report", 0, lines
}

// A binding can select the key "provider/model" through either the full
// declaration or its short fallback. Resolve exact keys before removing it.
type connectRemoval struct {
	key          string
	slots        []string
	replacements map[string]string
	focus        int
}

func (p *connectPanel) binding(slot string) string {
	if slot == providerconfig.RoleMain {
		return p.view.Main
	}
	return p.view.Models[slot]
}

func (p *connectPanel) removing(ref string) bool {
	key, ok := strings.CutPrefix(ref, p.form.id+"/")
	return ok && (p.remove.key == "" || key == p.remove.key || p.form.aliases[key] == p.remove.key)
}

func (p *connectPanel) beginRemoval(key string) {
	p.password = coreAnswerEditor{}
	p.remove = connectRemoval{key: key, replacements: map[string]string{}, focus: p.focus}
	for _, slot := range append([]string{providerconfig.RoleMain}, slices.Sorted(maps.Keys(p.view.Models))...) {
		if p.removing(p.binding(slot)) {
			p.remove.slots = append(p.remove.slots, slot)
		}
	}
	p.page, p.focus = "remove", 0
}

func (p *connectPanel) removalTarget() string {
	if p.remove.key == "" {
		return p.form.id
	}
	return p.form.id + "/" + p.remove.key
}

func (p *connectPanel) removalOptions() []connectOption {
	tr := p.lang.text
	rows := []connectOption{{"back", "", tr("返回 · 保留 ", "Back · Keep ") + p.removalTarget(), tr("仅删除所列配置，不清理本地 env 或官方登录资料。未保存的其他修改不提交。", "Remove only the listed settings. Keep local env and official sign-in data. Other unsaved changes are excluded.")}}
	for _, slot := range p.remove.slots {
		value, ok := p.remove.replacements[slot]
		label := tr("待处理", "Pending")
		if ok {
			label = value
			if value == "" {
				label = tr("清空", "Clear")
			}
		}
		rows = append(rows, connectOption{"replacement", slot, slot + " · " + p.binding(slot) + " → " + label, tr("← → 选用其他已启用模型，Enter 输入完整引用。仅可选用途允许留空。", "← → choose another enabled model. Enter a full reference. Only optional assignments may be blank.")})
	}
	return append(rows, connectOption{"delete", "", tr("复核删除 ", "Review deletion of ") + p.removalTarget() + " ›", tr("所有受影响的用途必须同批处理，含未启用的用途。主模型不能清空。", "Update all affected assignments together, including disabled ones. Main model is required.")})
}

func connectCanBind(slot string, item localipc.CatalogItem) bool {
	if !item.Enabled {
		return false
	}
	switch slot {
	case providerconfig.RoleCompact, providerconfig.RoleImage:
		return item.Driver == driver.NativeID
	case providerconfig.RoleMain:
		return true
	default:
		return item.Driver != providerconfig.ACPDriver && item.Driver != providerconfig.AntigravityDriver
	}
}

func (p *connectPanel) canReplace(slot, ref string) bool {
	if ref == "" {
		return slot != providerconfig.RoleMain
	}
	id, _, ok := driver.SplitModelRef(ref)
	if !ok || !connectLine(ref) || p.removing(ref) {
		return false
	}
	for _, item := range p.items {
		if item.ProviderID == id && (item.Model == ref || item.Manual) {
			return connectCanBind(slot, item)
		}
	}
	return false
}

func (p *connectPanel) cycleReplacement(slot string, back bool) {
	var values []string
	if slot != providerconfig.RoleMain {
		values = append(values, "")
	}
	for _, item := range p.items {
		if item.Model != "" && connectCanBind(slot, item) && !p.removing(item.Model) && connectLine(item.Model) {
			values = append(values, item.Model)
		}
	}
	if len(values) == 0 {
		p.note = p.lang.text("无可选条目，可手填已启用的透传模型。主模型须保留可用引用", "No candidates. Enter an enabled pass-through reference. Main model is required.")
		return
	}
	cur, set := p.remove.replacements[slot]
	if !set {
		cur = p.binding(slot)
	}
	p.remove.replacements[slot] = connectCycle(values, cur, back)
}

func (p *connectPanel) reviewRemoval() {
	tr := p.lang.text
	var ops []providerconfig.Operation
	var details []string
	for _, slot := range p.remove.slots {
		ref, set := p.remove.replacements[slot]
		if !set || !p.canReplace(slot, ref) {
			p.note = tr("请先处理 ", "Resolve ") + slot + tr("，主模型不可空，不能改回待删项或其别名", " first. Main model is required. Exclude the deleted item and its aliases.")
			return
		}
		ops = append(ops, providerconfig.Operation{Op: "set_binding", Slot: slot, Ref: new(ref)})
		if ref == "" {
			ref = tr("清空", "Clear")
		}
		details = append(details, slot+" · "+p.binding(slot)+" → "+ref)
	}
	op := providerconfig.Operation{Op: "delete_provider", ProviderID: p.form.id}
	action := "删除实例"
	if p.remove.key != "" {
		action, op.Op, op.ModelKey = "删除模型", "delete_model", p.remove.key
		details = append(details, tr("删除模型参数和强度。若移除最后一个条目，实例将恢复模型名透传。", "Delete model settings and effort. Removing the last entry restores model name pass-through."))
	} else {
		details = append(details, tr("删除整个实例、模型和认证引用，原配置中的凭据明文将永久丢失。保留本地 env、文件及官方登录资料。", "Delete this instance, models and authentication references. Plaintext credentials in the configuration will be permanently lost. Local env, files and official sign-in data are kept."))
	}
	details = append(details, fmt.Sprintf(tr("同批变更 %d 个用途。原会话可能无法续聊，角色与工作流需另行核对。", "Update %d assignments together. Existing sessions may no longer resume. Check profiles and workflows separately."), len(ops)))
	p.reviewOps(action, p.removalTarget(), append(ops, op), details...)
}
