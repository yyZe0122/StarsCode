package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type connectQuery struct {
	method, description         string
	product, provider, revision string
	installation, program       string
	workspace                   string
	details                     []string
}

type connectObservation struct {
	note     string
	ids      []string
	official *localipc.OfficialModelsDiscoverReport
	acp      *localipc.ACPInspectReport
	probe    *localipc.MCPProbeReport
}

func (p *connectPanel) prepareQuery(action, id string) {
	tr := p.lang.text
	f := &p.form
	if !p.inspection {
		p.note = tr("没有 inspection 权限或独立连接，仍可离线手填", "No inspection access or separate connection. Enter IDs offline.")
		return
	}
	q := connectQuery{product: f.product.id}
	if f.original != nil && action != "browse" && action != "install" {
		q.provider, q.revision = f.id, p.view.SavedRevision
	}
	switch {
	case action == "probe":
		s := &p.server
		fields, problem := s.fields(p.lang)
		if !p.view.MCP.Enabled || s.saved == nil || !s.saved.Enabled || !s.enabled {
			p.note = tr("请先启用并保存 MCP 总开关和此服务", "Enable and save both the MCP master switch and this server first.")
			return
		}
		if p.workspace == "" || problem != "" || len(fields) != 0 || s.saved.URLRedacted || !s.local() && !connectAddress(s.target) {
			p.note = tr("请先核对项目、完整目标并保存修改，再探测", "Check project and full target, then save changes before probing.")
			return
		}
		q.method, q.workspace, q.provider, q.revision = localipc.MCPProbe, p.workspace, s.id, p.view.SavedRevision
		q.description = tr("将以当前用户权限启动程序或使用所存凭据联网。仅握手和列举工具，不调用业务工具。禁用规则优先。", "Launch a program as the current user or connect online with saved credentials. Handshake and list tools only. No tool calls. Deny rules take priority.")
		q.details = s.details(p.lang)
	case action == "inspectACP":
		if !f.canInspectACP() || p.workspace == "" {
			p.note = tr("请先保存并启用通用 ACP 程序，打开可信项目后再检查", "Save and enable the generic ACP program, then open a trusted project.")
			return
		}
		q.method, q.workspace = localipc.ACPInspect, p.workspace
		q.description = tr("程序以当前用户权限启动，可读取本机登录、项目配置或联网，可能创建空会话。仅在信任项目和程序时继续。", "The program runs as the current user. It can read local sign-in data and project settings, go online and create an empty session. Proceed only if you trust both program and project.")
		q.details = []string{tr("程序和参数 · ", "Program and arguments · ") + f.commandText(), f.permissionText()}
	case f.original != nil && (!f.enabled || !f.original.Enabled):
		p.note = tr("请先保存并启用该实例", "Save and enable this instance first.")
		return
	case action == "account":
		q.method = localipc.OfficialAccountRead
		q.description = fmt.Sprintf(tr("启动已保存的 %s · %s，使用本机登录读取脱敏账户，可能联网", "Launch saved %s · %s to read masked account details using local sign-in. May go online."), f.id, f.program)
	case !f.native():
		q.method = localipc.OfficialModelsDiscover
		q.installation = id
		q.program = f.product.program
		if q.provider != "" {
			q.program = f.program
		}
		for _, choice := range f.programs {
			if choice.ID == id {
				q.program = choice.Executable
			}
		}
		q.description = fmt.Sprintf(tr("启动 %s · %s，使用本机登录查询模型和档位，可能联网", "Launch %s · %s to query models and effort levels using local sign-in. May go online."), f.product.label(p.lang), q.program)
	case f.original != nil:
		if f.endpointChanged() || f.auth != "keep" || len(f.headers.patch) != 0 {
			p.note = tr("目标或认证有未保存修改，请先保存并重新核对", "Save target or authentication changes first, then review again.")
			return
		}
		if f.original.Options.URLRedacted || !connectAddress(f.address) {
			p.note = tr("无法核对完整地址，请在桌面端检查已保存的实例", "Cannot verify the full address. Check the saved instance on desktop.")
			return
		}
		q.method = localipc.ProviderModelsDiscover
		q.description = fmt.Sprintf(tr("使用已保存的 %s 及其原认证设置，联网查询 %s 的模型列表", "Use the saved instance %s and its original authentication to fetch the model list from %s online."), f.id, f.address)
	default:
		preset, ok := providerconfig.ModelListPreset(f.preset())
		if !ok || f.product.id == "custom" || preset.Protocol != f.protocol || preset.BaseURL != f.address {
			p.note = tr("自定义地址请先手填模型，保存后可查询", "Enter model IDs manually for custom addresses. Save before querying.")
			return
		}
		if f.auth != "secret" || !providerconfig.ValidPresetAPIKey(p.password.text) {
			p.note = tr("预置查询需要在掩码框输入有效密钥", "Enter a valid key in the masked field to query this preset.")
			return
		}
		q.method = localipc.PresetModelsDiscover
		q.product = f.preset()
		q.description = fmt.Sprintf(tr("使用本次输入的密钥，联网查询 %s 的模型列表", "Use the key you just entered to fetch the model list from %s online."), preset.BaseURL)
	}
	p.from, p.page, p.request, p.armed, p.scroll = p.page, "query", q, false, 0
}

func (m *coreModel) runConnectQuery() tea.Cmd {
	p := m.connect.panel
	q, c, dial, lang := p.request, p.client, m.cfg.Redial, p.lang
	tr := lang.text
	p.page, p.armed = p.from, false
	if !p.current(m) || c.Disconnected() || !p.inspection || !c.Negotiated().Allows(q.method) || !p.matchesQuery(q) {
		p.note = tr("当前授权不允许查询，仍可手填", "Query not permitted. Enter IDs manually.")
		return nil
	}
	var secret string
	if q.method == localipc.PresetModelsDiscover {
		secret = p.password.text
	}
	return p.start(m.ctx, "查询", func(ctx context.Context) (msg coreConnectMsg) {
		defer func() { secret = "" }()
		check, err := c.OpenInspection(ctx, dial)
		if err != nil {
			msg.problem = lang.connectError(err)
			return
		}
		defer check.Close()
		if !check.Negotiated().Allows(q.method) || !check.Negotiated().Allows(localipc.ConfigGet) {
			msg.problem = tr("独立连接未获查询权限，仍可手填", "Inspection connection lacks permission. Enter IDs manually.")
			return
		}
		msg.inspection, msg.problem = q.inspect(ctx, check, secret, lang)
		return
	})
}

func (q connectQuery) inspect(ctx context.Context, c *coreclient.Client, secret string, l uiLanguage) (connectObservation, string) {
	tr := l.text
	var ids []string
	var state string
	switch q.method {
	case localipc.ACPInspect:
		r, err := c.ACPInspect(ctx, localipc.ACPInspectParams{ProviderID: q.provider, ExpectedRevision: q.revision, Workspace: q.workspace})
		if err != nil {
			return connectObservation{}, l.connectError(err)
		}
		return connectObservation{acp: &r.ACPInspect}, ""
	case localipc.MCPProbe:
		r, err := c.MCPProbe(ctx, localipc.MCPProbeParams{ServerID: q.provider, ExpectedRevision: q.revision, Workspace: q.workspace})
		if err != nil {
			return connectObservation{}, l.connectError(err)
		}
		return connectObservation{probe: r.Config.MCPProbe}, ""
	case localipc.OfficialAccountRead:
		r, err := c.OfficialAccountRead(ctx, localipc.OfficialAccountReadParams{ProviderID: q.provider, ExpectedRevision: q.revision})
		if err != nil {
			return connectObservation{}, l.connectError(err)
		}
		v := r.OfficialAccountRead
		if !v.Valid() || v.Product != q.product || v.ProviderID != q.provider || v.SavedRevision != q.revision {
			return connectObservation{}, tr("账户目标与版本不符", "Account target or revision mismatch.")
		}
		if v.State != "ok" {
			return connectObservation{}, tr("未取得账户，请在官方程序中核对登录", "Account unavailable. Check sign-in in the official program.")
		}
		note := strings.Join([]string{tr("脱敏账户", "Masked account"), v.AuthType, v.Plan, v.MaskedEmail}, " · ")
		return connectObservation{note: note}, ""
	case localipc.OfficialModelsDiscover:
		params := localipc.OfficialModelsDiscoverParams{Product: q.product, ProviderID: q.provider, ExpectedRevision: q.revision, InstallationID: q.installation}
		r, err := c.OfficialModelsDiscover(ctx, params)
		if err != nil {
			return connectObservation{}, l.connectError(err)
		}
		return connectObservation{official: &r.OfficialModelsDiscover}, ""
	case localipc.ProviderModelsDiscover:
		r, err := c.ProviderModelsDiscover(ctx, localipc.ProviderModelsDiscoverParams{ProviderID: q.provider, ExpectedRevision: q.revision})
		if err != nil {
			return connectObservation{}, l.connectError(err)
		}
		v := r.ProviderModelsDiscover
		if v.ProviderID != q.provider || v.SavedRevision != q.revision {
			return connectObservation{}, tr("返回的连接或版本不符", "Returned connection or revision mismatch.")
		}
		state, ids = v.State, v.IDs
	case localipc.PresetModelsDiscover:
		r, err := c.PresetModelsDiscover(ctx, localipc.PresetModelsDiscoverParams{PresetID: q.product, APIKey: secret})
		if err != nil {
			return connectObservation{}, l.connectError(err)
		}
		state, ids = r.PresetModelsDiscover.State, r.PresetModelsDiscover.IDs
	}
	note := fmt.Sprintf(tr("远端返回 %d 项，不保证可用", "Remote returned %d entries. Access is not guaranteed."), len(ids))
	switch {
	case state == "unsupported":
		return connectObservation{}, tr("服务不支持模型列表，仍可手填", "Model lists unsupported. Enter IDs manually.")
	case state == "truncated":
		note = fmt.Sprintf(tr("列表已截断 · 远端返回 %d 项", "Truncated list · %d remote entries"), len(ids))
	case len(ids) == 0:
		note = tr("服务返回空列表，仍可手填", "Empty list. Enter IDs manually.")
	}
	return connectObservation{note: note, ids: ids}, ""
}

func (p *connectPanel) applyObservation(result connectObservation) {
	tr := p.lang.text
	f, q := &p.form, p.request
	if !p.matchesQuery(q) {
		return
	}
	if q.method == localipc.ACPInspect || q.method == localipc.MCPProbe {
		p.showCheck(result)
		return
	}
	p.note = result.note
	r := result.official
	if r == nil {
		if q.method != localipc.OfficialAccountRead {
			f.remote = result.ids
		}
		return
	}
	var verified []localipc.OfficialProgram
	var path string
	for _, program := range r.Programs {
		if program.State == "verified" && program.Executable != "" {
			verified = append(verified, program)
			if program.ID == r.InstallationID {
				path = program.Executable
			}
		}
	}
	if q.provider == "" {
		f.programs = verified
		if q.installation == "" && len(verified) > 1 {
			p.note = tr("发现多个已核验的程序，请选择一个安装后再查询", "Multiple verified installations. Select one before querying.")
			return
		}
	}
	if r.State != "ok" || path == "" {
		p.note = tr("未取得模型，请核对程序与登录，仍可手填", "No models retrieved. Check program and sign-in or enter IDs manually.")
		if r.State == "signed_out" {
			p.note = tr("请先在官方程序中登录，仍可手填", "Sign in with the official program or enter IDs manually.")
		}
		return
	}
	if q.provider == "" {
		if q.installation != "" && (r.InstallationID != q.installation || path != q.program) ||
			q.installation == "" && (len(verified) != 1 || f.program != f.product.program && f.program != path || f.original != nil && f.program != path) {
			p.note = tr("请明确选择已核验的安装后再查询", "Select a verified installation before querying.")
			return
		}
		if f.program != path {
			f.program = path
			f.resetSource()
			f.programs = verified
		}
	}
	f.remote = nil
	for _, model := range r.Models {
		if !model.Hidden {
			f.remote = append(f.remote, model.ID)
		}
		if providerconfig.OfficialEffortDriver(f.product.id) {
			if len(model.Efforts) > 0 {
				f.levels[model.ID] = slices.Clone(model.Efforts)
			} else {
				delete(f.levels, model.ID)
			}
		}
	}
	p.note = fmt.Sprintf(tr("程序已核验 · 返回 %d 个可见模型，不保证账号权限", "Program verified · %d visible models. Account access is not guaranteed."), len(f.remote))
}

func (f *connectForm) canInspectACP() bool {
	return f.acp() && !f.commandChanged() && f.original.Enabled && f.enabled &&
		!f.keepsPrivateArgs() && !privateText(f.program) && !connectPrivateArgs(f.args)
}

func (p *connectPanel) matchesQuery(q connectQuery) bool {
	if q.revision != "" && q.revision != p.view.SavedRevision || q.workspace != "" && q.workspace != p.workspace {
		return false
	}
	if q.method == localipc.MCPProbe {
		s := &p.server
		fields, problem := s.fields(p.lang)
		return p.page == "server" && p.view.MCP.Enabled && s.id == q.provider && s.saved != nil && s.saved.Enabled && s.enabled && len(fields) == 0 && problem == ""
	}
	if q.method == localipc.ACPInspect {
		return p.page == "form" && p.form.canInspectACP() && q.provider == p.form.id
	}
	return q.provider == "" || q.provider == p.form.id
}

func (p *connectPanel) showCheck(result connectObservation) {
	tr := p.lang.text
	q := p.request
	lines := []string{q.provider + " · " + q.workspace, tr("保存版本 · ", "Saved revision · ") + q.revision}
	if r := result.probe; r != nil {
		lines = append(lines, fmt.Sprintf(tr("MCP · %s · %d 项，禁用优先，未调用业务工具", "MCP · %s · %d entries. Deny takes priority. No tools called."), r.Status, len(r.Tools)))
		filter := providerconfig.MCPServer{AllowTools: p.server.allow, DenyTools: p.server.deny}
		for _, tool := range r.Tools {
			label := tr("禁用", "Denied")
			if tool.Allowed && filter.AllowsTool(tool.Name) {
				label = tr("允许", "Allowed")
			}
			lines = append(lines, label+" · "+tool.Name)
		}
	} else if r := result.acp; r != nil {
		lines = append(lines, "ACP · "+r.State+" · "+r.AgentName+" "+r.AgentVersion+" · "+r.Reason)
		if c := r.Capabilities; c != nil {
			on := p.lang.connectOn
			lines = append(lines, tr("程序自报能力，不代表权限", "Self-reported capabilities do not establish permissions"),
				tr("会话 · load ", "Session · load ")+on(c.Load)+" / resume "+on(c.Resume)+" / list "+on(c.List)+" / close "+on(c.Close)+" / delete "+on(c.Delete),
				tr("选项 ", "Options ")+on(c.Options)+tr(" · 标题 ", " · Title ")+on(c.Title)+tr(" · 系统提示 ", " · System prompt ")+on(c.SystemPrompt)+tr(" · 覆盖 ", " · Override ")+on(c.Override)+tr(" · 附加目录 ", " · Extra directories ")+on(c.AdditionalDirectories),
				tr("图像 ", "Image ")+on(c.Image)+tr(" · 音频 ", " · Audio ")+on(c.Audio)+tr(" · 上下文 ", " · Context ")+on(c.EmbeddedContext)+" · HTTP "+on(c.HTTP)+" · SSE "+on(c.SSE)+tr(" · 注销 ", " · Sign out ")+on(c.Logout))
		}
		for _, a := range r.AuthMethods {
			lines = append(lines, tr("登录方式 · ", "Sign-in method · ")+a.Name+" · "+a.Type+tr("，请在程序中完成", " · Complete in the program"))
		}
		for _, o := range r.Options {
			lines = append(lines, o.Name+" · "+o.Type+tr(" · 当前 ", " · Current ")+o.CurrentValue)
			for _, v := range o.Values {
				lines = append(lines, "  "+v.Name+" · "+v.Value)
			}
		}
	}
	// A program can echo its credentials in a tool name or option. Do not
	// turn such a reply into a report or a selectable, savable model.
	if slices.ContainsFunc(lines, privateText) {
		p.note = tr("检查结果疑似包含凭据，未显示或应用", "Possible credentials in check results. Nothing displayed or applied.")
		return
	}
	if result.acp != nil {
		p.form.applyACP(result.acp)
	}
	p.openReport(lines)
}

func (f *connectForm) applyACP(r *localipc.ACPInspectReport) {
	// Only a unique option identifies a setter. Thought levels belong
	// solely to the current model reported by this command in this project.
	option := func(name string) (string, []string) {
		var current string
		var values []string
		for _, o := range r.Options {
			if o.Category != name && (o.Category != "" || o.ID != name) {
				continue
			}
			if current != "" {
				return "", nil
			}
			current = o.CurrentValue
			for _, v := range o.Values {
				if name != "thought_level" || providerconfig.ValidACPThoughtLevel(v.Value) {
					values = append(values, v.Value)
				}
			}
		}
		return current, values
	}
	// Inspection alone must never publish new levels or change an edit.
	f.observedModel, f.observedLevels = "", nil
	current, models := option("model")
	f.remote = models
	_, f.modes = option("mode")
	if _, levels := option("thought_level"); current != "" && current != "@default" && len(levels) > 0 {
		f.observedModel, f.observedLevels = current, levels
	}
}
