package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

var modelDefaultSlots = [...]struct{ slot, zh, en string }{
	{providerconfig.RoleMain, "主模型", "Main model"},
	{providerconfig.RoleSubagent, "子任务", "Subtasks"},
	{providerconfig.RoleWeb, "网页", "Web"},
	{providerconfig.RoleCompact, "压缩", "Compression"},
	{providerconfig.RoleImage, "绘图", "Drawing"},
}

func (m *coreModel) openModelDefaults() tea.Cmd {
	l := m.ui()
	tr := l.text
	o := m.modelPicker.options
	if !m.cfg.Persistent || !m.client.Negotiated().Allows(localipc.ConfigApply) {
		o.note = tr("默认分配需要持久 Core 和配置管理权限", "Defaults require persistent Core and configuration permissions.")
		return nil
	}
	if m.connect.pending != nil {
		return m.openConnect("", true)
	}
	return m.readModelOptions(tr("读取已保存的默认分配", "Loading saved defaults"), func(ctx context.Context, c *coreclient.Client) coreModelData {
		before, problem := l.connectRead(ctx, c, "")
		if problem != "" {
			return coreModelData{problem: problem}
		}
		if before.State != "editable" {
			return coreModelData{problem: tr("请先添加连接并配置主模型", "Add a connection and configure the main model first.")}
		}
		items, problem := l.connectCatalog(ctx, c)
		if problem != "" {
			return coreModelData{problem: problem}
		}
		view, problem := l.connectRead(ctx, c, "")
		if problem != "" || view.SavedRevision != before.SavedRevision || view.State != "editable" {
			return coreModelData{problem: l.modelCatalogProblem()}
		}
		return coreModelData{config: view, catalog: localipc.CatalogPage{Items: items}}
	}, func(d coreModelData) tea.Cmd {
		p := &connectPanel{lang: l, client: o.scope.client, gen: m.gen, workspace: o.scope.workspace, draft: o.scope.draft,
			view: d.config, items: d.catalog.Items, manage: true, page: "choose"}
		o.show("defaults", tr("全局默认分配 · 不改变已绑定的会话", "Global defaults · Existing sessions stay bound."))
		for _, slot := range modelDefaultSlots {
			value := p.binding(slot.slot)
			if value == "" {
				value = tr("未指定", "Unassigned")
			}
			label := tr(slot.zh, slot.en)
			o.add(label+" · "+starText(value), func() tea.Cmd {
				return m.modelDefaultChoices(p, slot.slot, label)
			})
		}
		return nil
	})
}

func (m *coreModel) modelDefaultChoices(p *connectPanel, slot, label string) tea.Cmd {
	l := m.ui()
	tr := l.text
	o := m.modelPicker.options
	o.show("slot", tr("全局默认 · ", "Global default · ")+label)
	choose := func(value string) tea.Cmd {
		if !p.current(m) || !p.client.Negotiated().Allows(localipc.ConfigApply) || m.connect.pending != nil {
			o.note = tr("已有待核实写入或授权变化，请按 F2 核实", "Pending write or permissions changed. Verify with F2.")
			return nil
		}
		if value == p.binding(slot) || value == "" && slot == providerconfig.RoleMain {
			o.note = tr("没有可保存的修改", "No changes to save")
			return nil
		}
		review := func() tea.Cmd {
			target := value
			if target == "" {
				target = tr("清空", "Clear")
			}
			p.reviewOps(tr("更改全局默认", "Change global default · ")+label, target, []providerconfig.Operation{{Op: "set_binding", Slot: slot, Ref: new(value)}},
				label+" · "+modelSafeText(p.binding(slot))+" → "+target,
				tr("影响本机所有项目后续使用此默认值的任务，可能改变外发目标及费用。既有会话绑定和其他用途保持不变。", "Future tasks using this default across all local projects may send data to a different recipient and incur different costs. Existing bindings and other defaults stay unchanged."))
			m.setPanel(coreNoPanel)
			m.connect.panel = p
			return nil
		}
		if slot != providerconfig.RoleImage || value == "" {
			return review()
		}
		id, key, _ := driver.SplitModelRef(value)
		revision := p.view.SavedRevision
		return m.readModelOptions(tr("核对绘图能力", "Checking drawing support"), func(ctx context.Context, c *coreclient.Client) coreModelData {
			v, problem := l.connectGetModel(ctx, c, id, key, revision)
			if problem == "" && v.Model == nil {
				v, problem = l.connectGetModel(ctx, c, id, value, revision)
			}
			if problem == "" && (v.Model == nil || !v.Model.ImageOutput || !v.Provider.Enabled || connectSavedProtocol(v.Provider) != providerconfig.ProtocolOpenAIResponses) {
				problem = tr("绘图须选启用 imageOutput 的 Native Responses 模型", "Drawing requires a Native Responses model with imageOutput enabled.")
			}
			return coreModelData{problem: problem}
		}, func(coreModelData) tea.Cmd { return review() })
	}
	if slot != providerconfig.RoleMain {
		o.add(tr("未指定 · 清空此用途", "Unassigned · Clear this use"), func() tea.Cmd { return choose("") })
	}
	for _, item := range p.items {
		if !modelRef(item).valid() || !connectCanBind(slot, item) {
			continue
		}
		o.add(item.Model+" · "+item.Driver, func() tea.Cmd { return choose(item.Model) })
	}
	if len(o.rows) == 0 {
		o.note = tr("没有可用条目，请先管理模型连接", "No entries available. Manage connections first.")
	}
	return nil
}
