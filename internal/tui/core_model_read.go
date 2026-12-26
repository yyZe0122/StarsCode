package tui

import (
	"context"
	"maps"
	"regexp"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type coreModelState struct {
	read   *coreModelRead
	blanks map[string]bool
	recent []coreModelRef
	memory coreModelPreferences
}

// A read is valid for one opening of the options menu or one untouched blank
// draft. Moving away and back cannot make an old result current again.
type coreModelScope struct {
	client           *coreclient.Client
	workspace, draft string
	turn             coreRunView
	binding          localipc.HandoffSelection
	language         promptlang.Language
}

func (m *coreModel) modelScope() coreModelScope {
	return coreModelScope{m.client, m.cfg.Workspace, m.draftKey, m.turnView(), m.binding.selection, m.promptLanguage()}
}

type coreModelRead struct {
	scope        coreModelScope
	owner        *coreModelOptions
	selection    coreTurnSelection
	input, label string
	stop         context.CancelFunc
	apply        func(coreModelData) tea.Cmd
}

type coreModelData struct {
	problem string
	catalog localipc.CatalogPage
	config  localipc.ConfigView
	rule    localipc.ModelRuleView
	preview localipc.ModelRuleSummary
	project string
	profile *starTurnProfile
}

type coreModelReadMsg struct {
	read *coreModelRead
	data coreModelData
}

func (m *coreModel) stopModelRead() {
	if q := m.models.read; q != nil {
		q.stop()
		m.models.read = nil
	}
}

func (m *coreModel) cancelModelPrefill() {
	if q := m.models.read; q != nil && q.owner == nil {
		m.stopModelRead()
	}
}

func (m *coreModel) expireModelOptions() {
	m.stopCatalog()
	// Continue swallowing keystrokes and paste until Esc.
	*m.modelPicker = coreModelPicker{options: &coreModelOptions{lang: m.ui(), page: "expired", title: m.ui().text("目标或连接已变化，Esc 关闭后重选", "Target or connection changed. Esc close and reselect.")}}
}

func (m *coreModel) syncModelOptions() {
	if q := m.models.read; q != nil && (q.scope != m.modelScope() || m.client.Disconnected()) {
		m.stopModelRead()
	}
	if p := m.modelPicker; p != nil && p.options != nil {
		o := p.options
		if o.page != "expired" && (o.scope != m.modelScope() || m.client.Disconnected() ||
			o.selection != m.selections[m.draftKey] || o.input != m.input.Value()) {
			m.expireModelOptions()
			m.refresh(false)
		}
	}
}

func (m *coreModel) readModelOptions(label string, work func(context.Context, *coreclient.Client) coreModelData, apply func(coreModelData) tea.Cmd) tea.Cmd {
	m.stopModelRead()
	ctx, stop := context.WithTimeout(m.ctx, connectTimeout)
	q := &coreModelRead{scope: m.modelScope(), selection: m.selections[m.draftKey], input: m.input.Value(), label: label, stop: stop, apply: apply}
	if m.modelPicker != nil {
		q.owner = m.modelPicker.options
		q.owner.note = ""
	}
	m.models.read = q
	m.refresh(false)
	return func() tea.Msg {
		defer stop()
		return coreModelReadMsg{q, work(ctx, q.scope.client)}
	}
}

func (m *coreModel) receiveModelRead(msg coreModelReadMsg) tea.Cmd {
	q := msg.read
	if q != m.models.read {
		return nil
	}
	m.stopModelRead()
	if q.scope != m.modelScope() || q.selection != m.selections[m.draftKey] || q.input != m.input.Value() ||
		m.client.Disconnected() || q.owner == nil && m.hasPanel() ||
		q.owner != nil && (m.modelPicker == nil || m.modelPicker.options != q.owner) {
		return nil
	}
	defer m.refresh(false)
	if msg.data.problem != "" {
		if q.owner == nil {
			m.notice = m.ui().text("项目默认未套用 · ", "Project default skipped · ") + msg.data.problem
		} else {
			q.owner.note = msg.data.problem
		}
		return nil
	}
	return q.apply(msg.data)
}

type coreModelRef struct {
	Driver string `json:"driver"`
	Model  string `json:"model"`
}

// Cover credential syntax in pasted JSON, query strings and basic-auth
// URLs as well as the tokens redacted by the profile editor.
var modelCredential = regexp.MustCompile(`(?i)\bbasic\s+\S+|(?:\b|_)(?:api[_-]?key|authorization|(?:access[_-]?|refresh[_-]?|id[_-]?)?token|password|(?:client[_-]?)?secret)(?:\\?["'])?\s*[:=]\s*\S+|\b(?:sk-|ghp_)[\w-]{6,}|://[^/\s]+@`)

func modelSensitive(s string) bool {
	return starSensitive(s) || modelCredential.MatchString(s)
}

func modelSafeText(s string) string {
	if modelCredential.MatchString(s) {
		return "〔疑似凭据，已隐藏〕"
	}
	return starText(s)
}

func (ref coreModelRef) valid() bool {
	return slices.Contains(coreModelDrivers[:], ref.Driver) && workflow.ValidModel(ref.Model) &&
		!starUnsafe(ref.Model, false) && !modelSensitive(ref.Model)
}

func modelRef(item localipc.CatalogItem) coreModelRef {
	return coreModelRef{item.Driver, item.Model}
}

func (ref coreModelRef) target() *coreModelTarget {
	return &coreModelTarget{ref: ref.Model, driverID: ref.Driver, catalog: true}
}

func (l uiLanguage) modelCatalogProblem() string {
	return l.text("模型目录、版本或权限已变化，请重新核对", "Model catalog, revision or permissions changed. Review again.")
}

// A provider can change address while keeping the same full model ID.
// Bracket a catalog read with the saved revision when the host exposes it.
func (l uiLanguage) readModelTurnReview(catalog bool) func(context.Context, *coreclient.Client) coreModelData {
	return func(ctx context.Context, c *coreclient.Client) coreModelData {
		var d coreModelData
		if c.Negotiated().Allows(localipc.ConfigGet) {
			d.config, d.problem = l.connectRead(ctx, c, "")
			if d.problem != "" || !catalog {
				return d
			}
		}
		if catalog {
			before := d.config.SavedRevision
			d = l.readTurnModels(ctx, c)
			if before != "" && d.problem == "" {
				d.config, d.problem = l.connectRead(ctx, c, "")
				if d.config.SavedRevision != before {
					d.problem = l.modelCatalogProblem()
				}
			}
		}
		return d
	}
}

func (l uiLanguage) readTurnModels(ctx context.Context, c *coreclient.Client) coreModelData {
	if !c.Negotiated().Allows(localipc.ConfigCatalog) || !c.Negotiated().Allows("start_turn") {
		return coreModelData{problem: l.text("需要 core 和 profiles 权限", "Requires core and profiles permissions.")}
	}
	var catalog localipc.CatalogPage
	req := localipc.ConfigCatalogParams{View: "running", Continuity: c.HandoffNegotiated()}
	seen := make(map[string]bool)
	refs := make(map[string]bool)
	for {
		v, err := c.ConfigCatalog(ctx, req)
		if err != nil {
			return coreModelData{problem: l.connectError(err)}
		}
		page := v.Catalog
		if page.View != req.View || page.Basis != "running" && page.Basis != "prospective" ||
			req.Cursor != "" && (catalog.Basis != page.Basis || catalog.Main != page.Main || !maps.Equal(catalog.Models, page.Models)) ||
			page.NextCursor != "" && (len(page.Items) == 0 || seen[page.NextCursor]) {
			return coreModelData{problem: l.modelCatalogProblem()}
		}
		if req.Cursor == "" {
			catalog = page
			catalog.Items = nil
			catalog.NextCursor = ""
		}
		for _, item := range page.Items {
			if item.Model == "" {
				continue
			}
			id, _, ok := driver.SplitModelRef(item.Model)
			if !ok || id != item.ProviderID || refs[item.Model] {
				return coreModelData{problem: l.modelCatalogProblem()}
			}
			refs[item.Model] = true
			if item.Enabled && modelRef(item).valid() && (item.Driver == driver.NativeID || c.Negotiated().Mode == localipc.ModePersistent) {
				catalog.Items = append(catalog.Items, item)
			}
		}
		if page.NextCursor == "" {
			return coreModelData{catalog: catalog}
		}
		req.Cursor = page.NextCursor
		seen[req.Cursor] = true
	}
}

// Never treat a deleted configured model as a manual pass-through key.
func findTurnModel(page localipc.CatalogPage, ref coreModelRef) (localipc.CatalogItem, bool) {
	for _, item := range page.Items {
		if item.Model == ref.Model && (ref.Driver == "" || ref.Driver == item.Driver) {
			return item, true
		}
	}
	return localipc.CatalogItem{}, false
}

func modelAllowed(cap localipc.Capability) bool {
	return cap.State == "allowed" || cap.State == "conditional"
}

func (m *coreModel) allowsTurnModel(item localipc.CatalogItem, s coreTurnSelection) bool {
	if !item.Enabled || m.needsPersistentDriver(item.Driver) || !modelAllowed(item.Capabilities.Root) {
		return false
	}
	role := m.binding.selection.Role
	if s.role != nil {
		role = *s.role
	}
	if s.profile != nil {
		role = s.profile.selection.Role
	}
	if role == driver.RoleExplore && !modelAllowed(item.Capabilities.Explore) ||
		(s.mode != nil && *s.mode == driver.Plan || s.profile != nil && s.profile.selection.Mode == string(driver.Plan)) &&
			!modelAllowed(item.Capabilities.Plan) {
		return false
	}
	if s.model == nil || s.model.reference(m.currentDriver()) != modelRef(item) {
		s.model = modelRef(item).target()
	}
	return !s.needsHandoff(m.binding.selection) || modelAllowed(item.Capabilities.Handoff)
}

func (m *coreModel) turnModelRef(s coreTurnSelection, catalog localipc.CatalogPage) coreModelRef {
	if s.model != nil {
		return s.model.reference(m.currentDriver())
	}
	if m.root.TreeID != "" {
		return coreModelRef{m.binding.selection.Driver, m.binding.selection.Model}
	}
	if s.profile != nil {
		if s.profile.automatic {
			return coreModelRef{}
		}
		return coreModelRef{s.profile.selection.Driver, s.profile.selection.Model}
	}
	return coreModelRef{Model: catalog.Main}
}

func (m *coreModel) checkTurnModels(s coreTurnSelection, page localipc.CatalogPage) string {
	if problem := m.modelSelectionProblem(s); problem != "" {
		return problem
	}
	if s.role != nil && m.root.TreeID != "" && *s.role != m.binding.selection.Role {
		return m.ui().text("已有对话不能更换职责", "Cannot change roles on an existing chat.")
	}
	if s.child != nil {
		child, ok := findTurnModel(page, *s.child)
		if !ok || !modelAllowed(child.Capabilities.Child) {
			return m.ui().text("子任务模型不可用，请重选", "Subtask model unavailable. Select again.")
		}
		host := m.turnModelRef(s, page)
		if s.profile != nil && s.model == nil {
			host = coreModelRef{s.profile.selection.Driver, s.profile.selection.Model}
		}
		main, ok := findTurnModel(page, host)
		if !ok || !modelAllowed(main.Capabilities.HostTasks) ||
			s.profile != nil && driver.Permission(s.profile.selection.Permission)&driver.Task == 0 {
			return m.ui().text("主模型或恒星不支持委派，请重选或恢复子任务默认", "Main model or Star does not support delegation. Reselect or restore the subtask default.")
		}
	}
	if s.model != nil || s.profile == nil && m.root.TreeID == "" {
		item, ok := findTurnModel(page, m.turnModelRef(s, page))
		if !ok || !m.allowsTurnModel(item, s) {
			return m.ui().text("主模型与目录、权限或模式不符，请重选", "Main model does not match the catalog, permissions or mode. Reselect.")
		}
		if s.effort != nil && !slices.Contains(item.Efforts, s.effort.level) {
			return m.ui().text("该模型的强度已失效，请重选", "Effort unavailable for this model. Select again.")
		}
	}
	return ""
}
