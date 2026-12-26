package tui

import (
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type connectServer struct {
	id                    string
	saved                 *providerconfig.MCPServerView
	enabled               bool
	kind, target, timeout string
	// nil preserves the private argument list. [] explicitly clears it.
	args, allow, deny []string
	refs              connectRefs
}

func connectList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(values)
	return string(b)
}

func (l uiLanguage) connectReadList(text string, filters bool) ([]string, string) {
	tr := l.text
	var values []any
	if !driver.ValidJSONUnicode([]byte(text)) || json.Unmarshal([]byte(text), &values) != nil || values == nil {
		return nil, tr("请填 JSON 字符串数组，[] 表示清空", "Enter a JSON string array. [] clears it.")
	}
	items := make([]string, len(values))
	for i, raw := range values {
		value, ok := raw.(string)
		if !ok || !connectLine(value) {
			return nil, tr("只接受单行字符串，不能包含控制字符", "Use single-line strings without control characters.")
		}
		if filters {
			if privateText(value) {
				return nil, l.connectPrivateNote()
			}
			if _, err := path.Match(value, ""); err != nil || strings.TrimSpace(value) == "" {
				return nil, tr("请核对 glob 规则，不能有空规则", "Check glob patterns. Empty patterns are invalid.")
			}
		}
		items[i] = value
	}
	if !filters && connectPrivateArgs(items) {
		return nil, l.connectPrivateNote()
	}
	return items, ""
}

func (p *connectPanel) mcpOptions() []connectOption {
	tr := p.lang.text
	v := p.view.MCP
	rows := []connectOption{
		{"mcpEnabled", "", tr("全部 MCP · ", "All MCP servers · ") + p.lang.connectOn(v.Enabled) + " ›", tr("切换总开关。关闭时不注册服务，也不能手动探测。", "Master switch. Off disables server registration and manual probing.")},
		{"server", "", tr("＋ 新建服务", "＋ Add server"), tr("本地 stdio 或远程 HTTP / SSE。保存不会启动进程或联网。", "Local stdio or remote HTTP / SSE. Saving launches no process and makes no network request.")},
	}
	for _, name := range slices.Sorted(maps.Keys(v.Servers)) {
		s := v.Servers[name]
		rows = append(rows, connectOption{"server", name, name + " · " + s.Type + " · " + p.lang.connectOn(s.Enabled), tr("编辑服务、工具过滤、手动探测或删除。", "Edit server and tool filters, probe manually or delete.")})
	}
	return rows
}

func (p *connectPanel) openServer(id string) {
	s := connectServer{id: id, enabled: true, kind: providerconfig.MCPTypeStdio}
	if v, ok := p.view.MCP.Servers[id]; ok {
		s.saved, s.kind, s.enabled, s.allow, s.deny = &v, v.Type, v.Enabled, v.AllowTools, v.DenyTools
		if s.local() {
			s.target, s.refs.saved = v.Command, v.Env
		} else {
			s.refs.saved = v.Headers
			if !v.URLRedacted {
				s.target = v.URL
			}
		}
	}
	p.server, p.sectionFocus, p.focus, p.page = s, p.focus, 0, "server"
}

func (s *connectServer) local() bool { return s.kind == providerconfig.MCPTypeStdio }

func (s *connectServer) cycle(back bool) {
	values := []string{providerconfig.MCPTypeStdio, providerconfig.MCPTypeHTTP, providerconfig.MCPTypeSSE, providerconfig.MCPTypeRemote}
	if s.saved != nil {
		if s.local() {
			return
		}
		values = values[1:]
	}
	local := s.local()
	s.kind = connectCycle(values, s.kind, back)
	if local != s.local() {
		s.target, s.args = "", nil
	}
	s.refs.reset()
}

func (s *connectServer) options(canProbe bool, l uiLanguage) []connectOption {
	tr := l.text
	var rows []connectOption
	if s.saved == nil {
		rows = append(rows, connectOption{"serverID", s.id, tr("服务 ID · ", "Server ID · ") + s.id, tr("只可包含英文字母、数字、下划线和连字符。", "Letters A–Z or a–z, digits, underscores and hyphens only.")})
	}
	rows = append(rows, connectOption{"serverEnabled", "", tr("服务 · ", "Server · ") + l.connectOn(s.enabled), tr("总开关和本服务均开启才可用。", "Enable both the master switch and this server to use it.")},
		connectOption{"transport", "", tr("传输 · ", "Transport · ") + s.kind, tr("已有服务仅远程传输之间可切换。换目标将清除旧凭据引用。", "Saved servers can switch only between remote transports. Changing target clears old credential references.")})
	if s.local() {
		label := connectList(s.args)
		if s.saved != nil && s.saved.ArgsSet && s.args == nil {
			label = tr("•••• · 保留原参数", "•••• · Keep saved arguments")
		}
		rows = append(rows, connectOption{"command", s.target, tr("程序 · ", "Program · ") + s.target, tr("改程序会清除旧参数和环境变量。请使用可信程序。", "Use a trusted program. Changing it clears old arguments and environment variables.")},
			connectOption{"serverArgs", "", tr("替换参数 · ", "Replace arguments · ") + label, tr("按顺序填 JSON 字符串数组，[] 清空。勿填写密钥。更改参数将清除环境引用。", "Ordered JSON string array. [] clears. Never enter keys. Changes clear environment references.")})
	} else {
		label := s.target
		if label == "" && s.saved != nil && s.saved.URLRedacted {
			label = tr("已脱敏 · 请重填以修改或探测", "Redacted · Re-enter to edit or probe")
		}
		rows = append(rows, connectOption{"serverURL", s.target, tr("远程地址 · ", "Remote URL · ") + label, tr("只接受不含登录信息、查询参数或片段的 HTTP(S) 地址。更改后须重新指定请求头。", "HTTP(S) only, without credentials, query or fragment. Re-enter headers after changing the address.")})
	}
	rows = s.refs.rows(rows, s.local(), l)
	rows = append(rows, connectOption{"allowTools", connectList(s.allow), tr("允许工具 · ", "Allowed tools · ") + connectList(s.allow), tr("区分大小写的 glob 数组，如 [\"read_*\"]。[] 允许全部。", "Case-sensitive glob array, e.g. [\"read_*\"]. [] allows all.")},
		connectOption{"denyTools", connectList(s.deny), tr("禁用工具 · ", "Denied tools · ") + connectList(s.deny), tr("禁用优先，glob 数组，如 [\"*_secret\"]。[] 不额外禁用。", "Deny takes priority. Use a glob array, e.g. [\"*_secret\"]. [] denies no extra tools.")},
		connectOption{"timeout", s.timeout, tr("设置初始化超时 (ms) · ", "Initialization timeout (ms) · ") + s.timeout, tr("1 至 600000 毫秒。留空不修改现值。", "1 to 600000 ms. Blank keeps the current value.")},
		connectOption{"saveServer", "", tr("复核并保存 ›", "Review and save ›"), tr("所有项目共用本机服务设置，保存不启动程序或联网。", "Shared by all local projects. Saving does not launch a program or go online.")})
	if s.saved != nil {
		if canProbe {
			rows = append(rows, connectOption{"probe", "", tr("手动探测已保存服务 ›", "Probe saved server manually ›"), tr("需总开关和服务均开启，握手并列出工具，不调用业务工具。", "Requires both switches on. Handshake and list tools only. No tool calls.")})
		}
		rows = append(rows, connectOption{"deleteServer", "", tr("删除服务…", "Delete server…"), tr("仅删除已保存的服务及其引用，保留本地环境变量。", "Delete the saved server and its references. Local environment variables stay.")})
	}
	return rows
}

func (s *connectServer) edit(field, text string, l uiLanguage) string {
	tr := l.text
	switch field {
	case "serverID":
		if !providerconfig.ValidMCPServerName(text) {
			return tr("服务 ID 只接受英文字母、数字、下划线和连字符", "Server ID allows only ASCII letters, digits, _ and -.")
		}
		if text != s.id {
			s.id = text
			s.refs.reset()
		}
	case "serverURL", "command":
		if strings.TrimSpace(text) == "" || field == "serverURL" && !connectAddress(text) {
			return tr("请输入可信的程序或有效 HTTP(S) 地址", "Enter a trusted program or a valid HTTP(S) URL.")
		}
		if text != s.target {
			s.target = text
			s.refs.reset()
			if s.local() {
				s.args = []string{}
			}
		}
	case "serverArgs", "allowTools", "denyTools":
		values, problem := l.connectReadList(text, field != "serverArgs")
		if problem != "" {
			return problem
		}
		switch field {
		case "serverArgs":
			if s.args == nil || !slices.Equal(values, s.args) {
				s.args = values
				s.refs.reset()
			}
		case "allowTools":
			s.allow = values
		case "denyTools":
			s.deny = values
		}
	case "timeout":
		if text != "" {
			if ms, err := strconv.Atoi(text); err != nil || ms < 1 || ms > 600000 {
				return tr("超时须在 1 至 600000 毫秒之间", "Timeout must be between 1 and 600000 ms.")
			}
		}
		s.timeout = text
	}
	return ""
}

func (s *connectServer) fields(l uiLanguage) (providerconfig.Fields, string) {
	tr := l.text
	if connectPrivateArgs(s.args) || s.refs.privatePatch() || privateText(s.target) {
		return nil, l.connectPrivateNote()
	}
	fields := providerconfig.Fields{}
	old := s.saved
	if old == nil || s.kind != old.Type {
		fields["type"] = s.kind
	}
	if old == nil || s.enabled != old.Enabled {
		fields["enabled"] = s.enabled
	}
	if old == nil || !slices.Equal(s.allow, old.AllowTools) {
		fields["allow_tools"] = append([]string{}, s.allow...)
	}
	if old == nil || !slices.Equal(s.deny, old.DenyTools) {
		fields["deny_tools"] = append([]string{}, s.deny...)
	}
	if s.timeout != "" {
		fields["initialization_timeout_ms"], _ = strconv.Atoi(s.timeout)
	}
	if s.local() {
		if strings.TrimSpace(s.target) == "" {
			return nil, tr("请填写启动程序", "Enter the program to launch.")
		}
		if old == nil || s.target != old.Command {
			fields["command"] = s.target
		}
		if s.args != nil || fields["command"] != nil {
			fields["args"] = append([]string{}, s.args...)
		}
		if len(s.refs.patch) > 0 || fields["command"] != nil {
			fields["env"] = s.refs.patchOrEmpty()
		}
	} else {
		if old != nil && old.URLRedacted && s.target == "" {
			if len(s.refs.patch) > 0 || old.Type != s.kind || !old.Enabled && s.enabled {
				return nil, tr("原地址已脱敏，请先重填地址", "Original address redacted. Enter it again first.")
			}
		} else if old == nil || old.URLRedacted || s.target != old.URL {
			if !connectAddress(s.target) {
				return nil, tr("请填写有效的 HTTP(S) 地址", "Enter a valid HTTP(S) URL.")
			}
			fields["url"] = s.target
		}
		if len(s.refs.patch) > 0 || fields["url"] != nil {
			fields["headers"] = s.refs.patchOrEmpty()
		}
	}
	return fields, ""
}

func (r *connectRefs) patchOrEmpty() providerconfig.Fields {
	if r.patch == nil {
		return providerconfig.Fields{}
	}
	return r.patch
}

func (s *connectServer) details(l uiLanguage) []string {
	tr := l.text
	target := s.kind + " · " + s.target
	if s.saved != nil && s.saved.URLRedacted && s.target == "" {
		target += tr("已脱敏", "Redacted")
	}
	lines := []string{target, tr("服务 · ", "Server · ") + l.connectOn(s.enabled), tr("允许 · ", "Allow · ") + connectList(s.allow) + tr("（空则全部）", " (empty allows all)"), tr("禁用优先 · ", "Deny takes priority · ") + connectList(s.deny)}
	if s.local() {
		if s.args != nil {
			lines = append(lines, tr("替换参数 · ", "Replace arguments · ")+connectList(s.args))
		} else if s.saved != nil && s.saved.ArgsSet {
			lines = append(lines, tr("保留已保存的私有参数 ••••", "Keep saved private arguments ••••"))
		}
	}
	if s.timeout != "" {
		lines = append(lines, tr("初始化超时 · ", "Initialization timeout · ")+s.timeout+" ms")
	}
	return append(lines, s.refs.changes(l)...)
}

func (p *connectPanel) reviewServer() {
	tr := p.lang.text
	s := &p.server
	_, exists := p.view.MCP.Servers[s.id]
	if !providerconfig.ValidMCPServerName(s.id) || exists != (s.saved != nil) {
		p.note = tr("请填写未占用的服务 ID", "Enter an unused server ID.")
		return
	}
	fields, problem := s.fields(p.lang)
	if problem != "" || len(fields) == 0 {
		p.note = problem
		if problem == "" {
			p.note = tr("没有待保存的更改", "No changes to save.")
		}
		return
	}
	lines := append(s.details(p.lang), tr("影响本机所有项目。启用或放宽过滤后，可按权限运行本地程序、使用凭据或联网。", "Affects all local projects. Enabling the server or relaxing filters may allow local programs to run, credentials to be used or network access."))
	p.reviewOps("保存 MCP 服务", s.id, []providerconfig.Operation{{Op: "put_mcp_server", ServerID: s.id, Fields: fields}}, lines...)
}
