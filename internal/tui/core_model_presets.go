package tui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func modelPathKey(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(path)))
}

// A registered checkout can have zero turns. Ask the same workspace index
// as the session directory, including checkouts before their first turn.
func (l uiLanguage) modelProject(ctx context.Context, c *coreclient.Client, workspace string) coreModelData {
	problem := l.text("未能核实项目与工作树，未变更选择", "Project or worktree unverified. Selection unchanged.")
	if c.Negotiated().Mode == localipc.ModePersistent {
		q := localipc.ListWorkspacesParams{Limit: localipc.WorkspaceIndexLimit}
		for {
			page, err := c.ListWorkspaces(ctx, q)
			if err != nil {
				return coreModelData{problem: problem}
			}
			for _, row := range page.Workspaces {
				if !sameStarsPath(row.Workspace, workspace) {
					continue
				}
				if row.WorktreeState == "cleaned" || !sessionPathOK(row.ProjectRoot) || row.WorktreeID == "" && !sameStarsPath(row.ProjectRoot, workspace) {
					return coreModelData{problem: problem}
				}
				return coreModelData{project: row.ProjectRoot}
			}
			if page.Partial {
				return coreModelData{problem: problem}
			}
			if !page.Truncated {
				break
			}
			if page.NextAfterKey <= q.AfterKey {
				return coreModelData{problem: problem}
			}
			q.AfterKey = page.NextAfterKey
		}
	}
	return coreModelData{project: workspace}
}

func modelStarOrigin(scope driver.Scope, project, workspace string) string {
	switch scope {
	case driver.ProjectScope:
		return modelPathKey(project)
	case driver.WorkspaceScope:
		return modelPathKey(workspace)
	}
	return ""
}

func (p coreModelPreset) details(l uiLanguage) []string {
	lines := []string{l.text("组合 · ", "Preset · ") + p.Name}
	if p.Main != nil {
		lines = append(lines, l.text("主模型 · ", "Main · ")+p.Main.Driver+" · "+p.Main.Model)
	} else {
		lines = append(lines, l.text("主模型 · 继承", "Main · Inherit"))
	}
	if p.Effort != "" {
		lines = append(lines, l.text("强度 · ", "Effort · ")+p.Effort)
	}
	if p.Child != nil {
		lines = append(lines, l.text("子任务 · ", "Subtasks · ")+p.Child.Driver+" · "+p.Child.Model)
	}
	if p.Star != nil {
		lines = append(lines, l.text("恒星 · ", "Star · ")+l.text(starScope(p.Star.Scope), string(p.Star.Scope))+" · "+p.Star.ProfileID, p.Star.Revision)
	}
	if p.Role != "" {
		lines = append(lines, l.text("职责 · ", "Role · ")+p.Role)
	}
	return lines
}

func (m *coreModel) captureModelPreset(name, project string) (coreModelPreset, string) {
	s := m.selections[m.draftKey]
	if problem := m.modelSelectionProblem(s); problem != "" {
		return coreModelPreset{}, problem
	}
	item := coreModelPreset{Name: name}
	if s.model != nil {
		item.Main = new(s.model.reference(m.currentDriver()))
	}
	if s.effort != nil {
		item.Effort = s.effort.level
	}
	if s.child != nil {
		item.Child = new(*s.child)
	}
	if s.role != nil {
		item.Role = *s.role
	}
	if s.profile != nil {
		if !s.profile.current(m) {
			return item, m.ui().text("恒星已失效，请重选", "Star expired. Reselect.")
		}
		item.Star = new(s.profile.ref)
		item.Origin = modelStarOrigin(s.profile.ref.Scope, project, m.cfg.Workspace)
	}
	if item.Main == nil && item.Child == nil && item.Role == "" && item.Star == nil {
		return item, m.ui().text("请先选择模型、职责或恒星。临时提示和模式不存入组合", "Choose a model, role or Star. Presets exclude temporary prompts and mode.")
	}
	return item, ""
}

// Resolve the complete preset before changing any part of the composer.
// ProfileGet without a physical scope detects both shadowing and replacement.
func (l uiLanguage) readModelPreset(ctx context.Context, c *coreclient.Client, scope coreModelScope, project string, item coreModelPreset) coreModelData {
	if !item.valid() || !c.Negotiated().Allows("start_turn") || !c.Negotiated().Allows(localipc.ConfigCatalog) {
		return coreModelData{problem: l.text("组合无效或权限不足，原稿未变", "Invalid preset or permissions. Draft unchanged.")}
	}
	var profile *starTurnProfile
	if ref := item.Star; ref != nil {
		if scope.draft != "" || modelStarOrigin(ref.Scope, project, scope.workspace) != item.Origin ||
			!c.Negotiated().Allows(localipc.ProfileGet) || !c.Negotiated().Allows(localipc.ProfilePreflight) {
			return coreModelData{problem: l.text("请在原范围的新对话中选用恒星", "Choose this Star in a new chat in its original scope.")}
		}
		d, err := c.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: scope.workspace, ProfileID: ref.ProfileID})
		if err != nil || starDetailRef(d) != *ref {
			return coreModelData{problem: l.text("恒星版本、来源或权限已变化，原稿未变", "Star revision, source or permissions changed. Draft unchanged.")}
		}
		check, note := preflightStarProfile(ctx, c, scope.workspace, d, false, scope.language)
		if note != "" || !allowedStar(d, check) {
			return coreModelData{problem: l.text("恒星未通过预检，原稿未变", "Star preflight failed. Draft unchanged.")}
		}
		profile = &starTurnProfile{client: c, workspace: scope.workspace, gen: scope.turn.gen, ref: *ref,
			selection: *check.Selection, automatic: d.Profile.Binding.Slot == agentprofile.DefaultSlot}
	}
	if item.Role != "" && item.Role != driver.RoleGeneral && item.Role != driver.RoleExplore {
		if !c.Negotiated().Allows(localipc.ConfigGet) {
			return coreModelData{problem: l.text("无法核对自定义职责，原稿未变", "Cannot verify custom role. Draft unchanged.")}
		}
		v, err := c.ConfigGet(ctx, localipc.ConfigGetParams{Roles: true})
		if err != nil || v.Config.State != "editable" || !slices.Contains(v.Config.Roles, item.Role) ||
			v.Config.RuntimeRevision != nil && *v.Config.RuntimeRevision != v.Config.SavedRevision {
			return coreModelData{problem: l.text("自定义职责不可用，原稿未变", "Custom role unavailable. Draft unchanged.")}
		}
	}
	data := l.readTurnModels(ctx, c)
	data.profile, data.project = profile, project
	return data
}

func (m *coreModel) checkedPreset(item coreModelPreset, d coreModelData) (coreTurnSelection, string) {
	before := m.selections[m.draftKey]
	next := coreTurnSelection{systemPrompt: before.systemPrompt, mode: before.mode, profile: d.profile}
	if item.Main != nil {
		next.model = item.Main.target()
	}
	if item.Effort != "" {
		next.effort = &coreTurnEffort{*item.Main, item.Effort}
	}
	if item.Child != nil {
		next.child = new(*item.Child)
	}
	if item.Role != "" {
		next.role = new(item.Role)
	}
	if p := next.profile; p != nil {
		if !p.current(m) || m.needsPersistentDriver(p.selection.Driver) || next.mode != nil && string(*next.mode) != p.selection.RequestedMode {
			return next, m.ui().text("恒星与当前对话、模式或权限不符", "Star incompatible with this session, mode or permissions.")
		}
		next.mode = nil
	}
	return next, m.checkTurnModels(next, d.catalog)
}

func (m *coreModel) prefillModelDefault() tea.Cmd {
	l := m.ui()
	if !m.blankStarDraft() || m.models.blanks[m.cfg.Workspace] || m.phase != coreReady {
		return nil
	}
	if m.models.blanks == nil {
		m.models.blanks = make(map[string]bool)
	}
	workspace := m.cfg.Workspace
	m.models.blanks[workspace] = true
	if m.input.Value() != "" || m.selections[""] != (coreTurnSelection{}) || m.initialModelError != "" ||
		!m.readyToWrite() || m.hasPanel() || m.agentStartBlocked() || m.starStartPending() || m.client.Disconnected() ||
		!m.client.Negotiated().Allows(localipc.ConfigCatalog) || !m.client.Negotiated().Allows("start_turn") {
		return nil
	}
	prefs, problem := m.modelPreferences()
	if problem != "" {
		m.selectionNotice(problem)
		return nil
	}
	if len(prefs.Defaults) == 0 {
		return nil
	}
	scope := m.modelScope()
	return m.readModelOptions(l.text("核对项目默认", "Checking project default"), func(ctx context.Context, c *coreclient.Client) coreModelData {
		d := l.modelProject(ctx, c, workspace)
		if d.problem != "" {
			return d
		}
		name := prefs.Defaults[modelPathKey(d.project)]
		for _, item := range prefs.Presets {
			if item.Name == name {
				return l.readModelPreset(ctx, c, scope, d.project, item)
			}
		}
		return d
	}, func(d coreModelData) tea.Cmd {
		if !m.blankStarDraft() || !m.readyToWrite() || m.agentStartBlocked() || m.starStartPending() {
			return nil
		}
		name := prefs.Defaults[modelPathKey(d.project)]
		if name == "" {
			return nil
		}
		current, problem := m.modelPreferences()
		if problem != "" || current.revision != prefs.revision {
			m.notice = l.text(modelPreferenceChanged, "Local preferences changed. Reopen to verify.")
			return nil
		}
		for _, item := range prefs.Presets {
			if item.Name != name {
				continue
			}
			next, reason := m.checkedPreset(item, d)
			if reason != "" {
				m.notice = l.text("项目默认未套用 · ", "Project default skipped · ") + reason
				return nil
			}
			m.saveSelection("", next)
			m.notice = l.text("已预填项目默认 · ", "Project default staged · ") + name + l.text(" · 未发送", " · Not sent")
			break
		}
		return nil
	})
}

func (m *coreModel) openModelPresets() tea.Cmd {
	l := m.ui()
	o := m.modelPicker.options
	if !m.client.Negotiated().Allows(localipc.ConfigCatalog) {
		o.note = l.text("组合需要模型目录权限", "Presets require model catalog permission.")
		return nil
	}
	prefs, problem := m.modelPreferences()
	if problem != "" {
		o.note = problem
		return nil
	}
	workspace := m.cfg.Workspace
	return m.readModelOptions(l.text("核对项目和工作树", "Checking project and worktree"), func(ctx context.Context, c *coreclient.Client) coreModelData {
		return l.modelProject(ctx, c, workspace)
	}, func(d coreModelData) tea.Cmd {
		project := d.project
		key := modelPathKey(project)
		o.show("presets", l.text("常用组合 · ", "Presets · ")+starText(project))
		o.add(l.text("用本轮选择新建", "Create from turn choices"), func() tea.Cmd { return m.editModelPreset(prefs, project, -1, false) })
		if name := prefs.Defaults[key]; name != "" {
			o.add(l.text("清除项目默认 · ", "Clear project default · ")+name, func() tea.Cmd {
				next := prefs
				next.Defaults = maps.Clone(prefs.Defaults)
				delete(next.Defaults, key)
				m.reviewModelPreferences([]string{l.text("清除 ", "Clear default for ") + project + l.text(" 的默认组合 ", " · Preset ") + name, l.text("已套用的草稿保持不变", "Existing drafts stay unchanged.")}, func() tea.Cmd { return m.saveModelPreferences(next) })
				return nil
			})
		}
		for i, item := range prefs.Presets {
			label := item.Name
			if prefs.Defaults[key] == label {
				label = l.text("[项目默认] ", "[Project default] ") + label
			}
			o.add(label, func() tea.Cmd {
				m.modelPresetActions(prefs, project, i)
				return nil
			})
		}
		return nil
	})
}

func (m *coreModel) verifyModelPreset(item coreModelPreset, project string, blank bool, done func(coreTurnSelection) tea.Cmd) tea.Cmd {
	l := m.ui()
	o := m.modelPicker.options
	scope := m.modelScope()
	if blank {
		scope.draft = ""
	}
	return m.readModelOptions(l.text("核对完整组合", "Checking complete preset"), func(ctx context.Context, c *coreclient.Client) coreModelData {
		if d := l.modelProject(ctx, c, scope.workspace); d.problem != "" || !sameStarsPath(d.project, project) {
			return coreModelData{problem: l.text("工作树所属项目已变化，请重选", "Worktree project changed. Select again.")}
		}
		return l.readModelPreset(ctx, c, scope, project, item)
	}, func(d coreModelData) tea.Cmd {
		target := m
		if blank {
			// The saved combination must be usable from a new conversation,
			// independent of the current tree's template or pending handoff.
			target = &coreModel{cfg: m.cfg, client: m.client, gen: m.gen}
		}
		next, problem := target.checkedPreset(item, d)
		if problem != "" {
			o.note = problem + l.text(" · 原稿未变", " · Draft unchanged")
			return nil
		}
		return done(next)
	})
}

func (m *coreModel) reviewStoredPreset(prefs coreModelPreferences, item coreModelPreset, project string, lines []string) {
	m.reviewModelPreferences(lines, func() tea.Cmd {
		return m.verifyModelPreset(item, project, true, func(coreTurnSelection) tea.Cmd { return m.saveModelPreferences(prefs) })
	})
}

func (m *coreModel) editModelPreset(prefs coreModelPreferences, project string, index int, copySaved bool) tea.Cmd {
	o := m.modelPicker.options
	var name string
	if index >= 0 && !copySaved {
		name = prefs.Presets[index].Name
	}
	o.editText("name", m.ui().text("组合名称 · 1–64 字，勿填凭据", "Preset name · 1–64 characters. No credentials."), name, func(value string) tea.Cmd {
		var item coreModelPreset
		if copySaved {
			item = prefs.Presets[index]
			item.Name = value
		} else {
			var problem string
			item, problem = m.captureModelPreset(value, project)
			if problem != "" {
				o.note = problem
				return nil
			}
		}
		next := prefs
		next.Presets = slices.Clone(prefs.Presets)
		if index < 0 || copySaved {
			next.Presets = append(next.Presets, item)
		} else {
			next.Presets[index] = item
			next.Defaults = maps.Clone(prefs.Defaults)
			for key, id := range next.Defaults {
				if id == name {
					next.Defaults[key] = value
				}
			}
		}
		if !next.valid() {
			o.note = m.ui().text("名称重复或选择无效，请核对", "Duplicate name or invalid selection. Check again.")
			return nil
		}
		lines := item.details(m.ui())
		if index >= 0 && !copySaved {
			lines = append(lines, m.ui().text("替换组合 ", "Replace preset ")+name+m.ui().text(" 并更新关联项目默认", " and update linked project defaults"))
		}
		m.reviewStoredPreset(next, item, project, lines)
		return nil
	})
	return nil
}

func (m *coreModel) modelPresetActions(prefs coreModelPreferences, project string, index int) {
	o := m.modelPicker.options
	item := prefs.Presets[index]
	o.show("preset", item.Name)
	o.add(m.ui().text("核对并套用到本轮", "Review and apply to this turn"), func() tea.Cmd {
		o.ask(append(item.details(m.ui()), m.ui().text("替换本轮模型和角色，保留正文和临时提示。不会发送或确认交接。", "Replace the turn’s model and role. Keep the message and temporary prompt. No send or handoff confirmation.")), func() tea.Cmd {
			return m.verifyModelPreset(item, project, false, func(next coreTurnSelection) tea.Cmd {
				current, problem := m.modelPreferences()
				if problem != "" || current.revision != prefs.revision {
					o.note = m.ui().text(modelPreferenceChanged, "Local preferences changed. Reopen to verify.")
					return nil
				}
				return m.stageModelOptions(next, m.ui().text("已套用 ", "Applied ")+item.Name)
			})
		})
		return nil
	})
	o.add(m.ui().text("设为项目默认", "Set as project default"), func() tea.Cmd {
		if item.Star != nil && item.Origin != modelStarOrigin(item.Star.Scope, project, m.cfg.Workspace) {
			o.note = m.ui().text("恒星来自其他项目或工作区", "Star belongs to a different project or workspace.")
			return nil
		}
		next := prefs
		next.Defaults = maps.Clone(prefs.Defaults)
		if next.Defaults == nil {
			next.Defaults = make(map[string]string)
		}
		next.Defaults[modelPathKey(project)] = item.Name
		m.reviewStoredPreset(next, item, project, append(item.details(m.ui()), m.ui().text("项目 · ", "Project · ")+project, m.ui().text("只预填本项目及其工作树的新空白对话，失效时保留原稿。", "Prefill only new blank chats in this project and its worktrees. Invalid defaults leave drafts unchanged.")))
		return nil
	})
	o.add(m.ui().text("复制组合", "Copy preset"), func() tea.Cmd { return m.editModelPreset(prefs, project, index, true) })
	o.add(m.ui().text("用本轮选择替换并编辑名称", "Replace with turn choices and edit name"), func() tea.Cmd { return m.editModelPreset(prefs, project, index, false) })
	o.add(m.ui().text("删除组合及其所有项目默认关联", "Delete preset and all project default links"), func() tea.Cmd {
		next := prefs
		next.Presets = slices.Delete(slices.Clone(prefs.Presets), index, index+1)
		next.Defaults = maps.Clone(prefs.Defaults)
		maps.DeleteFunc(next.Defaults, func(_ string, value string) bool { return value == item.Name })
		m.reviewModelPreferences([]string{m.ui().text("删除 ", "Delete ") + item.Name + m.ui().text(" 以及所有项目默认关联。已套用的草稿保持不变。", " and all project default links. Existing drafts stay unchanged.")}, func() tea.Cmd { return m.saveModelPreferences(next) })
		return nil
	})
}
