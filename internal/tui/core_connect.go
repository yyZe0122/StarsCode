package tui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// The write belongs to this TUI, not a particular panel or conversation.
type coreConnectState struct {
	panel   *connectPanel
	pending *connectWrite
}

type connectWrite struct {
	query  localipc.GetCommandReceiptParams
	target connectTarget
	job    *connectJob
	late   *connectOutcome
}

type connectJob struct {
	kind string
	stop context.CancelFunc
}

const connectTimeout = 45 * time.Second

type coreConnectMsg struct {
	job        *connectJob
	problem    string
	view       localipc.ConfigView
	items      []localipc.CatalogItem
	aliases    map[string]string
	modelKey   string
	inspection connectObservation
	outcome    connectOutcome
}

type connectPanel struct {
	lang                    uiLanguage
	client                  *coreclient.Client
	gen                     uint64
	workspace               string
	draft                   string
	job                     *connectJob
	view                    localipc.ConfigView
	items                   []localipc.CatalogItem
	page                    string
	manage                  bool
	shortcut                string
	focus, previous, scroll int
	note                    string
	form                    connectForm
	edit                    string
	editBlocked             bool
	editor                  coreAnswerEditor
	password                coreAnswerEditor
	inspection              bool
	request                 connectQuery
	armed                   bool
	plan                    connectPlan
	repair                  bool
	from                    string
	sectionFocus            int
	report                  []string
	role                    string
	model                   connectModelEdit
	remove                  connectRemoval
	server                  connectServer
	credentialHeader        string
	refName                 string
	manualReceipt           *connectWrite
}

func (m *coreModel) connectActive() bool {
	p := m.connect.panel
	// Reconnection and a newly assigned tree need not pass through setPanel.
	// Discard the old editor immediately, but keep capturing input until Esc.
	if p != nil && p.page != "stop" && !p.current(m) {
		if p.job != nil {
			p.job.stop()
		}
		*p = connectPanel{page: "stop", note: m.ui().text("连接或授权已变更，请关闭后重新打开", "Connection or permissions changed. Close and reopen.")}
	}
	return p != nil
}
func (m *coreModel) connectWaiting() bool {
	p := m.connect.panel
	return p != nil && (p.job != nil || m.connect.pending != nil && m.connect.pending.job != nil)
}

func (m *coreModel) closeConnect() {
	if p := m.connect.panel; p != nil {
		if p.job != nil {
			p.job.stop()
		}
		p.password, p.editor = coreAnswerEditor{}, coreAnswerEditor{}
		m.connect.panel = nil
	}
}

func (p *connectPanel) current(m *coreModel) bool {
	return m.cfg.Persistent && p.gen == m.gen && p.workspace == m.cfg.Workspace && p.draft == m.draftKey && p.client == m.client && m.client.Negotiated().Allows(localipc.ConfigGet)
}

func (p *connectPanel) start(parent context.Context, kind string, work func(context.Context) coreConnectMsg) tea.Cmd {
	ctx, stop := context.WithTimeout(parent, connectTimeout)
	job := &connectJob{kind: kind, stop: stop}
	p.job = job
	return func() tea.Msg {
		defer stop()
		msg := work(ctx)
		msg.job = job
		return msg
	}
}

func (m *coreModel) openConnect(product string, manage bool) tea.Cmd {
	m.setPanel(coreNoPanel)
	defer m.refresh(false)
	lang := m.ui()
	p := &connectPanel{lang: lang, client: m.client, gen: m.gen, workspace: m.cfg.Workspace, draft: m.draftKey, manage: manage, shortcut: product, page: "choose"}
	m.connect.panel = p
	if !p.current(m) {
		p.page, p.note = "stop", lang.text("连接管理需要持久 Core 与 profiles 权限", "Connections require persistent Core and profiles access.")
		return nil
	}
	p.inspection = m.cfg.Redial != nil && p.client.Negotiated().Allows(localipc.OfficialModelsDiscover)
	if m.connect.pending != nil {
		p.page = "receipt"
		return nil
	}
	c := p.client
	return p.start(m.ctx, "读取本机配置", func(ctx context.Context) (msg coreConnectMsg) {
		msg.view, msg.problem = lang.connectRead(ctx, c, "")
		if msg.problem == "" && msg.view.State == "editable" {
			msg.items, msg.problem = lang.connectCatalog(ctx, c)
		}
		return
	})
}

func (p *connectPanel) newForm(product connectProduct) {
	p.form = newConnectForm(product, p.items)
	p.form.lang = p.lang
	p.page, p.previous, p.focus, p.note = "form", p.focus, 0, ""
}

func (p *connectPanel) manageForm(parent context.Context, id string) tea.Cmd {
	c, revision, items, lang := p.client, p.view.SavedRevision, p.items, p.lang
	return p.start(parent, "读取连接", func(ctx context.Context) (msg coreConnectMsg) {
		msg.view, msg.problem = lang.connectRead(ctx, c, id)
		if msg.problem == "" && (msg.view.SavedRevision != revision || msg.view.State != "editable" || msg.view.Provider == nil || msg.view.Provider.ID != id) {
			msg.problem = lang.text("连接或版本已变更，请重新打开核对", "Connection or revision changed. Reopen to review.")
		}
		if msg.problem == "" && msg.view.Provider.Driver == "" {
			msg.aliases, msg.problem = lang.connectModelAliases(ctx, c, msg.view, items)
		}
		return
	})
}

func (m *coreModel) submitConnect() tea.Cmd {
	p := m.connect.panel
	plan, c, lang := p.plan, p.client, m.ui()
	method := plan.method()
	if !p.current(m) || m.connect.pending != nil || method != "" && !c.Negotiated().Allows(method) {
		return nil
	}
	var secret string
	if plan.target.addKey || method == localipc.CredentialSet {
		secret = p.password.text
	}
	p.password = coreAnswerEditor{}
	p.armed = false
	cmd := p.start(m.ctx, "保存并核对目录", func(ctx context.Context) coreConnectMsg {
		defer func() { secret = "" }()
		return coreConnectMsg{outcome: plan.save(ctx, c, secret, lang)}
	})
	if method != "" {
		m.connect.pending = &connectWrite{job: p.job, target: plan.target, query: localipc.GetCommandReceiptParams{
			OriginInstance: c.Negotiated().InstanceID, Method: method,
		}}
	}
	return cmd
}

func (m *coreModel) verifyConnect() tea.Cmd {
	lang := m.ui()
	tr := lang.text
	p, w := m.connect.panel, m.connect.pending
	if w == nil || w.job != nil || !p.current(m) {
		return nil
	}
	c, dial, query, target := p.client, m.cfg.Redial, w.query, w.target
	if !c.Negotiated().Allows(query.Method) || w.late == nil && (query.Method != localipc.ModelRuleSave && c.Negotiated().InstanceID != query.OriginInstance || query.RequestID == "") {
		p.note = tr("无法核实原请求，保持锁定", "Cannot verify the original request. Still locked.")
		return nil
	}
	if w.late != nil {
		// An actual, conclusive reply was received after leaving its panel.
		// Acknowledge it explicitly, but never select into a different draft.
		p.page, p.note = "stop", w.late.problem
		if p.note == "" {
			p.note = tr("原写入已核实，未继续操作", "Original write verified. No further action taken.")
		}
		m.connect.pending = nil
		return nil
	}
	const kind = "核实原写入回执"
	if dial == nil {
		cmd := p.start(m.ctx, kind, func(ctx context.Context) coreConnectMsg {
			return coreConnectMsg{outcome: lang.checkConnectReceipt(ctx, c, query, target)}
		})
		w.job = p.job
		return cmd
	}
	// A blank draft has no subscription to recover its transport. Let the
	// main work queue own the replacement until Update or shutdown takes it.
	if m.work != nil || m.resume != nil {
		p.note = tr("请等待当前 Core 请求完成后再核实", "Wait for the current Core request to finish before verifying.")
		return nil
	}
	job := &connectJob{kind: kind}
	p.job, w.job = job, job
	work := &coreWork{kind: coreCheckConnect}
	cmd := m.begin(work, func(ctx context.Context) coreWorkResult {
		ctx, stop := context.WithTimeout(ctx, connectTimeout)
		defer stop()
		next, _, err := lang.redialCore(ctx, c, dial)
		msg := &coreConnectMsg{job: job}
		if err != nil {
			msg.outcome = connectOutcome{unknown: true, problem: tr("无法连接原 Core，保持锁定", "Cannot reach the original Core. Still locked.")}
		} else {
			msg.outcome = lang.checkConnectReceipt(ctx, next, query, target)
		}
		return coreWorkResult{client: next, connect: msg}
	})
	job.stop = work.stop
	return cmd
}

func (m *coreModel) currentConnectJob(job *connectJob) bool {
	p := m.connect.panel
	return p != nil && job != nil && p.job == job && p.current(m)
}

func (m *coreModel) receiveConnect(msg coreConnectMsg) tea.Cmd {
	tr := m.ui().text
	p, w := m.connect.panel, m.connect.pending
	current := m.currentConnectJob(msg.job)
	if w != nil && w.job == msg.job && msg.job != nil {
		w.job = nil
		out := msg.outcome
		if out.unknown {
			if w.query.RequestID == "" {
				w.query.Method, w.query.RequestID = out.method, out.requestID
			}
		} else if !current && w.query.RequestID == "" {
			w.late = &out
		}
		if current && !out.unknown {
			m.connect.pending = nil
		}
	}
	if !current {
		if p != nil {
			m.refresh(false)
		}
		return nil
	}
	defer m.refresh(false)
	p.job = nil
	p.note = msg.problem
	if p.note != "" {
		if p.view.State == "" {
			p.page = "stop"
		}
		return nil
	}
	switch msg.job.kind {
	case "读取本机配置":
		p.view, p.items = msg.view, msg.items
		if p.manage && p.view.State == "missing" {
			p.manage = false
			p.note = tr("暂无连接，请选择产品新建", "No connections. Select a product to add one.")
		}
		if p.shortcut == connectACP.id {
			p.focus = len(connectProducts)
			p.newForm(connectACP)
		} else if p.shortcut != "" {
			i := slices.IndexFunc(connectProducts, func(v connectProduct) bool { return v.id == p.shortcut })
			if i >= 0 {
				p.focus = i
				p.newForm(connectProducts[i])
			}
		}
	case "读取连接":
		f, problem := p.lang.savedConnectForm(msg.view, p.items)
		if problem != "" {
			p.note = problem
			return nil
		}
		p.form = f
		p.form.aliases = msg.aliases
		p.page, p.previous, p.focus = "form", p.focus, 0
	case "读取模型":
		p.openModelEdit(msg.modelKey, msg.view)
	case "读取 MCP", "读取职责":
		p.view.MCP, p.view.Roles = msg.view.MCP, msg.view.Roles
		p.previous, p.focus = p.focus, 0
		p.page = "roles"
		if msg.view.MCP != nil {
			p.page = "mcp"
		}
	case "查询":
		if p.client.Disconnected() {
			p.note = tr("连接已断开，请重新打开后核对", "Disconnected. Reopen to verify.")
			return nil
		}
		p.applyObservation(msg.inspection)
	case "保存并核对目录", "核实原写入回执":
		m.finishConnect(msg.outcome)
	}
	return nil
}

func (m *coreModel) finishConnect(out connectOutcome) {
	tr := m.ui().text
	p := m.connect.panel
	p.armed = false
	p.note = out.problem
	if out.unknown {
		p.page = "receipt"
		if p.plan.target.addKey && out.method == localipc.CredentialSet && out.revision != "" {
			// A definite rejection of this second write may only return to
			// credential repair, even after several inconclusive checks.
			p.repair = true
			p.plan = connectPlan{target: p.plan.target, apply: localipc.ConfigApplyParams{ExpectedRevision: out.revision}}
		} else if !p.repair {
			p.plan = connectPlan{target: p.plan.target}
		}
		return
	}
	// A reopened panel may check an earlier receipt, never take over that
	// panel's second write or stage its selection.
	if p.plan.target.id == "" {
		p.page = "stop"
		if p.note == "" {
			p.note = tr("原写入已核实，未继续操作", "Original write verified. No further action taken.")
		}
		return
	}
	if out.problem != "" {
		if p.repair && out.method == localipc.CredentialSet && out.revision == "" {
			out.revision = p.plan.apply.ExpectedRevision
		}
		switch {
		case p.plan.target.addKey && out.revision != "" && out.method == localipc.CredentialSet:
			p.page, p.repair, p.focus = "form", true, 0
			p.plan = connectPlan{target: p.plan.target, apply: localipc.ConfigApplyParams{ExpectedRevision: out.revision}}
			p.note = tr("配置已保存，仅补密钥 · ", "Configuration saved. Add only the key · ") + out.problem
		case out.revision != "":
			p.page = "stop"
			p.note = tr("未选用，请核对保存结果 · ", "No selection made. Check the save result · ") + out.problem
		default:
			p.page = p.from
		}
		return
	}
	target := p.plan.target
	if target.manage != "" {
		m.continuity = nil
		p.page, p.note = "stop", tr("已保存 · ", "Saved · ")+target.description(m.ui())+tr(" · 未切换模型或发送草稿", " · Model unchanged. Draft unsent.")
		return
	}
	_, err := m.stageModel(target.ref, target.driver, nil)
	if err != nil {
		p.page, p.note = "stop", tr("无法选用，请核对模型引用", "Cannot select. Check the model reference.")
		return
	}
	m.closeConnect()
	m.continuity = nil
	m.notice = tr("已核对连接并选用于下一轮，尚未发送", "Connection verified and selected for the next turn. Draft unsent.")
	m.reconcileHandoff()
}
