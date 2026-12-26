package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type connectOption struct {
	action, value, label, help string
}

func (p *connectPanel) choices() []connectOption {
	var rows []connectOption
	if !p.manage {
		for _, product := range connectProducts {
			group, help := "官方 Agent", "在官方程序中完成登录。可以手填模型，未经确认不会启动程序。"
			if product.driverID() == "native" {
				group, help = "直连 API", "可使用新密钥、环境变量引用或无需认证。未经确认不会联网。"
			}
			if product.id == "custom" {
				help = "先填写 HTTP(S) 基址、协议与模型，保存后可授权获取列表。"
			}
			rows = append(rows, connectOption{"product", product.id, product.name + "  ·  " + group, help})
		}
		if len(p.items) > 0 {
			rows = append(rows, connectOption{"manage", "", "管理已有连接 ›", "编辑已有实例，不创建副本。"})
		}
		return rows
	}
	seen := map[string]bool{}
	for _, item := range p.items {
		if seen[item.ProviderID] {
			continue
		}
		seen[item.ProviderID] = true
		label := item.ProviderID + "  ·  " + item.Driver
		if !item.Enabled {
			label += " · 已停用"
		}
		rows = append(rows, connectOption{"instance", item.ProviderID, label, item.DisplayName + " · 编辑已保存的连接，保留其他字段。"})
	}
	return append(rows, connectOption{"add", "", "＋ 新建连接", "为同一产品创建独立实例。"})
}

func (f *connectForm) loginText() string {
	if f.login == "local" {
		return "本机登录 · 共享本机账号"
	}
	return "隔离登录 · 独立认证目录"
}

func (f *connectForm) permissionText() string {
	if f.permission == "approval" {
		return "按需审批 · 程序决定何时询问"
	}
	return "完全授权 · 可执行命令并写入工作区外"
}

func (f *connectForm) authText() string {
	switch f.auth {
	case "none":
		return "无需 API 密钥"
	case "env":
		return "引用环境变量"
	case "secret":
		return "新密钥 · 独立变量"
	case "fill":
		return "仅补本地值 · " + f.env
	}
	c := f.original.Options.APIKey
	label := "保留原认证 · " + c.Source
	if c.Key != "" {
		label += " · " + c.Key
	}
	if c.ProcessOverride {
		label += " · 进程覆盖"
	} else if c.LocalSet {
		label += " · 本机已设"
	}
	return label
}

func (f *connectForm) nativeEffort() bool {
	if !f.native() {
		return false
	}
	switch strings.ToLower(f.protocol) {
	case "openai-chat", "openai-responses", "openai", "responses", "openai-chat-completions", "chat-completions", "openai-compatible", "openai-compat", "ollama", "lmstudio", "llamacpp", "vllm", "litellm":
		return true
	}
	return false
}

func (p *connectPanel) effortChoices(id string) []string {
	f := &p.form
	if f.nativeEffort() {
		if levels, ok := f.levels[id]; ok {
			return levels
		}
		return []string{"none", "minimal", "low", "medium", "high", "xhigh"}
	}
	if p.inspection && providerconfig.OfficialEffortDriver(f.product.id) {
		return f.levels[id]
	}
	return nil
}

func (p *connectPanel) modelOptions(rows []connectOption) []connectOption {
	f := &p.form
	seen := map[string]bool{}
	add := func(id, source string) {
		if seen[id] {
			return
		}
		seen[id] = true
		mark := "[ ] "
		if f.use == id {
			mark = "[★] "
		} else if slices.Contains(f.selected, id) {
			mark = "[✓] "
		}
		help := "Space 多选，Enter 选为下一轮并复核"
		label := mark + id
		if level, ok := f.efforts[id]; ok {
			if level == "" {
				level = "默认"
			} else if !f.native() && !slices.Contains(f.levels[id], level) {
				level += "（未核实）"
			}
			label += "  ·  " + level
		}
		if p.inspection && !f.native() && f.efforts[id] != "" {
			help += "，Backspace 恢复默认强度"
		}
		if len(p.effortChoices(id)) > 0 {
			help += "，← → 选强度"
			if f.nativeEffort() {
				help += "（请核对服务支持）"
			}
		} else if f.product.id == "antigravity" {
			help += "。强度包含在完整模型 ID 中"
		}
		rows = append(rows, connectOption{"model", id, label + "  ·  " + source, help})
	}
	for _, item := range p.items {
		if item.ProviderID == f.id && f.original != nil && item.Model != "" {
			add(strings.TrimPrefix(item.Model, f.id+"/"), "已保存")
		}
	}
	for _, id := range f.manual {
		add(id, "手填")
	}
	for _, id := range f.remote {
		add(id, "查询结果")
	}
	for _, id := range f.suggestions() {
		add(id, "离线建议")
	}
	for _, id := range f.selected {
		add(id, "已选")
	}
	return rows
}

func (p *connectPanel) options() []connectOption {
	if p.page == "choose" {
		return p.choices()
	}
	f := &p.form
	var rows []connectOption
	add := func(kind, value, label, help string) { rows = append(rows, connectOption{kind, value, label, help}) }
	secret := func() {
		value := "按 Enter 输入"
		if p.password.text != "" {
			value = "••••••••"
		}
		add("password", "", "API 密钥  ·  "+value, "仅在此掩码框输入。确认保存后先核对配置，再单独写入本地 env。")
	}
	if p.repair {
		secret()
		add("review", "", "复核并补密钥 ›", "保留已保存的实例与模型，只提交一次本地值。")
		return rows
	}
	if f.original == nil {
		add("id", f.id, "实例 ID  ·  "+f.id, "已避开现有 ID。可编辑，不会覆盖同名实例。")
	}
	if f.native() {
		if f.original == nil && (f.product.id == "custom" || f.product.id == "openai") {
			add("protocol", "", "协议  ·  "+f.protocol, "左右切换协议。更改目标会清空密钥和查询结果。")
		}
		if f.original == nil && f.product.id == "custom" {
			add("url", f.address, "HTTP(S) 基址  ·  "+f.address, "不能包含登录信息、查询参数或片段。HTTP 会明文传输。")
		}
		add("auth", "", "认证  ·  "+f.authText(), "左右切换。新密钥使用独立环境变量，保存前请核对原认证方式。")
		if f.auth == "env" {
			add("env", f.env, "环境变量名  ·  "+f.env, "只填名称，不在这里粘贴密钥。")
		}
		if f.auth == "secret" || f.auth == "fill" {
			secret()
		}
		if p.inspection && (f.original != nil || f.product.id != "custom" && f.auth == "secret") {
			add("discover", "", "获取账号模型  ·  联网 ›", "需再次确认目标，只查询列表，不发送对话。")
		}
	} else {
		if f.product.id != "antigravity" {
			add("login", "", "认证  ·  "+f.loginText(), "登录由官方程序完成。更换认证范围会清除原程序报告和强度。")
		}
		add("permission", "", "权限  ·  "+f.permissionText(), "按需审批仍可直接执行部分操作。严格只读请使用 Native plan。")
		program := f.program
		if program == "" {
			program = "请填绝对路径"
		}
		add("program", f.program, "官方程序  ·  "+program, "登录由官方程序完成。路径须为绝对路径且不含 .. 段。")
		if f.login == "local" && p.inspection && f.product.id != "kimi" {
			saved := f.original != nil && connectLogin(f.original) == "local" && f.original.Executable == f.program
			if saved {
				if providerconfig.OfficialEffortDriver(f.product.id) {
					add("account", "", "读取脱敏账户 ›", "启动已保存程序，可能联网。登录由官方管理。")
				}
				add("discover", "", "查询已存程序的模型 ›", "按实例与保存版本查询，可能联网。")
			}
			add("browse", "", "查找本机安装与模型 ›", "启动产品默认程序，可能联网。多安装可另选。")
			for _, program := range f.programs {
				add("install", program.ID, "选择安装  ·  "+program.Source+" "+program.Version+"  "+program.Executable, "确认后启动该安装并查询，成功后带入程序路径。")
			}
		}
	}
	add("manual", "", "＋ 手填模型 ID", "可包含 /，保留原始模型名，不加实例 ID。Enter 添加。")
	if p.view.State == "editable" {
		label := "保留原主模型"
		if f.bind {
			label = "将 ★ 设为主模型"
		}
		add("bind", "", "默认分配  ·  "+label, "仅明确选择时变更主模型，其他用途保持原样。")
	}
	add("review", "", fmt.Sprintf("复核下一轮  ·  已选 %d 项 ›", len(f.selected)), "★ 用于下一轮。下方可多选，建议不保证账号可用。")
	return p.modelOptions(rows)
}
