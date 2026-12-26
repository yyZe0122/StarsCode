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
}

type connectObservation struct {
	note     string
	ids      []string
	official *localipc.OfficialModelsDiscoverReport
}

func (p *connectPanel) prepareQuery(action, id string) {
	f := &p.form
	if !p.inspection {
		p.note = "没有 inspection 权限或独立连接，仍可离线手填"
		return
	}
	q := connectQuery{product: f.product.id}
	if f.original != nil && action != "browse" && action != "install" {
		q.provider, q.revision = f.id, p.view.SavedRevision
	}
	switch {
	case action == "account":
		q.method = localipc.OfficialAccountRead
		q.description = "启动已保存的 " + f.id + " · " + f.program + "，使用本机登录读取脱敏账户，可能联网"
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
		q.description = "启动 " + f.product.name + " · " + q.program + "，使用本机登录查询模型和档位，可能联网"
	case f.original != nil:
		if f.original.Options.URLRedacted || !connectAddress(f.address) {
			p.note = "无法核对完整地址，请在桌面端检查已保存的实例"
			return
		}
		q.method = localipc.ProviderModelsDiscover
		q.description = "使用已保存的 " + f.id + " 及其原认证设置，联网查询 " + f.address + " 的模型列表"
	default:
		preset, ok := providerconfig.ModelListPreset(f.preset())
		if !ok || f.product.id == "custom" || preset.Protocol != f.protocol || preset.BaseURL != f.address {
			p.note = "自定义地址请先手填模型，保存后可查询"
			return
		}
		if f.auth != "secret" || !providerconfig.ValidPresetAPIKey(p.password.text) {
			p.note = "预置查询需要在掩码框输入有效密钥"
			return
		}
		q.method = localipc.PresetModelsDiscover
		q.product = f.preset()
		q.description = "使用本次输入的密钥，联网查询 " + preset.BaseURL + " 的模型列表"
	}
	p.page, p.request, p.armed, p.scroll = "query", q, false, 0
}

func (m *coreModel) runConnectQuery() tea.Cmd {
	p := m.connect.panel
	q, c, dial := p.request, p.client, m.cfg.Redial
	p.page, p.armed = "form", false
	if !p.current(m) || !p.inspection || !c.Negotiated().Allows(q.method) {
		p.note = "当前授权不允许查询，仍可手填"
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
			msg.problem = connectError(err)
			return
		}
		defer check.Close()
		if !check.Negotiated().Allows(q.method) || !check.Negotiated().Allows(localipc.ConfigGet) {
			msg.problem = "独立连接未获查询权限，仍可手填"
			return
		}
		msg.inspection, msg.problem = q.inspect(ctx, check, secret)
		return
	})
}

func (q connectQuery) inspect(ctx context.Context, c *coreclient.Client, secret string) (connectObservation, string) {
	var ids []string
	var state string
	switch q.method {
	case localipc.OfficialAccountRead:
		r, err := c.OfficialAccountRead(ctx, localipc.OfficialAccountReadParams{ProviderID: q.provider, ExpectedRevision: q.revision})
		if err != nil {
			return connectObservation{}, connectError(err)
		}
		v := r.OfficialAccountRead
		if !v.Valid() || v.Product != q.product || v.ProviderID != q.provider || v.SavedRevision != q.revision {
			return connectObservation{}, "账户目标与版本不符"
		}
		if v.State != "ok" {
			return connectObservation{}, "未取得账户，请在官方程序中核对登录"
		}
		note := strings.Join([]string{"脱敏账户", v.AuthType, v.Plan, v.MaskedEmail}, " · ")
		return connectObservation{note: note}, ""
	case localipc.OfficialModelsDiscover:
		params := localipc.OfficialModelsDiscoverParams{Product: q.product, ProviderID: q.provider, ExpectedRevision: q.revision, InstallationID: q.installation}
		r, err := c.OfficialModelsDiscover(ctx, params)
		if err != nil {
			return connectObservation{}, connectError(err)
		}
		return connectObservation{official: &r.OfficialModelsDiscover}, ""
	case localipc.ProviderModelsDiscover:
		r, err := c.ProviderModelsDiscover(ctx, localipc.ProviderModelsDiscoverParams{ProviderID: q.provider, ExpectedRevision: q.revision})
		if err != nil {
			return connectObservation{}, connectError(err)
		}
		v := r.ProviderModelsDiscover
		if v.ProviderID != q.provider || v.SavedRevision != q.revision {
			return connectObservation{}, "返回的连接或版本不符"
		}
		state, ids = v.State, v.IDs
	case localipc.PresetModelsDiscover:
		r, err := c.PresetModelsDiscover(ctx, localipc.PresetModelsDiscoverParams{PresetID: q.product, APIKey: secret})
		if err != nil {
			return connectObservation{}, connectError(err)
		}
		state, ids = r.PresetModelsDiscover.State, r.PresetModelsDiscover.IDs
	}
	note := fmt.Sprintf("远端返回 %d 项，不保证可用", len(ids))
	switch {
	case state == "unsupported":
		return connectObservation{}, "服务不支持模型列表，仍可手填"
	case state == "truncated":
		note = fmt.Sprintf("列表已截断 · 远端返回 %d 项", len(ids))
	case len(ids) == 0:
		note = "服务返回空列表，仍可手填"
	}
	return connectObservation{note: note, ids: ids}, ""
}

func (p *connectPanel) applyObservation(result connectObservation) {
	f, q := &p.form, p.request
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
			p.note = "发现多个已核验的程序，请选择一个安装后再查询"
			return
		}
	}
	if r.State != "ok" || path == "" {
		p.note = "未取得模型，请核对程序与登录，仍可手填"
		if r.State == "signed_out" {
			p.note = "请先在官方程序中登录，仍可手填"
		}
		return
	}
	if q.provider == "" {
		if q.installation != "" && (r.InstallationID != q.installation || path != q.program) ||
			q.installation == "" && (len(verified) != 1 || f.program != f.product.program && f.program != path || f.original != nil && f.program != path) {
			p.note = "请明确选择已核验的安装后再查询"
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
	p.note = fmt.Sprintf("程序已核验 · 返回 %d 个可见模型，不保证账号权限", len(f.remote))
}
