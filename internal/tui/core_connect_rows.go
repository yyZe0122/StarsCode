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
	tr := p.lang.text
	var rows []connectOption
	if !p.manage {
		for _, product := range connectProducts {
			group, help := tr("官方 Agent", "Official Agent"), tr("在官方程序中完成登录。可以手填模型，未经确认不会启动程序。", "Sign in with the official program. Enter model IDs manually or confirm before launching.")
			if product.driverID() == "native" {
				group, help = tr("直连 API", "Direct API"), tr("可使用新密钥、环境变量引用或无需认证。未经确认不会联网。", "Use a new key, an environment variable or no authentication. Network access requires confirmation.")
			}
			if product.id == "custom" {
				help = tr("先填写 HTTP(S) 基址、协议与模型，保存后可授权获取列表。", "Enter an HTTP(S) base URL, protocol and model. Save before authorizing model discovery.")
			}
			rows = append(rows, connectOption{"product", product.id, product.label(p.lang) + "  ·  " + group, help})
		}
		rows = append(rows, connectOption{"acp", connectACP.id, tr("通用 ACP  ·  本机程序", "Generic ACP  ·  Local program"), tr("手填已安装程序和参数，确认信任后保存。检查仅由你手动发起。", "Enter an installed program and its arguments. Confirm trust to save. Checks are manual.")})
		if p.view.State == "editable" {
			rows = append(rows, connectOption{"manage", "", tr("管理已有连接 ›", "Manage connections ›"), tr("编辑已有实例，不创建副本。", "Edit a saved instance without creating a copy.")})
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
			label += tr(" · 已停用", " · Disabled")
		}
		rows = append(rows, connectOption{"instance", item.ProviderID, label, item.DisplayName + tr(" · 编辑已保存的连接，保留其他字段。", " · Edit this connection. Other fields are preserved.")})
	}
	return append(rows, connectOption{"add", "", tr("＋ 新建连接", "＋ New connection"), tr("为同一产品创建独立实例。", "Create a separate instance of the same product.")},
		connectOption{"mcp", "", tr("工具与 MCP ›", "Tools and MCP ›"), tr("总开关、服务、工具过滤与手动探测。", "Master switch, servers, tool filters and manual probes.")},
		connectOption{"roles", "", tr("登记职责 ›", "Register role ›"), tr("查看并单独登记本机职责，不修改模板。", "View and register local roles without changing profiles.")},
		connectOption{"permissions", "", tr("有效权限摘要 ›", "Effective permissions ›"), tr("分别核对已保存规则和所看轮次的权限。", "Review saved rules and permissions for the displayed turn separately.")})
}

func (f *connectForm) loginText() string {
	tr := f.lang.text
	if f.login == "local" {
		return tr("本机登录 · 共享本机账号", "Local sign-in · Shared local account")
	}
	return tr("隔离登录 · 独立认证目录", "Isolated sign-in · Separate auth directory")
}

func (f *connectForm) permissionText() string {
	tr := f.lang.text
	if f.acp() {
		return tr("权限由程序管理 · 以当前系统用户权限运行，无法保证逐项审批", "Program-managed permissions · Runs as the current OS user. Per-action approval is not guaranteed.")
	}
	if f.permission == "approval" {
		return tr("按需审批 · 程序决定何时询问", "On-demand approval · Program decides when to ask")
	}
	return tr("完全授权 · 可执行命令并写入工作区外", "Full access · Can run commands and write outside the workspace")
}

func (f *connectForm) authText() string {
	tr := f.lang.text
	switch f.auth {
	case "choose":
		return tr("目标已改变 · 请重选认证", "Target changed · Reselect authentication")
	case "none":
		return tr("无需 API 密钥", "No API key required")
	case "env":
		return tr("引用环境变量", "Environment variable")
	case "secret":
		return tr("新密钥 · 独立变量", "New key · Dedicated variable")
	case "fill":
		return tr("仅补本地值 · ", "Fill local value only · ") + f.env
	}
	c := f.original.Options.APIKey
	label := tr("保留原认证 · ", "Keep authentication · ") + c.Source
	if privateText(c.Key) {
		label += " · ••••"
	} else if c.Key != "" {
		label += " · " + c.Key
	}
	if c.ProcessOverride {
		label += tr(" · 进程覆盖", " · Process override")
	} else if c.LocalSet {
		label += tr(" · 本机已设", " · Set locally")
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
		if f.aliases[id] != "" {
			return nil
		}
		if levels, ok := f.levels[id]; ok {
			return levels
		}
		return []string{"none", "minimal", "low", "medium", "high", "xhigh"}
	}
	if f.acp() || p.inspection && providerconfig.OfficialEffortDriver(f.product.id) {
		if f.observedModel == id {
			return f.observedLevels
		}
		return f.levels[id]
	}
	return nil
}

func (p *connectPanel) modelOptions(rows []connectOption) []connectOption {
	tr := p.lang.text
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
		help := tr("Space 多选，Enter 选为下一轮并复核", "Space select multiple, Enter review for next turn")
		if f.native() && f.original != nil {
			help = tr("F2 高级编辑或删除，Enter 选为下一轮并复核", "F2 edit or remove, Enter review for next turn")
		}
		label := mark + id
		if level, ok := f.efforts[id]; ok {
			if level == "" {
				level = tr("默认", "Default")
			} else if !f.native() && !slices.Contains(f.levels[id], level) {
				level += tr("（未核实）", " (unverified)")
			}
			label += "  ·  " + level
		}
		if (p.inspection || f.acp()) && !f.native() && f.efforts[id] != "" {
			help += tr("，Backspace 恢复默认强度", ", Backspace reset effort")
		}
		if len(p.effortChoices(id)) > 0 {
			help += tr("，← → 选强度", ", ← → effort")
			if f.nativeEffort() {
				help += tr("（请核对服务支持）", " (check service support)")
			}
		} else if f.product.id == "antigravity" {
			help += tr("。强度包含在完整模型 ID 中", ". Effort is part of the full model ID")
		}
		rows = append(rows, connectOption{"model", id, label + "  ·  " + source, help})
	}
	for _, item := range p.items {
		if item.ProviderID == f.id && f.original != nil && item.Model != "" {
			add(strings.TrimPrefix(item.Model, f.id+"/"), tr("已保存", "Saved"))
		}
	}
	for _, id := range f.manual {
		add(id, tr("手填", "Manual"))
	}
	for _, id := range f.remote {
		add(id, tr("查询结果", "Query result"))
	}
	for _, id := range f.suggestions() {
		add(id, tr("离线建议", "Offline suggestion"))
	}
	for _, id := range f.selected {
		add(id, tr("已选", "Selected"))
	}
	return rows
}

func (p *connectPanel) options() []connectOption {
	tr := p.lang.text
	switch p.page {
	case "choose":
		return p.choices()
	case "advanced":
		return p.model.options(p.lang)
	case "remove":
		return p.removalOptions()
	case "credential":
		return p.credentialOptions()
	case "roles":
		return p.roleOptions()
	case "mcp":
		return p.mcpOptions()
	case "server":
		return p.server.options(p.inspection, p.lang)
	}
	f := &p.form
	var rows []connectOption
	add := func(kind, value, label, help string) { rows = append(rows, connectOption{kind, value, label, help}) }
	secret := func() {
		value := tr("按 Enter 输入", "Enter to type")
		if p.password.text != "" {
			value = "••••••••"
		}
		add("password", "", tr("API 密钥  ·  ", "API key  ·  ")+value, tr("仅在此掩码框输入。确认保存后先核对配置，再单独写入本地 env。", "Use only this masked field. On confirmation, verify the configuration before writing the key separately to local env."))
	}
	if p.repair {
		secret()
		add("review", "", tr("复核并补密钥 ›", "Review and add key ›"), tr("保留已保存的实例与模型，只提交一次本地值。", "Keep the saved instance and models. Submit the local value once."))
		return rows
	}
	if f.original == nil {
		add("id", f.id, tr("实例 ID  ·  ", "Instance ID  ·  ")+f.id, tr("已避开现有 ID。可编辑，不会覆盖同名实例。", "Suggested ID is unused. Editing it cannot overwrite an existing instance."))
	} else {
		add("display", f.display, tr("显示名 · ", "Display name · ")+f.display, tr("清空后使用实例 ID。现有模型引用不变。", "Clear to use the instance ID. Model references stay unchanged."))
		add("enabled", "", tr("启用实例 · ", "Enable instance · ")+p.lang.connectOn(f.enabled), tr("停用后不能新建或续接，不打断正在运行的轮次。", "Disabling blocks new runs and resumes. Active turns continue."))
	}
	if !f.native() {
		add("usage", "", tr("允许读取配额 · ", "Allow quota checks · ")+p.lang.connectOn(f.usage), tr("仅对支持配额查询的官方程序生效。关闭后清除配额缓存，不影响轮次统计。", "For supported official programs only. Turning off clears cached quota and keeps turn usage."))
	}
	if f.native() {
		if f.original != nil || f.product.id == "custom" || f.product.id == "openai" {
			add("protocol", "", tr("协议  ·  ", "Protocol  ·  ")+f.protocol, tr("左右切换协议。更改目标会清空密钥和查询结果。", "← → change protocol. Changing target clears key and query results."))
		}
		if f.original != nil || f.product.id == "custom" {
			add("url", f.address, tr("HTTP(S) 基址  ·  ", "HTTP(S) base URL  ·  ")+f.address, tr("不能包含登录信息、查询参数或片段。HTTP 会明文传输。", "No credentials, query or fragment. HTTP sends data in plaintext."))
		}
		if f.original != nil {
			add("path", f.path, tr("请求路径 · ", "Request path · ")+f.path, tr("留空使用默认路径。修改目标会清除原认证和请求头。", "Blank uses the default path. Changing target clears authentication and headers."))
			add("format", "", tr("默认响应格式 · ", "Default response format · ")+f.format, tr("仅 Chat，空值使用默认设置。", "Chat only. Leave blank for the default."))
			add("version", f.version, tr("Anthropic 版本 · ", "Anthropic version · ")+f.version, tr("留空使用默认版本。", "Leave blank for the default version."))
			rows = f.headers.rows(rows, false, p.lang)
		}
		add("auth", "", tr("认证  ·  ", "Authentication  ·  ")+f.authText(), tr("左右切换。新密钥使用独立环境变量，保存前请核对原认证方式。", "← → change. New keys use a dedicated variable. Check the original settings before saving."))
		if f.auth == "env" {
			add("env", f.env, tr("环境变量名  ·  ", "Variable name  ·  ")+f.env, tr("只填名称，不在这里粘贴密钥。", "Enter the name only. Never paste a key here."))
		}
		if f.auth == "secret" || f.auth == "fill" {
			secret()
		}
		if f.original != nil {
			rows = p.credentialRows(rows)
			add("advanced", f.use, tr("HTTP 模型高级编辑 ›", "Advanced HTTP model settings ›"), tr("编辑 ★ 模型，或在下方任意模型行按 F2。", "Edit the ★ model or press F2 on any model below."))
		}
		if p.inspection && f.enabled && (f.original != nil || f.product.id != "custom" && f.auth == "secret") {
			add("discover", "", tr("获取账号模型  ·  联网 ›", "Fetch account models  ·  Online ›"), tr("需再次确认目标，只查询列表，不发送对话。", "Review the target again. Fetches only the model list. No conversation is sent."))
		}
	} else if f.acp() {
		add("program", f.program, tr("本机 ACP 程序 · ", "Local ACP program · ")+f.program, tr("请输入可信程序或解释器的绝对路径。登录和权限由程序管理。", "Enter an absolute path to a trusted program or interpreter. It manages sign-in and permissions."))
		value := connectList(f.args)
		label := value
		if f.keepsPrivateArgs() {
			value, label = "", tr("•••• · 疑似凭据，保留原参数", "•••• · Possible credential, keep saved arguments")
		}
		add("args", value, tr("有序参数 · ", "Ordered arguments · ")+label, tr("JSON 字符串数组，[] 清空。保留空格，不经 Shell。严禁填写密钥。", "JSON string array. [] clears. Spaces preserved, no shell. Never enter keys."))
		if f.commandChanged() {
			add("trust", "", tr("信任程序和参数 · ", "Trust program and arguments · ")+p.lang.connectOn(f.trusted), tr("核对绝对路径与整组参数。程序可读取本机登录、项目配置及当前用户可访问的文件。", "Review the full path and all arguments. The program can read local sign-in data, project settings and files accessible to this user."))
		} else if p.inspection && f.enabled && !f.keepsPrivateArgs() {
			add("inspectACP", "", tr("手动检查已保存程序 ›", "Check saved program manually ›"), tr("仅在可信项目中检查。程序可联网或创建空会话。", "Use only in a trusted project. May go online or create an empty session."))
		}
		if f.original != nil {
			add("acpMode", "", tr("程序模式 · ", "Program mode · ")+f.mode, tr("← → 选择检查报告中的模式或留空使用默认。程序模式不能证明权限。", "← → choose a reported mode. Blank uses the default. A mode does not establish permissions."))
		}
	} else {
		if f.product.id != "antigravity" {
			add("login", "", tr("认证  ·  ", "Authentication  ·  ")+f.loginText(), tr("登录由官方程序完成。更换认证范围会清除原程序报告和强度。", "Sign in with the official program. Changing sign-in scope clears its report and effort settings."))
		}
		add("permission", "", tr("权限  ·  ", "Permissions  ·  ")+f.permissionText(), tr("按需审批仍可直接执行部分操作。严格只读请使用 Native plan。", "On-demand approval still allows some actions directly. Use Native plan for strict read-only access."))
		program := f.program
		if program == "" {
			program = tr("请填绝对路径", "Enter an absolute path")
		}
		add("program", f.program, tr("官方程序  ·  ", "Official program  ·  ")+program, tr("登录由官方程序完成。路径须为绝对路径且不含 .. 段。", "Sign in with the official program. Use an absolute path without .. segments."))
		if f.login == "local" && p.inspection && f.product.id != "kimi" && f.enabled && (f.original == nil || f.original.Enabled) {
			saved := f.original != nil && connectLogin(f.original) == "local" && f.original.Executable == f.program
			if saved {
				if providerconfig.OfficialEffortDriver(f.product.id) {
					add("account", "", tr("读取脱敏账户 ›", "Read masked account ›"), tr("启动已保存程序，可能联网。登录由官方管理。", "Launch the saved program. It manages sign-in and may go online."))
				}
				add("discover", "", tr("查询已存程序的模型 ›", "Fetch models from saved program ›"), tr("按实例与保存版本查询，可能联网。", "Check the instance and saved revision. May go online."))
			}
			add("browse", "", tr("查找本机安装与模型 ›", "Find local installs and models ›"), tr("启动产品默认程序，可能联网。多安装可另选。", "Launch the default program. May go online. Choose an installation if several are found."))
			for _, program := range f.programs {
				add("install", program.ID, tr("选择安装  ·  ", "Select installation  ·  ")+program.Source+" "+program.Version+"  "+program.Executable, tr("确认后启动该安装并查询，成功后带入程序路径。", "Confirm to launch and query this installation. Its path is filled in on success."))
			}
		}
	}
	add("manual", "", tr("＋ 手填模型 ID", "＋ Enter model ID"), tr("可包含 /，保留原始模型名，不加实例 ID。Enter 添加。", "Enter the original name, including any /, without the instance ID. Enter adds it."))
	if p.view.State == "editable" {
		label := tr("保留原主模型", "Keep main model")
		if f.bind {
			label = tr("将 ★ 设为主模型", "Set ★ as main model")
		}
		add("bind", "", tr("默认分配  ·  ", "Default assignment  ·  ")+label, tr("仅明确选择时变更主模型，其他用途保持原样。", "Change the main model only when selected. Other assignments stay unchanged."))
	}
	if f.original != nil {
		add("saveOnly", "", tr("仅保存连接和目录 ›", "Save connection and catalog only ›"), tr("保留草稿及下一轮选择，不会发送。", "Keep draft and next-turn selection. Nothing sent."))
		add("removeProvider", "", tr("删除实例…", "Delete instance…"), tr("先核对全部用途和替代模型。不会清理本地 env 和登录资料。", "Review all assignments and replacements first. Local env and sign-in data are kept."))
	}
	add("review", "", fmt.Sprintf(tr("复核下一轮  ·  已选 %d 项 ›", "Review next turn  ·  %d selected ›"), len(f.selected)), tr("★ 用于下一轮。下方可多选，建议不保证账号可用。", "★ is for the next turn. Select multiple models below. Suggestions do not guarantee account access."))
	return p.modelOptions(rows)
}
