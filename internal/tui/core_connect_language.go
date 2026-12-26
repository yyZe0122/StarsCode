package tui

// Job kinds also route completions and cancellations. Translate only the label.
func (j *connectJob) label(l uiLanguage) string {
	if !l {
		return j.kind
	}
	switch j.kind {
	case "读取本机配置":
		return "Loading local configuration"
	case "读取连接":
		return "Loading connection"
	case "读取模型":
		return "Loading model"
	case "读取 MCP":
		return "Loading MCP settings"
	case "读取职责":
		return "Loading roles"
	case "查询":
		return "Querying"
	case "保存并核对目录":
		return "Saving and checking catalog"
	case "核实原写入回执":
		return "Checking original write receipt"
	}
	return j.kind
}

// Keep the original target intact, including when a receipt is reopened
// after a language change. Only the TUI's own action and field names vary.
func (t connectTarget) display(l uiLanguage) (action, ref string) {
	if !l {
		return t.manage, t.ref
	}
	action, ref = t.manage, t.ref
	switch t.manage {
	case "保存连接":
		action = "Save connection"
	case "登记职责":
		action = "Register role"
	case "删除实例":
		action = "Delete instance"
	case "删除模型":
		action = "Delete model"
	case "保存 HTTP 模型":
		action = "Save HTTP model"
	case "添加本地值":
		action = "Add local value"
	case "替换本地值":
		action = "Replace local value"
	case "删除本地值":
		action = "Delete local value"
	case "MCP 总开关 · 开启":
		action, ref = "Enable MCP", "All servers"
	case "MCP 总开关 · 关闭":
		action, ref = "Disable MCP", "All servers"
	case "保存 MCP 服务":
		action = "Save MCP server"
	case "删除 MCP 服务":
		action = "Delete MCP server"
	}
	if t.credential != "" {
		ref = t.id + " · " + l.credentialField(t.header) + " · " + t.env
	}
	return action, ref
}

func (t connectTarget) description(l uiLanguage) string {
	action, ref := t.display(l)
	if l && action == "" {
		return ref
	}
	return action + " · " + ref
}
