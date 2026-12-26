package tui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Keep the target and original query independent of navigation. A stale
// completion may add evidence but cannot release the lock or change focus.
type starProfileWrite struct {
	method, workspace, instance string
	hostWorkspace               string
	target                      driver.ProfileRef
	selection                   coreTurnSelection
	input                       string
	job                         *starProfileJob
	receipt                     coreclient.ProfileReceipt
	unsent                      error
	draft                       *starProfileForm
}

func (m *coreModel) submitStarProfile(p *starProfilePanel, method string) tea.Cmd {
	if m.starProfiles.pending != nil || p.job != nil || !p.current(m) {
		return nil
	}
	c, ws := p.client, p.workspace
	target := starDetailRef(p.detail)
	save := p.form.saveParams(ws)
	switch method {
	case "start_turn":
		target = *p.start.ProfileRef
	case localipc.ProfileSave:
		target = driver.ProfileRef{Scope: save.Scope, ProfileID: save.ProfileID, Revision: save.ExpectedRevision}
	}
	if method != "start_turn" {
		if !p.canManage(m, method) {
			p.note = "需要持久 Core 与角色管理权限"
			return nil
		}
		if m.stars.chains.locksProfile(ws, target) {
			p.armed, p.note = false, "角色待核实 · 星链按 B 查原请求"
			return nil
		}
	}
	w := &starProfileWrite{method: method, workspace: ws, hostWorkspace: p.hostWorkspace, instance: c.Negotiated().InstanceID, target: target,
		selection: p.selection, input: p.start.Input}
	if method == localipc.ProfileSave {
		w.draft = &starProfileForm{scope: save.Scope, base: save.ExpectedRevision, baseState: p.form.baseState,
			copyFrom: p.form.copyFrom, profile: save.Profile, back: "list"}
	}
	m.starProfiles.pending = w
	p.armed = false
	start, original := p.start, p.detail.Profile
	change := localipc.ProfileArchiveParams{Workspace: ws, Scope: target.Scope, ProfileID: target.ProfileID, ExpectedRevision: target.Revision}
	ctx, stop := context.WithTimeout(m.ctx, 90*time.Second)
	job := &starProfileJob{"提交并等待原回执", stop}
	p.job, w.job = job, job
	return func() tea.Msg {
		defer stop()
		msg := starProfileMsg{job: job}
		switch method {
		case "start_turn":
			msg.receipt, msg.err = c.StartProfileOnce(ctx, start)
		case localipc.ProfileSave:
			msg.receipt, msg.err = c.ProfileSaveOnce(ctx, save)
		case localipc.ProfileArchive:
			msg.receipt, msg.err = c.ProfileArchiveOnce(ctx, change, original)
		case localipc.ProfileDelete:
			msg.receipt, msg.err = c.ProfileDeleteOnce(ctx, localipc.ProfileDeleteParams(change))
		}
		return msg
	}
}

func (m *coreModel) verifyStarProfile(p *starProfilePanel) tea.Cmd {
	w := m.starProfiles.pending
	if w == nil || w.job != nil || !p.current(m) {
		return nil
	}
	if w.workspace != p.workspace {
		p.note = "请返回原项目核实，当前请求仍锁定"
		return nil
	}
	if w.unsent != nil {
		// Local validation failed before Send. There is no Core request to query.
		return m.settleStarProfile(p, w, starProfileMsg{err: w.unsent})
	}
	c, dial, receipt := p.client, m.cfg.Redial, w.receipt
	q := receipt.Query()
	if q.OriginInstance != w.instance || q.Method != w.method || q.RequestID == "" || !c.Negotiated().Allows(q.Method) ||
		!c.Negotiated().Allows(localipc.GetCommandReceipt) || !c.Negotiated().Supports(localipc.GroupProfiles) {
		p.note = "当前授权无法核实原回执，保持锁定"
		return nil
	}
	cmd := p.read(m.ctx, "核实原回执", func(ctx context.Context) (msg starProfileMsg) {
		if c.Disconnected() && dial != nil {
			next, _, err := redialCore(ctx, c, dial)
			if err != nil {
				msg.err = localipc.Error{Code: localipc.CodeRunUnresolved}
				return
			}
			defer next.Close()
			c = next
		}
		msg.receipt, msg.err = c.CheckProfileReceipt(ctx, receipt)
		return
	})
	w.job = p.job
	return cmd
}

func (m *coreModel) finishStarProfileWrite(msg starProfileMsg, current bool) tea.Cmd {
	p, w := m.starProfiles.panel, m.starProfiles.pending
	w.job = nil
	if w.receipt.Query().RequestID == "" {
		w.receipt = msg.receipt
	}
	if !current {
		if w.receipt.Query().RequestID == "" {
			w.unsent = msg.err
		}
		return nil
	}
	p.job = nil
	if coreErrorCode(msg.err) == localipc.CodeRunUnresolved {
		p.page, p.scroll, p.note = "receipt", 0, "结果未知，保持锁定。只核实原请求，不会重发"
		m.motion.result(false)
		return nil
	}
	return m.settleStarProfile(p, w, msg)
}

func (m *coreModel) settleStarProfile(p *starProfilePanel, w *starProfileWrite, msg starProfileMsg) tea.Cmd {
	m.starProfiles.pending = nil
	m.motion.result(msg.err == nil)
	if w.method == "start_turn" {
		if msg.err != nil {
			if coreErrorCode(msg.err) == "profile_conflict" || coreErrorCode(msg.err) == "binding_mismatch" {
				w.selection.profile.stale = true
			}
			p.page, p.note = "stop", starProfileError(msg.err)+" · 草稿已保留"
			if m.blankStarDraft() && m.selections[""] == w.selection {
				m.selectionNotice(p.note)
			}
			return nil
		}
		started := msg.receipt.Started
		if p.picker && w.selection.profile.gen == m.gen && m.blankStarDraft() && m.readyToWrite() &&
			w.workspace == m.cfg.Workspace && m.selections[""] == w.selection && m.input.Value() == w.input {
			m.input.Reset()
			m.consumeSelection(&coreWork{selection: w.selection})
			m.closeStarProfiles()
			m.closePanel()
			m.acceptStart(started, "", 0)
			m.selectionNotice("已核实原首轮，正在读取会话")
			return m.advance()
		}
		// Checking from another view must not move that view, its input or
		// its model selection into the accepted conversation.
		if m.selections[""] == w.selection {
			m.consumeSelection(&coreWork{selection: w.selection})
			if m.drafts[""] == w.input {
				delete(m.drafts, "")
			}
			if m.blankStarDraft() && m.input.Value() == w.input && w.selection.profile.gen == m.gen {
				m.input.Reset()
			}
		}
		p.page, p.note = "stop", "已核实首轮 · 会话 "+started.TreeID+" · 轮次 "+started.RunID+"，请从会话列表打开"
		return nil
	}
	if msg.err != nil {
		p.note = starProfileError(msg.err)
		if w.draft != nil && p.canManage(m, localipc.ProfileSave) {
			if p.form.profile.SchemaVersion == 0 {
				p.form = *w.draft
			}
			p.page = "form"
			p.form.conflict = coreErrorCode(msg.err) == "profile_conflict"
			if p.form.conflict {
				p.note += " · R 对照当前文件，草稿保留"
			}
		} else {
			p.page = "stop"
		}
		return nil
	}
	r := msg.receipt.Written
	p.page, p.scroll = "saved", 0
	p.note = "已核实 " + w.method + " · " + starScope(r.Scope) + " / " + starText(r.ProfileID) + " · " + r.Revision
	if s := m.selections[""].profile; s != nil && s.ref.ProfileID == r.ProfileID {
		s.stale = true
		p.note += " · 首轮角色需重新核对"
	}
	p.form = starProfileForm{}
	if p.graph != nil {
		m.starProfiles.panel = nil
		return p.graph.bind(m, p.graphRole, &driver.ProfileRef{Scope: r.Scope, ProfileID: r.ProfileID, Revision: r.Revision})
	}
	return nil
}

func (p *starProfilePanel) reviewChange(method string) {
	p.action, p.page, p.armed, p.scroll, p.note = method, "review", false, 0, ""
}

func (p *starProfilePanel) editExisting(copyAsNew bool) {
	d := p.detail
	f := starProfileForm{scope: d.Scope, base: d.Revision, baseState: d.Profile.State, profile: cloneStarProfile(d.Profile)}
	if copyAsNew {
		f.base = localipc.ProfileAbsent
		f.copyFrom = d.Profile.ProfileID
		id := []rune(d.Profile.ProfileID)
		f.profile.ProfileID = string(id[:min(len(id), 61)]) + " 副本"
		f.profile.DisplayName += " 副本"
		f.profile.WorkflowPreset = ""
	}
	p.openForm(f)
}

func cloneStarProfile(v agentprofile.ProfileV1) agentprofile.ProfileV1 {
	v.PermissionCeiling = slices.Clone(v.PermissionCeiling)
	v.InputModalities = slices.Clone(v.InputModalities)
	v.OutputModalities = slices.Clone(v.OutputModalities)
	v.Fallbacks = slices.Clone(v.Fallbacks)
	return v
}
