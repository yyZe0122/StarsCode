package tui

import (
	"maps"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Receipt checks retain only the intended identifiers. In particular, neither
// the credential nor a replayable copy of the request belongs in this value.
type connectTarget struct {
	id, driver, ref, main, env string
	addKey                     bool
	manage, credential, header string
	profile                    string
	rulePreview, ruleWorkspace string
}

type connectPlan struct {
	target  connectTarget
	init    *localipc.ConfigInitParams
	apply   localipc.ConfigApplyParams
	fresh   bool
	summary []string
}

func (p connectPlan) method() string {
	switch {
	case p.init != nil:
		return localipc.ConfigInit
	case len(p.apply.Ops) > 0:
		return localipc.ConfigApply
	case p.target.credential != "":
		return p.target.credential
	case p.target.addKey:
		return localipc.CredentialSet
	}
	return ""
}

func (f *connectForm) officialFields(inspection bool) (providerconfig.Fields, string) {
	tr := f.lang.text
	if !f.validProgram(f.program) {
		if f.acp() {
			return nil, tr("请填写可信 ACP 程序的绝对路径，不含 .. 路径段", "Enter an absolute path to a trusted ACP program without .. segments.")
		}
		return nil, tr("请填写官方程序绝对路径，不含 .. 路径段，或使用该产品的默认程序名", "Use the product’s default command or an absolute path without .. segments.")
	}
	prev := f.original
	fields := providerconfig.Fields{}
	if f.acp() {
		if privateText(f.program) || connectPrivateArgs(f.args) {
			return nil, f.lang.connectPrivateNote()
		}
		if f.commandChanged() {
			if !f.trusted {
				return nil, tr("请核对并确认信任该 ACP 程序和全部参数", "Review and trust the ACP program and all arguments first.")
			}
			fields["driver"], fields["acp_profile"], fields["auth_mode"] = providerconfig.ACPDriver, providerconfig.LocalCommandACPProfile, "local"
			fields["executable"], fields["acp_args"] = f.program, append([]string{}, f.args...)
		}
		if prev != nil && f.mode != prev.ACPMode {
			if f.mode != "" && (f.commandChanged() || !slices.Contains(f.modes, f.mode)) {
				return nil, tr("请先检查已保存的程序并选择报告中的模式", "Check the saved program first, then select a mode from the report.")
			}
			fields["acp_mode"] = f.mode
		}
	}
	if prev == nil {
		fields["driver"] = f.product.driverID()
		if f.product.id == "kimi" {
			fields["acp_profile"] = providerconfig.KimiCodeACPProfile
		}
	}
	if prev == nil || f.program != prev.Executable {
		fields["executable"] = f.program
	}
	if prev == nil || f.login != connectLogin(prev) {
		fields["auth_mode"] = f.login
	}
	if !f.acp() && (prev == nil || f.permission != connectPermission(prev)) {
		fields["permission_mode"] = f.permission
	}
	if prev == nil || !slices.Equal(f.selected, prev.ModelIDs) {
		fields["model_ids"] = append([]string{}, f.selected...)
	}
	if providerconfig.OfficialEffortDriver(f.product.id) || f.acp() && !f.commandChanged() {
		prefs := map[string]string{}
		levels := map[string][]string{}
		for _, id := range f.selected {
			if supported, ok := f.levels[id]; ok {
				levels[id] = supported
			}
			if effort := f.efforts[id]; effort != "" {
				if !slices.Contains(levels[id], effort) && (prev == nil || prev.ModelEfforts[id] != effort) {
					return nil, tr("所选强度未核实，请重新获取模型或恢复默认", "Effort unverified. Fetch models again or restore the default.")
				}
				prefs[id] = effort
			}
		}
		// Core prunes removed IDs itself. Do not rewrite unrelated preferences
		// or require inspection when only pruning the list offline.
		inherited := map[string]string{}
		known := map[string][]string{}
		if prev != nil {
			for _, id := range f.selected {
				if old := prev.ModelEfforts[id]; old != "" {
					inherited[id] = old
				}
				if list, ok := prev.SupportedEfforts[id]; ok {
					known[id] = list
				}
			}
		}
		if !maps.Equal(prefs, inherited) {
			if !inspection && !f.acp() {
				return nil, tr("更改已有强度偏好需要 inspection 权限，请重新连接", "Reconnect with inspection access to change saved effort preferences.")
			}
			fields["model_efforts"] = prefs
		}
		if !maps.EqualFunc(levels, known, slices.Equal[[]string]) {
			// The driver disambiguates an official level list from a Native patch.
			fields["driver"] = f.product.id
			fields["supported_efforts"] = levels
		}
	}
	if f.acp() && len(fields) != 0 {
		fields["driver"], fields["acp_profile"] = providerconfig.ACPDriver, providerconfig.LocalCommandACPProfile
	}
	if !fields.ValidProviderSettings(prev != nil) {
		return nil, tr("请核对官方模型 ID、档位与权限，模型最多 128 项，不含路径或凭据引用", "Check model IDs, levels and permissions. Max 128 IDs, no paths or credential references.")
	}
	return fields, ""
}

func (f *connectForm) nativeFields(secret string) (providerconfig.Fields, string) {
	tr := f.lang.text
	fields, opts := providerconfig.Fields{}, providerconfig.Fields{}
	if f.original == nil || f.endpointChanged() {
		if !connectAddress(f.address) {
			return nil, tr("请输入有效 HTTP(S) 基址，不含登录信息、查询参数或片段", "Enter a valid HTTP(S) base URL without credentials, query or fragment.")
		}
		if f.original == nil || f.protocol != connectSavedProtocol(f.original) {
			fields["protocol"] = f.protocol
			if f.original != nil && f.original.Type != "" {
				fields["type"] = ""
			}
		}
		if f.original == nil || f.original.Options.URLRedacted || f.address != f.original.Options.BaseURL {
			opts["baseURL"] = f.address
		}
		if f.original != nil {
			if f.auth == "keep" || f.auth == "fill" {
				return nil, tr("目标已改变，须重新指定认证", "Target changed. Select authentication again.")
			}
			if f.original.Options.URLRedacted || f.path != f.original.Options.CompletionPath {
				opts["completionPath"] = f.path
			}
			// Provider headers merge per key. Explicitly remove every old
			// key, including private values not projected to this editor.
			for name := range f.original.Options.Headers {
				if _, changed := f.headers.patch[name]; !changed {
					return nil, tr("请重新核对新目标的请求头", "Recheck headers for the new target.")
				}
			}
		}
	}
	if prev := f.original; prev != nil {
		if f.format != prev.Options.ResponseFormat {
			opts["responseFormat"] = f.format
		}
		if f.version != prev.Options.AnthropicVersion {
			opts["anthropicVersion"] = f.version
		}
	}
	if len(f.headers.patch) > 0 {
		if f.headers.privatePatch() {
			return nil, f.lang.connectPrivateNote()
		}
		if f.original != nil && f.original.Options.URLRedacted && f.address == "" {
			return nil, tr("原地址已脱敏，请先重填基址并核对请求路径", "Address redacted. Re-enter the base URL and check the request path.")
		}
		opts["headers"] = f.headers.patch
	}
	if f.auth == "secret" || f.auth == "fill" {
		if !providerconfig.ValidPresetAPIKey(secret) {
			return nil, tr("请在掩码框填写单行密钥，不能有首尾空白、控制字符或引用", "Use the masked field. One line, no surrounding spaces, controls or references.")
		}
		if f.auth == "secret" && f.env == "" {
			f.env = connectNewEnv()
		}
	}
	switch f.auth {
	case "env", "secret", "fill":
		if f.original != nil && f.original.Options.URLRedacted && f.address == "" {
			return nil, tr("原地址已脱敏，请先重填基址并核对请求路径", "Address redacted. Re-enter the base URL and check the request path.")
		}
		if !connectVariable(f.env) {
			return nil, tr("只填环境变量名，限字母、数字和 _，首字符不能为数字", "Use only letters, digits and _ for the variable name. Do not start with a digit.")
		}
		if f.auth != "fill" {
			opts["apiKey"] = "{env:" + f.env + "}"
		}
	case "none":
		if f.original != nil {
			opts["apiKey"] = ""
		}
	case "keep":
	default:
		return nil, tr("请选择认证方式", "Select an authentication method.")
	}
	if len(opts) > 0 {
		fields["options"] = opts
	}
	return fields, ""
}

// The saved catalog includes both declared keys and bound references. A
// pass-through provider needs all bound keys when creating its first list.
func (f *connectForm) nativeOps(view localipc.ConfigView, items []localipc.CatalogItem) ([]providerconfig.Operation, string) {
	tr := f.lang.text
	var ops []providerconfig.Operation
	saved := map[string]bool{}
	for _, item := range items {
		if item.ProviderID == f.id && item.Model != "" {
			saved[strings.TrimPrefix(item.Model, f.id+"/")] = !item.Manual
		}
	}
	// Selecting a pass-through binding (or just filling its missing key)
	// must not silently restrict the provider to a new model list.
	createList := slices.ContainsFunc(f.selected, func(id string) bool {
		_, listed := saved[id]
		_, changed := f.efforts[id]
		return !listed || changed
	})
	for _, id := range f.selected {
		fields := providerconfig.Fields{}
		if level, changed := f.efforts[id]; changed {
			fields["reasoningEffort"] = level
		}
		if !saved[id] && createList || len(fields) > 0 {
			if f.aliases[id] != "" || !saved[id] && saved[f.id+"/"+id] {
				return nil, tr("存在带实例前缀的同名条目，请按 F2 编辑实际模型键", "An instance-prefixed entry has the same name. F2 edits the actual model key.")
			}
			ops = append(ops, providerconfig.Operation{Op: "put_model", ProviderID: f.id, ModelKey: id, Fields: fields})
		}
	}
	bindings := slices.Collect(maps.Values(view.Models))
	for _, item := range items {
		if item.ProviderID != f.id || item.Model == "" {
			continue
		}
		id := strings.TrimPrefix(item.Model, f.id+"/")
		if slices.Contains(f.selected, id) {
			continue
		}
		if saved[id] || item.Model == view.Main || slices.Contains(bindings, item.Model) {
			return nil, tr("已保存的直连模型请按 F2，核对用途绑定后单独删除", "Use F2 to review assignments and remove a saved API model separately.")
		}
	}
	return ops, ""
}

func (f *connectForm) plan(view localipc.ConfigView, items []localipc.CatalogItem, secret string, inspection bool) (connectPlan, string) {
	return f.buildPlan(view, items, secret, inspection, false)
}

func (f *connectForm) buildPlan(view localipc.ConfigView, items []localipc.CatalogItem, secret string, inspection, onlySave bool) (connectPlan, string) {
	tr := f.lang.text
	if view.SavedRevision == "" || view.State != "editable" && view.State != "missing" {
		return connectPlan{}, tr("无法确认配置版本，请重新打开", "Cannot verify configuration revision. Reopen the panel.")
	}
	if f.original == nil {
		if problem := f.validateID(f.id, items); problem != "" {
			return connectPlan{}, problem
		}
	} else if f.original.ID != f.id || view.State != "editable" {
		return connectPlan{}, tr("连接目标已改变，请重新打开", "Connection target changed. Reopen the panel.")
	}
	if !onlySave && !f.enabled {
		return connectPlan{}, tr("已停用，不能选用。可选择仅保存连接", "Disabled. Use Save connection only or enable before selecting.")
	}
	if (!onlySave || f.bind) && (!slices.Contains(f.selected, f.use) || !driver.SelectionValue(f.use) || !f.enabled) {
		return connectPlan{}, tr("请先选择或手填要用于下一轮的模型", "Select or enter a model for the next turn first.")
	}
	for _, id := range f.selected {
		if !driver.SelectionValue(id) || !connectLine(id) {
			return connectPlan{}, tr("模型 ID 不能为空，不能含控制字符或首尾空白", "Enter a model ID without control characters or surrounding spaces.")
		}
	}
	var fields providerconfig.Fields
	var problem string
	if f.native() {
		fields, problem = f.nativeFields(secret)
	} else {
		fields, problem = f.officialFields(inspection)
	}
	if problem != "" {
		return connectPlan{}, problem
	}
	if prev := f.original; prev != nil {
		if f.display != prev.DisplayName {
			fields["display_name"] = f.display
		}
		if f.enabled != prev.Enabled {
			fields["enabled"] = f.enabled
		}
		if f.usage != prev.UsageAccess {
			fields["usage_access"] = f.usage
		}
	} else if !f.native() && !f.usage {
		fields["usage_access"] = false
	}
	ref := f.id + "/" + f.use
	t := connectTarget{id: f.id, driver: f.product.driverID(), ref: ref, main: view.Main, env: f.env, addKey: f.auth == "secret" || f.auth == "fill"}
	if f.acp() {
		t.profile = providerconfig.LocalCommandACPProfile
	} else if f.product.id == "kimi" {
		t.profile = providerconfig.KimiCodeACPProfile
	}
	if onlySave {
		t.manage, t.ref = "保存连接", f.id
	}
	if f.bind || view.State == "missing" {
		t.main = ref
	}
	plan := connectPlan{target: t, fresh: f.original == nil}
	if view.State == "missing" {
		if f.native() {
			models := providerconfig.Fields{}
			for _, id := range f.selected {
				model := providerconfig.Fields{}
				if level := f.efforts[id]; level != "" {
					model["reasoningEffort"] = level
				}
				models[id] = model
			}
			fields["models"] = models
		}
		plan.init = &localipc.ConfigInitParams{ExpectedRevision: view.SavedRevision, Provider: providerconfig.NewProvider{ID: f.id, Fields: fields}, Main: ref}
		return plan, ""
	}
	apply := localipc.ConfigApplyParams{ExpectedRevision: view.SavedRevision}
	if len(fields) > 0 {
		apply.Ops = append(apply.Ops, providerconfig.Operation{Op: "put_provider", ProviderID: f.id, Fields: fields})
	}
	if f.native() {
		ops, problem := f.nativeOps(view, items)
		if problem != "" {
			return connectPlan{}, problem
		}
		apply.Ops = append(apply.Ops, ops...)
	}
	if f.bind && view.Main != ref {
		apply.Ops = append(apply.Ops, providerconfig.Operation{Op: "set_binding", Slot: providerconfig.RoleMain, Ref: new(ref)})
	}
	plan.apply = apply
	if onlySave && plan.method() == "" {
		return connectPlan{}, tr("没有待保存的修改", "No changes to save.")
	}
	return plan, ""
}
