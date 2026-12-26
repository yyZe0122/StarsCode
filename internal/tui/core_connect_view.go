package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func connectTextLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return '�'
		}
		return r
	}, cleanCoreText(answerLine.Replace(s)))
}

func (m *coreModel) connectHints() string {
	tr := m.ui().text
	p := m.connect.panel
	switch {
	case m.connectWaiting() || p.page == "stop" || !p.current(m):
		return tr("Esc 关闭", "Esc close")
	case p.page == "receipt":
		return tr("Enter 查询回执 · Ctrl+U 人工核实 · Esc 保留", "Enter check receipt · Ctrl+U verify manually · Esc keep locked")
	case p.page == "report":
		return tr("↑↓ / PgUp PgDn 滚动 · Esc 返回", "↑↓ / PgUp PgDn scroll · Esc back")
	case p.edit != "":
		return tr("Enter 完成 · Ctrl+U 清空 · Esc 取消", "Enter done · Ctrl+U clear · Esc cancel")
	case p.page == "review" || p.page == "query" || p.page == "unlock":
		if p.armed {
			return tr("Enter 确认 · ← 取消确认 · Esc 返回", "Enter confirm · ← deselect · Esc back")
		}
		return tr("→ 准备确认 · ↑↓ 滚动 · Esc 返回", "→ select confirm · ↑↓ scroll · Esc back")
	case p.page == "form":
		return tr("↑↓ 移动 · Enter 选择 · Space 多选 · ←→ 切换/强度 · Esc 返回", "↑↓ move · Enter select · Space multi-select · ←→ switch/effort · Esc back")
	case p.page != "choose":
		return tr("↑↓ 移动 · Enter 选择 · ←→ 切换 · Esc 返回", "↑↓ move · Enter select · ←→ switch · Esc back")
	}
	return tr("↑↓ 移动 · Enter 继续 · Esc 关闭", "↑↓ move · Enter continue · Esc close")
}

func (m *coreModel) connectReportLines() []string {
	p := m.connect.panel
	report := p.report
	if p.from == "choose" {
		report = m.connectPermissions()
	}
	var lines []string
	for _, line := range report {
		lines = append(lines, strings.Split(ansi.Hardwrap(connectTextLine(line), max(1, m.width), true), "\n")...)
	}
	return lines
}

func (p *connectPanel) confirmLines(width int, l uiLanguage) []string {
	tr := l.text
	f, t := &p.form, p.plan.target
	var lines []string
	add := func(text string) {
		lines = append(lines, strings.Split(ansi.Hardwrap(connectTextLine(text), max(1, width), true), "\n")...)
	}
	if p.page == "unlock" {
		w := p.manualReceipt
		add(tr("人工核实 · 仅限以下原写入", "Manual verification · Only the original write below"))
		add(w.query.Method + " · " + w.target.description(l))
		add("Core " + w.query.OriginInstance)
		add(tr("请求 ", "Request ") + w.query.RequestID)
		if w.target.env != "" {
			add(tr("本地变量 ", "Local variable ") + w.target.env)
		}
		add(tr("请先独立核对原写入是否完成及实际影响。确认仅解除本笔锁定，不会重发、继续写密钥或选用模型。", "Independently verify the original write and its effects first. Confirming unlocks only this write. It will not resend, continue writing a key or select a model."))
		return lines
	}
	if p.page == "query" {
		id := f.id
		if p.request.provider != "" {
			id = p.request.provider
		}
		add(tr("确认查询 · ", "Confirm query · ") + id)
		if p.request.workspace != "" {
			add(tr("项目 · ", "Project · ") + p.request.workspace)
			add(tr("保存版本 · ", "Saved revision · ") + p.request.revision)
		}
		for _, line := range p.request.details {
			add(line)
		}
		add(p.request.description)
		add(tr("不会发送对话或保存配置，查询结果不保证账号可用。", "No conversation sent or configuration saved. Results do not guarantee account access."))
		return lines
	}
	if len(p.plan.summary) > 0 {
		add(tr("复核 · ", "Review · ") + t.description(l))
		for _, line := range p.plan.summary {
			add(line)
		}
		add(tr("只提交上列更改，未选用模型或发送草稿。", "Submit only the changes above. No model selected. Draft unsent."))
		add(tr("保存版本 · ", "Saved revision · ") + p.plan.apply.ExpectedRevision)
		return lines
	}
	action := tr("新增连接", "Add connection")
	if f.original != nil {
		action = tr("更新已有连接", "Update existing connection")
	}
	if p.plan.method() == "" {
		action = tr("只选用，配置不变", "Select only, keep configuration")
	}
	if p.repair || p.plan.method() == localipc.CredentialSet {
		action = tr("仅补本地密钥，保留已保存的配置", "Add local key only, keep saved configuration")
	}
	add(tr("复核 · ", "Review · ") + action + " · " + f.product.label(l) + " · " + t.id)
	if t.manage == "" {
		add(tr("下一轮 ★ ", "Next turn ★ ") + t.ref + tr(" · 保留草稿，尚不发送", " · Keep draft unsent"))
	} else {
		add(tr("仅保存，不改变下一轮选择，不发送草稿", "Save only. Keep the next-turn selection and draft unsent."))
	}
	if !p.repair {
		if f.original == nil && !f.native() {
			add(tr("允许读取配额 · ", "Allow quota checks · ") + l.connectOn(f.usage) + tr("（仅支持的官方程序）", " (supported official programs only)"))
		}
		if prev := f.original; prev != nil {
			if prev.DisplayName != f.display {
				add(tr("显示名 · ", "Display name · ") + prev.DisplayName + " → " + f.display + tr("（空则使用实例 ID）", " (blank uses the instance ID)"))
			}
			if prev.Enabled != f.enabled {
				add(tr("启用实例 · ", "Enable instance · ") + l.connectOn(f.enabled) + tr(" · 停用将阻止新执行和续接，不打断正在运行的轮次", " · Disabling blocks new runs and resumes. Active turns continue."))
			}
			if prev.UsageAccess != f.usage {
				add(tr("允许此实例读取官方配额 · ", "Allow official quota checks · ") + l.connectOn(f.usage) + tr(" · 关闭会清除配额缓存", " · Turning off clears cached quota"))
			}
		}
		switch {
		case p.view.State == "missing":
			add(tr("首次配置 · 同时设为主模型", "First setup · Also set as main model"))
		case t.main != p.view.Main:
			add(tr("更改主模型 · ", "Change main model · ") + p.view.Main + " → " + t.main)
		default:
			add(tr("主模型不变 · ", "Main model unchanged · ") + t.main)
		}
	}
	if f.native() {
		add(f.protocol + " · " + f.address)
		if f.original != nil && !p.repair {
			add(tr("请求路径 · ", "Request path · ") + f.path + tr(" · 响应格式 ", " · Response format ") + f.format + tr(" · Anthropic 版本 ", " · Anthropic version ") + f.version)
			if f.endpointChanged() {
				add(tr("外发目标已变更，旧会话可能无法续聊。请重新核实地址、认证和请求头。", "Recipient changed. Existing sessions may no longer resume. Verify address, authentication and headers again."))
			} else if f.original.Options.URLRedacted {
				add(tr("原地址或请求路径已脱敏，本次保留原值", "Original address or path redacted. Existing value kept."))
			}
			for _, line := range f.headers.changes(l) {
				add(tr("请求头 · ", "Header · ") + line)
			}
		}
		if strings.HasPrefix(strings.ToLower(f.address), "http://") {
			add(tr("注意 · HTTP 明文传输，请核对目标和凭据", "Warning · HTTP sends plaintext. Verify target and credentials."))
		}
		if t.addKey {
			add(tr("本地 env · 仅在配置回读一致后写入 ", "Local env · Verify the saved configuration before writing ") + t.env)
		} else {
			add(f.authText() + " " + t.env)
		}
		if !p.repair && f.original != nil && f.auth != "keep" && f.auth != "fill" {
			switch f.original.Options.APIKey.Source {
			case "literal":
				add(tr("注意 · 保存配置会永久删除原密钥明文，无法恢复", "Warning · Saving permanently deletes the original plaintext key. It cannot be recovered."))
			case "file":
				add(tr("将移除原密钥文件引用，保留文件，无法从这里恢复原路径", "Remove the key file reference and keep the file. The original path cannot be restored here."))
			case "env":
				add(tr("将更改密钥引用，保留原环境变量及其本地值", "Change the key reference. Keep the original variable and local value."))
			}
		}
	} else {
		if f.acp() {
			add(tr("程序和参数 · ", "Program and arguments · ") + f.commandText())
			add(tr("程序模式 · ", "Program mode · ") + f.mode + tr("（空则遵循程序默认）", " (blank uses program default)"))
			add(tr("请确认信任此程序和全部参数。可读取登录、项目和本机文件，可能联网。保存不会启动程序。", "Confirm you trust this program and all arguments. It can read sign-in data, projects and local files, and may go online. Saving does not start it."))
			if f.original != nil && f.commandChanged() {
				add(tr("程序或参数更改，原模式、强度与可选档位将清除，请重新检查并新建对话。", "Program or arguments changed. Previous mode, effort and available levels will be cleared. Check again and start a new chat."))
			}
		} else {
			add(tr("程序 · ", "Program · ") + f.program)
			add(f.loginText() + tr(" · 请在官方程序完成登录", " · Sign in with the official program"))
		}
		add(f.permissionText())
		if f.product.id == "antigravity" && f.permission == "approval" {
			add(tr("请在官方 CLI 使用 Default，无现场审批通道", "Use Default in the official CLI. Live approvals unavailable."))
		}
		if old := f.original; old != nil {
			if !f.acp() && (f.program != old.Executable || f.login != connectLogin(old)) {
				add(tr("程序或登录范围变更 · 原强度和可用档位需重新核对", "Program or sign-in scope changed · Recheck effort and available levels."))
			}
			for _, id := range old.ModelIDs {
				if !slices.Contains(f.selected, id) {
					add(tr("移出目录并移除强度 · ", "Remove from catalog and clear effort · ") + id + tr("（保留用途绑定）", " (keep assignments)"))
				}
			}
		}
	}
	if !p.repair {
		add(fmt.Sprintf(tr("选中 %d 个模型 · 发送时由 Core 核验", "Selected %d models · Core verifies at send time"), len(f.selected)))
		for _, id := range f.selected {
			label := "  " + id
			if level, ok := f.efforts[id]; ok {
				if level == "" {
					level = tr("恢复默认", "Restore default")
				}
				label += tr(" · 强度 ", " · Effort ") + level
			}
			if levels := f.levels[id]; len(levels) > 0 {
				label += tr(" · 档位 ", " · Levels ") + strings.Join(levels, " / ")
			}
			add(label)
		}
	}
	if p.plan.apply.ExpectedRevision != "" {
		add(tr("保存版本 · ", "Saved revision · ") + p.plan.apply.ExpectedRevision)
	}
	return lines
}

func (p *connectPanel) detail(row connectOption) []string {
	tr := p.lang.text
	details := []string{row.help}
	if p.page != "form" {
		return details
	}
	f := &p.form
	if f.native() {
		details = append(details, f.protocol+" · "+f.address)
		if f.original != nil && f.original.Options.URLRedacted && f.address == "" {
			details = append(details, tr("地址已脱敏，请重填基址并核对路径后修改认证。", "Address redacted. Re-enter the base URL and check the path before editing authentication."))
		}
	} else if f.acp() {
		details = append(details, f.permissionText(), f.commandText())
	} else {
		details = append(details, f.loginText()+tr(" · 官方程序负责登录", " · Sign-in managed by the official program"), f.permissionText())
	}
	if !p.inspection {
		details = append(details, tr("离线 · 无独立检查连接或 inspection 权限", "Offline · No separate inspection connection or permission"))
	} else if f.product.id == "custom" && f.original == nil {
		details = append(details, tr("自定义连接保存后可授权查询", "Save this custom connection before authorizing a query."))
	}
	if f.use != "" {
		details = append(details, tr("★ 下一轮 · ", "★ Next turn · ")+f.id+"/"+f.use)
	}
	return details
}

func (m *coreModel) connectText() string {
	l := m.ui()
	tr := l.text
	p := m.connect.panel
	width, budget := m.width, max(1, m.outputAndPanelHeight()-1)
	var lines []string
	add := func(s string) { lines = append(lines, ansi.Truncate(connectTextLine(s), width, "…")) }
	if p.page == "stop" {
		add(p.note)
	} else if !p.current(m) {
		add(tr("连接或授权已变更，请关闭后重新打开", "Connection or permissions changed. Close and reopen."))
	} else if p.job != nil {
		add(tr("模型连接 · 正在", "Connections · ") + p.job.label(l) + "…")
		if m.connect.pending != nil {
			add(tr("不要重复提交，关闭后仍会保留待核实写入", "Do not resubmit. Pending writes remain locked after closing."))
		}
	} else if p.page == "receipt" {
		w := m.connect.pending
		switch {
		case w.job != nil:
			add(tr("原写入处理中，保持锁定", "Original write in progress. Still locked."))
		case w.late != nil:
			add(tr("原操作已有回复 · Enter 查看并确认", "Reply received · Enter review and acknowledge"))
		default:
			add(tr("写入待核实 · Enter 只查询原请求，不重发", "Write unverified · Enter checks only the original request. No resend."))
		}
		add(w.query.Method + " · " + w.target.description(l))
		add("Core " + w.query.OriginInstance)
		if w.query.RequestID != "" {
			add(tr("请求 ", "Request ") + w.query.RequestID)
			add(tr("Ctrl+U · 已独立核对原操作后人工解除", "Ctrl+U · Unlock manually only after independent verification"))
		}
		if p.note != "" {
			add(p.note)
		}
	} else if p.page == "report" {
		return m.pagedPanel(m.connectReportLines(), p.scroll, []string{ansi.Truncate(tr("↑↓ 滚动 · Esc 返回", "↑↓ scroll · Esc back"), width, "…")})
	} else if p.page == "review" || p.page == "query" || p.page == "unlock" {
		action := tr("→ 继续确认 · Esc 返回", "→ select confirm · Esc back")
		if p.armed {
			action = tr("Enter 确认保存并选用", "Enter save and select")
			if p.page == "query" {
				action = tr("Enter 授权本次查询", "Enter authorize this query")
			} else if p.page == "unlock" {
				action = tr("Enter 已人工核实，解除本笔锁定", "Enter verified manually, unlock this write")
			} else if p.plan.target.manage != "" {
				label, _ := p.plan.target.display(l)
				action = tr("Enter 确认", "Enter confirm · ") + label
			} else if p.plan.method() == "" {
				action = tr("Enter 确认选用", "Enter confirm selection")
			} else if p.repair {
				action = tr("Enter 确认补密钥并选用", "Enter add key and select")
			}
		}
		body := p.confirmLines(width, l)
		if len(body) > m.panelPage([]string{""}) {
			action += tr(" · ↑↓ 滚动查看全部", " · ↑↓ scroll for more")
		}
		return m.pagedPanel(body, p.scroll, []string{m.connectRow(ansi.Truncate("› "+action, width, "…"), p.armed)})
	} else {
		rows := p.options()
		focus := min(p.focus, len(rows)-1)
		row := rows[focus]
		title := tr("1 · 新建连接", "1 · New connection")
		if p.manage {
			title = tr("1 · 管理已有连接", "1 · Manage connections")
		}
		switch p.page {
		case "form":
			title = "2 · " + p.form.product.label(l) + "  /  " + p.form.id
		case "advanced":
			title = tr("HTTP 模型 · ", "HTTP model · ") + p.form.id + "/" + p.model.key
		case "credential":
			title = tr("本地凭据 · ", "Local credentials · ") + p.form.id
		case "remove":
			title = tr("删除与改绑 · ", "Delete and reassign · ") + p.removalTarget()
		case "roles":
			title = tr("登记本机职责", "Register local role")
		case "mcp":
			title = tr("工具与 MCP", "Tools and MCP")
		case "server":
			title = tr("MCP 服务 · ", "MCP server · ") + p.server.id
		}
		if p.repair {
			title = tr("配置已保存 · 仅补密钥 · ", "Configuration saved · Add key only · ") + p.plan.target.id
		}
		add(fmt.Sprintf("%s   %d/%d", title, focus+1, len(rows)))
		if p.note != "" {
			add(p.note)
		}
		if p.edit != "" {
			add(row.label)
			if p.edit == "password" {
				mask := "▏"
				if p.password.text != "" {
					mask = "••••••••▏"
				}
				add("  " + mask)
			} else {
				add(coreAnswerEditorText(p.editor, width))
			}
			add(row.help)
		} else {
			wide := width >= corePickerColumns
			list, detail := width, width
			if wide {
				list = width / 2
				detail = width - list - 3
			}
			var info []string
			for _, line := range p.detail(row) {
				info = append(info, strings.Split(ansi.Hardwrap(connectTextLine(line), detail, true), "\n")...)
			}
			room := max(1, budget-len(lines))
			if !wide {
				room = max(1, room-min(4, len(info)))
			}
			count := min(len(rows), room)
			start := min(max(0, focus-count/2), len(rows)-count)
			total := count
			if wide {
				total = max(total, min(room, len(info)))
			}
			for i := 0; i < total; i++ {
				line := ""
				if i < count {
					selected := i+start == focus
					mark := "  "
					if selected {
						mark = "› "
					}
					line = m.connectRow(ansi.Truncate(mark+connectTextLine(rows[start+i].label), list, "…"), selected)
				}
				if wide {
					line += strings.Repeat(" ", max(0, list-ansi.StringWidth(line))) + muted.Render(" │ ")
					if i < len(info) {
						line += info[i]
					}
				}
				lines = append(lines, line)
			}
			if !wide {
				lines = append(lines, info...)
			}
		}
	}
	return strings.Join(lines[:min(len(lines), budget)], "\n")
}
