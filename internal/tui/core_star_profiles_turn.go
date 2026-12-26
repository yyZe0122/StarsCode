package tui

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Store the reviewed choice, never a template body or an inferred model.
type starTurnProfile struct {
	client    *coreclient.Client
	workspace string
	gen       uint64
	ref       driver.ProfileRef
	automatic bool
	selection localipc.HandoffSelection
	stale     bool
}

func (m *coreModel) blankStarDraft() bool {
	return m.draftKey == "" && m.root.TreeID == "" && m.target.TreeID == "" && !m.target.Continue
}

func (m *coreModel) starStartPending() bool {
	w := m.starProfiles.pending
	return w != nil && w.method == "start_turn"
}

func (s *starTurnProfile) current(m *coreModel) bool {
	return !s.stale && s.client == m.client && s.workspace == m.cfg.Workspace && s.gen == m.gen &&
		m.blankStarDraft() && m.client.Negotiated().Allows(localipc.ProfilePreflight) && m.client.Negotiated().Allows("start_turn")
}

func (s *starTurnProfile) label(m *coreModel) string {
	if !s.current(m) {
		return m.ui().text("恒星待重选 · Ctrl+L → F3", "Reselect Star · Ctrl+L → F3")
	}
	return m.ui().text("恒星 ", "Star ") + m.ui().text(starScope(s.ref.Scope), string(s.ref.Scope)) + " / " + starText(s.ref.ProfileID) + " · " + s.selection.Mode
}

func allowedStar(d localipc.ProfileGetResult, v localipc.ProfilePreflightResult) bool {
	p, s := d.Profile, v.Selection
	return p.Kind == agentprofile.Star && p.State == agentprofile.Active && p.Worktree == agentprofile.Inherit &&
		p.CheckModalities() == nil && starProfileReadable(p) && starDetailRef(d) == v.Ref && v.Ref.Valid() &&
		v.PermissionCeiling == p.Permissions() && v.State == "allowed" && s != nil &&
		s.Role == p.Role && s.RequestedMode == string(p.Mode) && driver.Permission(s.Permission)&^v.PermissionCeiling == 0 &&
		(p.Binding.Slot == agentprofile.DefaultSlot || slices.ContainsFunc(p.Bindings(), func(b agentprofile.Binding) bool {
			return b.Driver == s.Driver && b.Model == s.Model
		}))
}

func (m *coreModel) chooseStarProfile(p *starProfilePanel) {
	if !p.picker || !p.current(m) || !m.blankStarDraft() || !m.readyToWrite() || m.starProfiles.pending != nil ||
		!allowedStar(p.detail, p.check) || m.needsPersistentDriver(p.check.Selection.Driver) || !m.client.Negotiated().Allows("start_turn") {
		p.note = m.ui().text("仅可选用预检允许、继承目录、支持文本的生效恒星", "Choose an active, approved text Star that inherits the workspace.")
		return
	}
	s := &starTurnProfile{client: p.client, workspace: p.workspace, gen: p.gen, ref: p.check.Ref,
		selection: *p.check.Selection, automatic: p.detail.Profile.Binding.Slot == agentprofile.DefaultSlot}
	m.closeStarProfiles()
	m.closePanel()
	m.saveSelection("", coreTurnSelection{profile: s})
	m.initialModelError = ""
	m.selectionNotice(m.ui().text("已选恒星 · Ctrl+L → F3 重选或清除，仅首轮发送引用", "Star selected for the first turn only · Ctrl+L → F3 to reselect or clear"))
}

func (m *coreModel) clearStarProfile() {
	if !m.blankStarDraft() || m.starStartPending() {
		return
	}
	next := m.selections[""]
	next.profile = nil
	m.saveSelection("", next)
	m.closeStarProfiles()
	m.closePanel()
	m.selectionNotice(m.ui().text("已清除恒星，保留对话草稿", "Star cleared. Draft retained."))
}

func (m *coreModel) startStarTurn(params localipc.StartTurnParams, selection coreTurnSelection) tea.Cmd {
	s := selection.profile
	if m.starProfiles.pending != nil {
		return m.openStarPicker()
	}
	if !s.current(m) || params.SessionID != nil || !m.readyToWrite() {
		m.selectionNotice(m.ui().text("恒星选择已过期 · Ctrl+L → F3 重新核对或清除", "Star expired · Ctrl+L → F3 to recheck or clear"))
		return nil
	}
	p := m.newProfilePanel(true)
	params.ProfileRef = new(s.ref)
	p.page, p.start, p.selection = "start", params, selection
	c, ws, ref := p.client, p.workspace, s.ref
	return p.read(m.ctx, m.ui().text("发送前复核恒星", "Checking Star before sending"), func(ctx context.Context) (msg starProfileMsg) {
		msg.detail, msg.err = c.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: ws, ProfileID: ref.ProfileID})
		if msg.err == nil {
			if starDetailRef(msg.detail) != ref {
				msg.err = localipc.Error{Code: "profile_conflict"}
			} else {
				msg.check, msg.checkNote = preflightStarProfile(ctx, c, ws, msg.detail, false, params.PromptLanguage)
			}
		}
		return
	})
}

func (m *coreModel) finishStarPreflight(p *starProfilePanel, msg starProfileMsg) tea.Cmd {
	s := p.selection.profile
	if !s.current(m) || !m.readyToWrite() || m.selections[""] != p.selection || m.input.Value() != p.start.Input ||
		m.starProfiles.pending != nil || msg.err != nil || !allowedStar(msg.detail, msg.check) || s.ref != msg.check.Ref ||
		m.needsPersistentDriver(msg.check.Selection.Driver) || !s.matches(*msg.check.Selection) {
		s.stale = true
		p.page, p.note = "stop", m.ui().text("草稿、角色、模型或权限已变更，请重选恒星。未发送", "Draft, profile, model or permissions changed. Reselect Star. Nothing sent.")
		if msg.err != nil {
			p.note = starProfileError(msg.err) + m.ui().text(" · 未发送，请重选恒星", " · Nothing sent. Reselect Star.")
		}
		if msg.checkNote != "" {
			p.note = msg.checkNote + m.ui().text(" · 未发送，请重选恒星", " · Nothing sent. Reselect Star.")
		}
		m.selectionNotice(p.note)
		return nil
	}
	return m.submitStarProfile(p, "start_turn")
}

func (s *starTurnProfile) matches(next localipc.HandoffSelection) bool {
	prev := s.selection
	if s.automatic {
		// Automatic preflight only names an example model. Still require the
		// same reviewed role, modes, permission limit and tool restrictions.
		prev.Model, prev.Driver, prev.Provider = next.Model, next.Driver, next.Provider
	}
	return prev == next
}
