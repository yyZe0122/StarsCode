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
	p := m.connect.panel
	switch {
	case m.connectWaiting() || p.page == "stop" || !p.current(m):
		return "Esc 关闭"
	case p.page == "receipt":
		return "Enter 核实原写入 · Esc 关闭并保留"
	case p.edit != "":
		return "Enter 完成 · Ctrl+U 清空 · Esc 取消"
	case p.page == "review" || p.page == "query":
		if p.armed {
			return "Enter 确认 · ← 取消确认 · Esc 返回"
		}
		return "→ 准备确认 · ↑↓ 滚动 · Esc 返回"
	case p.page == "form":
		return "↑↓ 移动 · Enter 选择 · Space 多选 · ←→ 切换/强度 · Esc 返回"
	}
	return "↑↓ 移动 · Enter 继续 · Esc 关闭"
}

func (p *connectPanel) confirmLines(width int) []string {
	f, t := &p.form, p.plan.target
	var lines []string
	add := func(text string) {
		lines = append(lines, strings.Split(ansi.Hardwrap(connectTextLine(text), width, true), "\n")...)
	}
	if p.page == "query" {
		add("确认查询 · " + f.id)
		add(p.request.description)
		add("不会发送对话或保存配置，查询结果不保证账号可用。")
		return lines
	}
	action := "新增连接"
	if f.original != nil {
		action = "更新已有连接"
	}
	if p.plan.method() == "" {
		action = "只选用，配置不变"
	}
	if p.repair || p.plan.method() == localipc.CredentialSet {
		action = "仅补本地密钥，保留已保存的配置"
	}
	add("复核 · " + action + " · " + f.product.name + " · " + t.id)
	add("下一轮 ★ " + t.ref + " · 保留草稿，尚不发送")
	if !p.repair {
		switch {
		case p.view.State == "missing":
			add("首次配置 · 同时设为主模型")
		case t.main != p.view.Main:
			add("更改主模型 · " + p.view.Main + " → " + t.main)
		default:
			add("主模型不变 · " + t.main)
		}
	}
	if f.native() {
		add(f.protocol + " · " + f.address)
		if strings.HasPrefix(strings.ToLower(f.address), "http://") {
			add("注意 · HTTP 明文传输，请核对目标和凭据")
		}
		if t.addKey {
			add("本地 env · 仅在配置回读一致后写入 " + t.env)
		} else {
			add(f.authText() + " " + t.env)
		}
		if f.original != nil && f.auth != "keep" && f.auth != "fill" {
			switch f.original.Options.APIKey.Source {
			case "literal":
				add("注意 · 保存配置会永久删除原密钥明文，无法恢复")
			case "file":
				add("将移除原密钥文件引用，保留文件，无法从这里恢复原路径")
			case "env":
				add("将更改密钥引用，保留原环境变量及其本地值")
			}
		}
		for _, op := range p.plan.apply.Ops {
			if op.Op == "delete_model" {
				add("移除模型及其选项 · " + op.ModelKey)
			}
		}
	} else {
		add("程序 · " + f.program)
		add(f.loginText() + " · 请在官方程序完成登录")
		add(f.permissionText())
		if f.product.id == "antigravity" && f.permission == "approval" {
			add("请在官方 CLI 使用 Default，无现场审批通道")
		}
		if old := f.original; old != nil {
			if f.program != old.Executable || f.login != connectLogin(old) {
				add("程序或登录范围变更 · 原强度和可用档位需重新核对")
			}
			for _, id := range old.ModelIDs {
				if !slices.Contains(f.selected, id) {
					add("移出目录并移除强度 · " + id + "（保留用途绑定）")
				}
			}
		}
	}
	if !p.repair {
		add(fmt.Sprintf("选中 %d 个模型 · 发送时由 Core 核验", len(f.selected)))
		for _, id := range f.selected {
			label := "  " + id
			if level, ok := f.efforts[id]; ok {
				if level == "" {
					level = "恢复默认"
				}
				label += " · 强度 " + level
			}
			if levels := f.levels[id]; len(levels) > 0 {
				label += " · 档位 " + strings.Join(levels, " / ")
			}
			add(label)
		}
	}
	return lines
}

func (p *connectPanel) detail(row connectOption) []string {
	details := []string{row.help}
	if p.page != "form" {
		return details
	}
	f := &p.form
	if f.native() {
		details = append(details, f.protocol+" · "+f.address)
	} else {
		details = append(details, f.loginText()+" · 官方程序负责登录", f.permissionText())
	}
	if !p.inspection {
		details = append(details, "离线 · 无独立检查连接或 inspection 权限")
	} else if f.product.id == "custom" && f.original == nil {
		details = append(details, "自定义连接保存后可授权查询")
	}
	if f.use != "" {
		details = append(details, "★ 下一轮 · "+f.id+"/"+f.use)
	}
	return details
}

func (m *coreModel) connectText() string {
	p := m.connect.panel
	width, budget := m.width, max(1, m.outputAndPanelHeight()-1)
	var lines []string
	add := func(s string) { lines = append(lines, ansi.Truncate(connectTextLine(s), width, "…")) }
	if p.page == "stop" {
		add(p.note)
	} else if !p.current(m) {
		add("连接或授权已变更，请关闭后重新打开")
	} else if p.job != nil {
		add("模型连接 · 正在" + p.job.kind + "…")
		if m.connect.pending != nil {
			add("不要重复提交，关闭后仍会保留待核实写入")
		}
	} else if p.page == "receipt" {
		w := m.connect.pending
		switch {
		case w.job != nil:
			add("原写入处理中，保持锁定")
		case w.late != nil:
			add("原操作已有回复 · Enter 查看并确认")
		default:
			add("写入待核实 · Enter 只查询原请求，不重发")
		}
		add(w.query.Method + " · " + w.target.ref)
		if w.query.RequestID != "" {
			add("请求 " + w.query.RequestID)
		}
		if p.note != "" {
			add(p.note)
		}
	} else if p.page == "review" || p.page == "query" {
		action := "→ 继续确认 · Esc 返回"
		if p.armed {
			action = "Enter 确认保存并选用"
			if p.page == "query" {
				action = "Enter 授权本次查询"
			} else if p.plan.method() == "" {
				action = "Enter 确认选用"
			} else if p.repair {
				action = "Enter 确认补密钥并选用"
			}
		}
		body := p.confirmLines(width)
		if len(body) > m.panelPage([]string{""}) {
			action += " · ↑↓ 滚动查看全部"
		}
		return m.pagedPanel(body, p.scroll, []string{m.connectRow(ansi.Truncate("› "+action, width, "…"), p.armed)})
	} else {
		rows := p.options()
		focus := min(p.focus, len(rows)-1)
		row := rows[focus]
		title := "1 · 新建连接"
		if p.manage {
			title = "1 · 管理已有连接"
		}
		if p.page == "form" {
			title = "2 · " + p.form.product.name + "  /  " + p.form.id
		}
		if p.repair {
			title = "配置已保存 · 仅补密钥 · " + p.plan.target.id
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
