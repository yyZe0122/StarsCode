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
}

type connectPlan struct {
	target connectTarget
	init   *localipc.ConfigInitParams
	apply  localipc.ConfigApplyParams
	fresh  bool
}

func (p connectPlan) method() string {
	switch {
	case p.init != nil:
		return localipc.ConfigInit
	case len(p.apply.Ops) > 0:
		return localipc.ConfigApply
	case p.target.addKey:
		return localipc.CredentialSet
	}
	return ""
}

func (f *connectForm) officialFields(inspection bool) (providerconfig.Fields, string) {
	if !f.validProgram(f.program) {
		return nil, "请填写官方程序绝对路径，不含 .. 路径段，或使用该产品的默认程序名"
	}
	prev := f.original
	fields := providerconfig.Fields{}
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
	if prev == nil || f.permission != connectPermission(prev) {
		fields["permission_mode"] = f.permission
	}
	if prev == nil || !slices.Equal(f.selected, prev.ModelIDs) {
		fields["model_ids"] = slices.Clone(f.selected)
	}
	if providerconfig.OfficialEffortDriver(f.product.id) {
		prefs := map[string]string{}
		levels := map[string][]string{}
		for _, id := range f.selected {
			if supported, ok := f.levels[id]; ok {
				levels[id] = supported
			}
			if effort := f.efforts[id]; effort != "" {
				if !slices.Contains(levels[id], effort) && (prev == nil || prev.ModelEfforts[id] != effort) {
					return nil, "所选强度未核实，请重新获取模型或恢复默认"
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
			if !inspection {
				return nil, "更改已有强度偏好需要 inspection 权限，请重新连接"
			}
			fields["model_efforts"] = prefs
		}
		if !maps.EqualFunc(levels, known, slices.Equal[[]string]) {
			// The driver disambiguates an official level list from a Native patch.
			fields["driver"] = f.product.id
			fields["supported_efforts"] = levels
		}
	}
	if !fields.ValidProviderSettings(prev != nil) {
		return nil, "请核对官方模型 ID、档位与权限，模型最多 128 项，不含路径或凭据引用"
	}
	return fields, ""
}

func (f *connectForm) nativeFields(secret string) (providerconfig.Fields, string) {
	fields, opts := providerconfig.Fields{}, providerconfig.Fields{}
	if f.original == nil {
		if !connectAddress(f.address) {
			return nil, "请输入有效 HTTP(S) 基址，不含登录信息、查询参数或片段"
		}
		fields["protocol"], opts["baseURL"] = f.protocol, f.address
	}
	if f.auth == "secret" || f.auth == "fill" {
		if !providerconfig.ValidPresetAPIKey(secret) {
			return nil, "请在掩码框填写单行密钥，不能有首尾空白、控制字符或引用"
		}
		if f.auth == "secret" && f.env == "" {
			f.env = connectNewEnv()
		}
	}
	switch f.auth {
	case "env", "secret", "fill":
		if f.original != nil && f.original.Options.URLRedacted {
			return nil, "目标地址已脱敏，请在桌面端核实后管理凭据"
		}
		if !connectEnvName.MatchString(f.env) {
			return nil, "只填环境变量名，限字母、数字和 _，首字符不能为数字"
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
		return nil, "请选择认证方式"
	}
	if len(opts) > 0 {
		fields["options"] = opts
	}
	return fields, ""
}

// The saved catalog includes both declared keys and bound references. A
// pass-through provider needs all bound keys when creating its first list.
func (f *connectForm) nativeOps(view localipc.ConfigView, items []localipc.CatalogItem) ([]providerconfig.Operation, string) {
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
			if saved[f.id+"/"+id] {
				return nil, "存在带实例前缀的同名条目，请在桌面端核对实际模型键后再编辑"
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
		if item.Model == view.Main || slices.Contains(bindings, item.Model) {
			return nil, "请保留已绑定的直连模型，先在设置中调整用途绑定"
		}
		if saved[id] {
			ops = append(ops, providerconfig.Operation{Op: "delete_model", ProviderID: f.id, ModelKey: id})
		}
	}
	return ops, ""
}

func (f *connectForm) plan(view localipc.ConfigView, items []localipc.CatalogItem, secret string, inspection bool) (connectPlan, string) {
	if view.SavedRevision == "" || view.State != "editable" && view.State != "missing" {
		return connectPlan{}, "无法确认配置版本，请重新打开"
	}
	if f.original == nil {
		if problem := f.validateID(f.id, items); problem != "" {
			return connectPlan{}, problem
		}
	} else if f.original.ID != f.id || view.State != "editable" {
		return connectPlan{}, "连接目标已改变，请重新打开"
	}
	if !slices.Contains(f.selected, f.use) || !driver.SelectionValue(f.use) {
		return connectPlan{}, "请先选择或手填要用于下一轮的模型"
	}
	for _, id := range f.selected {
		if !driver.SelectionValue(id) || !connectLine(id) {
			return connectPlan{}, "模型 ID 不能为空，不能含控制字符或首尾空白"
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
	ref := f.id + "/" + f.use
	t := connectTarget{id: f.id, driver: f.product.driverID(), ref: ref, main: view.Main, env: f.env, addKey: f.auth == "secret" || f.auth == "fill"}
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
	return plan, ""
}
