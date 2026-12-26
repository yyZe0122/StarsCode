package tui

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// A reference editor only knows names and status. No literal or file path
// can be reconstructed from its saved view or sent in a config patch.
type connectRefs struct {
	saved map[string]providerconfig.CredentialView
	patch providerconfig.Fields
}

var connectHeaderName = regexp.MustCompile("^[!#$%&'*+.^_\x60|~0-9A-Za-z-]+$")

func (r *connectRefs) reset() {
	r.patch = providerconfig.Fields{}
	for name := range r.saved {
		r.patch[name] = ""
	}
}

func (l uiLanguage) connectCredentialStatus(v providerconfig.CredentialView) string {
	tr := l.text
	s := v.Source
	if v.Key != "" {
		if privateText(v.Key) {
			return s + " · ••••"
		}
		s += " · " + v.Key
		if v.LocalSet {
			s += tr(" · 已设本地值", " · Local value set")
		} else {
			s += tr(" · 未设本地值", " · No local value")
		}
	}
	if v.ProcessOverride {
		s += tr(" · 进程覆盖", " · Process override")
	}
	return s
}

func (r *connectRefs) rows(rows []connectOption, env bool, l uiLanguage) []connectOption {
	tr := l.text
	kind := tr("请求头", "Header")
	if env {
		kind = tr("进程环境", "Process environment")
	}
	names := make(map[string]bool)
	for name := range r.saved {
		names[name] = true
	}
	for name := range r.patch {
		names[name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if privateText(name) {
			continue
		}
		label := l.connectCredentialStatus(r.saved[name])
		if ref, ok := r.patch[name]; ok {
			label = tr("移除", "Remove")
			if ref != "" {
				label = ref.(string)
			}
		}
		rows = append(rows, connectOption{"ref", name, kind + " " + name + " · " + label, tr("仅填写环境变量名，留空移除。替换会永久删除原字面值或文件引用。", "Enter a variable name only. Blank removes it. Replacement permanently removes the old literal or file reference.")})
	}
	return append(rows, connectOption{"newRef", "", "＋ " + kind + tr("引用", " reference"), tr("输入 名称=环境变量名，如 X-Key=TEAM_KEY。禁止填写实际值。", "Enter Name=VARIABLE, e.g. X-Key=TEAM_KEY. Never enter actual values.")})
}

func (r *connectRefs) edit(name, text string, env bool, l uiLanguage) string {
	tr := l.text
	if name == "" {
		var ok bool
		name, text, ok = strings.Cut(text, "=")
		if !ok || text == "" || env && !connectEnvName.MatchString(name) || !env && !connectHeaderName.MatchString(name) {
			return tr("请输入 名称=环境变量名，不接受实际值", "Enter Name=VARIABLE. Do not enter the value.")
		}
	}
	if privateText(name) || text != "" && !connectVariable(text) {
		return tr("只接受环境变量名，不能直接填写密钥", "Use an environment variable name only. Never enter the key itself.")
	}
	if r.patch == nil {
		r.patch = providerconfig.Fields{}
	}
	if text == "" {
		if _, exists := r.saved[name]; !exists {
			delete(r.patch, name)
			return ""
		}
	} else {
		text = "{env:" + text + "}"
	}
	r.patch[name] = text
	return ""
}

func (r *connectRefs) privatePatch() bool {
	for name, ref := range r.patch {
		if privateText(name) || privateText(ref.(string)) {
			return true
		}
	}
	return false
}

func (r *connectRefs) changes(l uiLanguage) []string {
	tr := l.text
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(r.patch)) {
		value := r.patch[name].(string)
		if value == "" {
			value = tr("移除", "Remove")
		}
		line := name + " → " + value
		switch r.saved[name].Source {
		case "literal":
			line += tr(" · 原明文将永久删除", " · Original plaintext will be permanently deleted")
		case "file":
			line += tr(" · 移除文件引用，保留原文件", " · File reference removed, original file kept")
		}
		lines = append(lines, line)
	}
	return lines
}

func (p *connectPanel) refs() *connectRefs {
	if p.page == "server" {
		return &p.server.refs
	}
	return &p.form.headers
}

func (p *connectPanel) credentialRows(rows []connectOption) []connectOption {
	tr := p.lang.text
	opts := p.form.original.Options
	add := func(label, header string, v providerconfig.CredentialView) {
		if v.Source == "env" && connectVariable(v.Key) && !privateText(header) {
			rows = append(rows, connectOption{"credential", header, label + " · " + p.lang.connectCredentialStatus(v) + " ›", tr("添加、替换或删除本地值，不改变已保存的引用。共享变量须先解绑。", "Add, replace or delete the local value. Keep the saved reference. Unlink shared variables first.")})
		}
	}
	add(tr("本地 API 密钥", "Local API key"), "", opts.APIKey)
	for _, name := range slices.Sorted(maps.Keys(opts.Headers)) {
		add(tr("本地请求头 ", "Local header ")+name, name, opts.Headers[name])
	}
	return rows
}

func (l uiLanguage) credentialField(header string) string {
	tr := l.text
	if header == "" {
		return tr("API 密钥", "API key")
	}
	return tr("请求头 ", "Header ") + header
}

func (p *connectPanel) selectedCredential() (string, providerconfig.CredentialView) {
	opts := p.form.original.Options
	if p.credentialHeader == "" {
		return "API 密钥", opts.APIKey
	}
	return "请求头 " + p.credentialHeader, opts.Headers[p.credentialHeader]
}

func (p *connectPanel) openCredential(header string) {
	tr := p.lang.text
	f := &p.form
	if f.original.Options.URLRedacted || !connectAddress(f.address) {
		p.note = tr("地址已脱敏或不可核实，请先重填并保存", "Address redacted or unverifiable. Enter it again and save first.")
		return
	}
	if f.endpointChanged() || f.auth != "keep" || len(f.headers.patch) != 0 || p.password.text != "" {
		p.note = tr("请先保存连接和认证修改，再管理已绑定的本地值", "Save changes to the connection and authentication before managing local values.")
		return
	}
	p.credentialHeader, p.sectionFocus, p.page, p.focus = header, p.focus, "credential", 0
}

func (p *connectPanel) credentialOptions() []connectOption {
	tr := p.lang.text
	_, value := p.selectedCredential()
	name := p.lang.credentialField(p.credentialHeader)
	label := tr("按 Enter 输入", "Enter to type")
	if p.password.text != "" {
		label = "••••••••"
	}
	rows := []connectOption{
		{"password", "", name + " · " + label, tr("仅在此掩码框输入。请求头须含完整认证前缀。", "Use only this masked field. Include the full authentication prefix for headers.")},
		{"setKey", "", tr("复核本地值 · ", "Review local value · ") + value.Key + " ›", p.lang.connectCredentialStatus(value)},
	}
	if value.LocalSet {
		rows = append(rows, connectOption{"deleteKey", "", tr("删除本地值…", "Delete local value…"), tr("保留引用，后续调用可能缺少凭据。", "The reference stays. Future calls may lack credentials.")})
	}
	return rows
}

func (p *connectPanel) reviewCredential(remove bool) {
	tr := p.lang.text
	name, value := p.selectedCredential()
	f := &p.form
	if value.Source != "env" || !connectVariable(value.Key) || f.endpointChanged() || f.original.Options.URLRedacted {
		p.note = tr("凭据目标已改变，请重新核对", "Credential target changed. Check again.")
		return
	}
	action, method := "添加本地值", localipc.CredentialSet
	if value.LocalSet {
		action = "替换本地值"
	}
	if remove {
		if !value.LocalSet || p.password.text != "" {
			p.note = tr("仅可删除已设的本地值，请先清除输入", "Clear the input first. Only existing local values can be deleted.")
			return
		}
		action, method = "删除本地值", localipc.CredentialDelete
	} else if !providerconfig.ValidPresetAPIKey(p.password.text) {
		p.note = tr("请在掩码框填写有效的本地值", "Enter a valid local value in the masked field.")
		return
	}
	target := connectTarget{id: f.id, manage: action, credential: method, header: p.credentialHeader, env: value.Key, ref: f.id + " · " + name + " · " + value.Key}
	lines := []string{f.protocol + " · " + f.address + " · " + f.path, p.lang.connectCredentialStatus(value),
		tr("仅修改本地 env，保留配置引用。原值无法恢复。进程环境变量仍优先，共用变量会被拒绝。", "Only local env changes. The configuration reference stays. The old value cannot be recovered. Process variables take priority. Shared variables are rejected.")}
	if remove {
		lines = append(lines, tr("删除后，依赖此变量的调用可能失败。", "Calls that rely on this variable may fail after deletion."))
	}
	p.reviewPlan(connectPlan{target: target, apply: localipc.ConfigApplyParams{ExpectedRevision: p.view.SavedRevision}, summary: lines})
}
