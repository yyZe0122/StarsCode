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
	inspection connectObservation
	outcome    connectOutcome
}

type connectPanel struct {
	client                  *coreclient.Client
	gen                     uint64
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
	editor                  coreAnswerEditor
	password                coreAnswerEditor
	inspection              bool
	request                 connectQuery
	armed                   bool
	plan                    connectPlan
	repair                  bool
}

func (m *coreModel) connectActive() bool {
	p := m.connect.panel
	// Reconnection and a newly assigned tree need not pass through setPanel.
	// Discard the old editor immediately, but keep capturing input until Esc.
	if p != nil && p.page != "stop" && !p.current(m) {
		if p.job != nil {
			p.job.stop()
		}
		*p = connectPanel{page: "stop", note: "连接或授权已变更，请关闭后重新打开"}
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
		p.password = coreAnswerEditor{}
		m.connect.panel = nil
	}
}

func (p *connectPanel) current(m *coreModel) bool {
	return m.cfg.Persistent && p.gen == m.gen && p.draft == m.draftKey && p.client == m.client && m.client.Negotiated().Allows(localipc.ConfigGet)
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
	p := &connectPanel{client: m.client, gen: m.gen, draft: m.draftKey, manage: manage, shortcut: product, page: "choose"}
	m.connect.panel = p
	if !p.current(m) {
		p.page, p.note = "stop", "连接管理需要持久 Core 与 profiles 权限"
		return nil
	}
	p.inspection = m.cfg.Redial != nil && p.client.Negotiated().Allows(localipc.OfficialModelsDiscover)
	if m.connect.pending != nil {
		p.page = "receipt"
		return nil
	}
	c := p.client
	return p.start(m.ctx, "读取本机配置", func(ctx context.Context) (msg coreConnectMsg) {
		msg.view, msg.problem = connectRead(ctx, c, "")
		if msg.problem == "" && msg.view.State == "editable" {
			msg.items, msg.problem = connectCatalog(ctx, c)
		}
		return
	})
}

func (p *connectPanel) newForm(product connectProduct) {
	p.form = newConnectForm(product, p.items)
	p.page, p.previous, p.focus, p.note = "form", p.focus, 0, ""
}

func (p *connectPanel) manageForm(parent context.Context, id string) tea.Cmd {
	c, revision := p.client, p.view.SavedRevision
	return p.start(parent, "读取连接", func(ctx context.Context) (msg coreConnectMsg) {
		msg.view, msg.problem = connectRead(ctx, c, id)
		if msg.problem == "" && (msg.view.SavedRevision != revision || msg.view.State != "editable" || msg.view.Provider == nil || msg.view.Provider.ID != id) {
			msg.problem = "连接或版本已变更，请重新打开核对"
		}
		return
	})
}

func (m *coreModel) submitConnect() tea.Cmd {
	p := m.connect.panel
	plan, c := p.plan, p.client
	method := plan.method()
	if !p.current(m) || m.connect.pending != nil || method != "" && !c.Negotiated().Allows(method) {
		return nil
	}
	secret := p.password.text
	p.password = coreAnswerEditor{}
	p.armed = false
	cmd := p.start(m.ctx, "保存并核对目录", func(ctx context.Context) coreConnectMsg {
		defer func() { secret = "" }()
		return coreConnectMsg{outcome: plan.save(ctx, c, secret)}
	})
	if method != "" {
		m.connect.pending = &connectWrite{job: p.job, target: plan.target, query: localipc.GetCommandReceiptParams{
			OriginInstance: c.Negotiated().InstanceID, Method: method,
		}}
	}
	return cmd
}

func (m *coreModel) verifyConnect() tea.Cmd {
	p, w := m.connect.panel, m.connect.pending
	if w == nil || w.job != nil || !p.current(m) {
		return nil
	}
	c, dial, query, target := p.client, m.cfg.Redial, w.query, w.target
	if c.Negotiated().InstanceID != query.OriginInstance || !c.Negotiated().Allows(query.Method) || w.late == nil && query.RequestID == "" {
		p.note = "无法核实原请求，保持锁定"
		return nil
	}
	if w.late != nil {
		// An actual, conclusive reply was received after leaving its panel.
		// Acknowledge it explicitly, but never select into a different draft.
		p.page, p.note = "stop", w.late.problem
		if p.note == "" {
			p.note = "原写入已核实，请重新打开选用"
		}
		m.connect.pending = nil
		return nil
	}
	const kind = "核实原写入回执"
	if dial == nil {
		cmd := p.start(m.ctx, kind, func(ctx context.Context) coreConnectMsg {
			return coreConnectMsg{outcome: checkConnectReceipt(ctx, c, query, target)}
		})
		w.job = p.job
		return cmd
	}
	// A blank draft has no subscription to recover its transport. Let the
	// main work queue own the replacement until Update or shutdown takes it.
	if m.work != nil || m.resume != nil {
		p.note = "请等待当前 Core 请求完成后再核实"
		return nil
	}
	job := &connectJob{kind: kind}
	p.job, w.job = job, job
	work := &coreWork{kind: coreCheckConnect}
	cmd := m.begin(work, func(ctx context.Context) coreWorkResult {
		ctx, stop := context.WithTimeout(ctx, connectTimeout)
		defer stop()
		next, _, err := redialCore(ctx, c, dial)
		msg := &coreConnectMsg{job: job}
		if err != nil {
			msg.outcome = connectOutcome{unknown: true, problem: "无法连接原 Core，保持锁定"}
		} else {
			msg.outcome = checkConnectReceipt(ctx, next, query, target)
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
		if p.manage && len(p.items) == 0 {
			p.manage = false
			p.note = "暂无连接，请选择产品新建"
		}
		if p.shortcut != "" {
			i := slices.IndexFunc(connectProducts, func(v connectProduct) bool { return v.id == p.shortcut })
			if i >= 0 {
				p.focus = i
				p.newForm(connectProducts[i])
			}
		}
	case "读取连接":
		f, problem := savedConnectForm(msg.view, p.items)
		if problem != "" {
			p.note = problem
			return nil
		}
		p.form = f
		p.page, p.previous, p.focus = "form", p.focus, 0
	case "查询":
		p.applyObservation(msg.inspection)
	case "保存并核对目录", "核实原写入回执":
		m.finishConnect(msg.outcome)
	}
	return nil
}

func (m *coreModel) finishConnect(out connectOutcome) {
	p := m.connect.panel
	p.armed = false
	p.note = out.problem
	if out.unknown {
		p.page = "receipt"
		if out.method == localipc.CredentialSet && out.revision != "" {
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
			p.note = "原写入已核实，请重新打开选用"
		}
		return
	}
	if out.problem != "" {
		if p.repair && out.method == localipc.CredentialSet && out.revision == "" {
			out.revision = p.plan.apply.ExpectedRevision
		}
		switch {
		case out.revision != "" && out.method == localipc.CredentialSet:
			p.page, p.repair, p.focus = "form", true, 0
			p.plan = connectPlan{target: p.plan.target, apply: localipc.ConfigApplyParams{ExpectedRevision: out.revision}}
			p.note = "配置已保存，仅补密钥 · " + out.problem
		case out.revision != "":
			p.page = "stop"
			p.note = "未选用，请核对保存结果 · " + out.problem
		default:
			p.page = "form"
		}
		return
	}
	target := p.plan.target
	_, err := m.stageModel(target.ref, target.driver, nil)
	if err != nil {
		p.page, p.note = "stop", "无法选用，请核对模型引用"
		return
	}
	m.closeConnect()
	m.continuity = nil
	m.notice = "已核对连接并选用于下一轮，尚未发送"
	m.reconcileHandoff()
}
