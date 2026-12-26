package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Each edit replaces one field. A start receipt consumes only the edits it sent,
// even if the user picked the same value again while that receipt was pending.
type coreTurnSelection struct {
	profile      *starTurnProfile
	model        *coreModelTarget
	mode         *driver.Mode
	role         *string
	effort       *coreTurnEffort
	systemPrompt *string
	child        *coreModelRef
}

type coreTurnEffort struct {
	target coreModelRef
	level  string
}

type coreModelTarget struct {
	ref, driverID  string
	explicitDriver bool
	catalog        bool
}

func (s coreTurnSelection) needsHandoff(source localipc.HandoffSelection) bool {
	if s.model == nil || source.Driver == "" {
		return false
	}
	driverID := s.model.targetDriver(source.Driver)
	provider, _, _ := driver.SplitModelRef(s.model.ref)
	return source.Driver != driverID || source.Model != s.model.ref &&
		(driverID != driver.NativeID || provider != source.Provider || s.model.explicitDriver)
}

func (t coreModelTarget) targetDriver(current string) string {
	if t.driverID == "" {
		return current
	}
	return t.driverID
}

func (m *coreModel) saveSelection(treeID string, s coreTurnSelection) {
	if s == (coreTurnSelection{}) {
		delete(m.selections, treeID)
	} else {
		m.selections[treeID] = s
	}
}

func (m *coreModel) moveBlankSelection(treeID string) {
	delete(m.models.blanks, m.cfg.Workspace)
	if _, exists := m.selections[treeID]; !exists {
		next := m.selections[""]
		next.profile = nil // Only Core can resolve a continuation's frozen template.
		m.saveSelection(treeID, next)
	}
	delete(m.selections, "")
}

func (m *coreModel) consumeSelection(w *coreWork) {
	selection := m.selections[w.draftKey]
	if selection.profile == w.selection.profile {
		selection.profile = nil
	}
	if selection.model == w.selection.model {
		selection.model = nil
	}
	if selection.mode == w.selection.mode {
		selection.mode = nil
	}
	if selection.role == w.selection.role {
		selection.role = nil
	}
	if selection.effort == w.selection.effort {
		selection.effort = nil
	}
	if selection.systemPrompt == w.selection.systemPrompt {
		selection.systemPrompt = nil
	}
	if selection.child == w.selection.child {
		selection.child = nil
	}
	m.saveSelection(w.draftKey, selection)
}

func (s coreTurnSelection) modelOptions(l uiLanguage) []string {
	var fields []string
	if s.effort != nil {
		fields = append(fields, l.text("强度 ", "Effort ")+s.effort.level)
	}
	if s.systemPrompt != nil {
		fields = append(fields, fmt.Sprintf(l.text("临时提示 %d 字节", "Temporary prompt %d bytes"), len(*s.systemPrompt)))
	}
	if s.child != nil {
		fields = append(fields, l.text("子任务 ", "Subtasks ")+s.child.Model)
	}
	return fields
}

func (s coreTurnSelection) checksCatalog() bool {
	return s.child != nil || s.effort != nil || s.model != nil && s.model.catalog
}

func (m *coreModel) modelSelectionProblem(s coreTurnSelection) string {
	ack := m.client.Negotiated()
	switch {
	case (s.checksCatalog() || s.systemPrompt != nil) && !ack.Allows("start_turn"):
		return m.ui().text("缺少本轮选项权限，请重新连接或清除本轮选择", "Turn options unavailable. Reconnect or clear this turn’s choices.")
	case s.profile != nil && (!m.blankStarDraft() || s.mode != nil || s.role != nil):
		return m.ui().text("恒星只用于首轮，不能同时覆盖职责或模式", "Stars apply only to the first turn. Clear role and mode overrides.")
	case s.profile != nil && (s.checksCatalog() || s.systemPrompt != nil) && !s.profile.current(m):
		return m.ui().text("恒星选择已过期，请用 Ctrl+L → F3 重选或清除", "Star expired. Reselect or clear with Ctrl+L → F3.")
	case s.checksCatalog() && !ack.Allows(localipc.ConfigCatalog):
		return m.ui().text("缺少模型目录权限，请重新连接或清除本轮选择", "Catalog unavailable. Reconnect or clear turn options.")
	case s.effort != nil:
		if m.root.TreeID != "" && (m.root.EffortLocked == nil || *m.root.EffortLocked) {
			return m.ui().text("强度已锁定或未核实，请恢复默认", "Effort locked or unverified. Restore the default.")
		}
		if s.model == nil || s.effort.target != s.model.reference(m.currentDriver()) {
			return m.ui().text("目标模型已变化，请重选强度或恢复默认", "Target changed. Reselect effort or restore the default.")
		}
	}
	if s.systemPrompt != nil && (!utf8.ValidString(*s.systemPrompt) || len(*s.systemPrompt) > localipc.MaxSystemPromptBytes) {
		return m.ui().text("临时提示须为有效 UTF-8，最多 128 KiB", "Use valid UTF-8 for the temporary prompt, up to 128 KiB.")
	}
	if s.child != nil && !s.child.valid() {
		return m.ui().text("子任务模型须为完整引用", "Use a full model reference for subtasks.")
	}
	return ""
}

func (t coreModelTarget) reference(current string) coreModelRef {
	return coreModelRef{Driver: t.targetDriver(current), Model: t.ref}
}

// The composer owns immutable, replace-on-edit fields. Both preparation and
// ordinary starts take the exact same overrides, including an explicit "".
func (m *coreModel) modelTurnParams(input string, s coreTurnSelection) localipc.StartTurnParams {
	p := localipc.StartTurnParams{Workspace: m.cfg.Workspace, Input: input, Role: s.role, SystemPrompt: s.systemPrompt, PromptLanguage: m.promptLanguage()}
	if m.root.TreeID != "" {
		p.SessionID = new(m.root.TreeID)
	}
	if target := s.model; target != nil {
		p.Model = new(target.ref)
		if target.explicitDriver || target.catalog || target.driverID != "" && target.driverID != m.currentDriver() || s.effort != nil {
			p.Driver = new(target.targetDriver(m.currentDriver()))
		}
	}
	if s.mode != nil {
		p.Mode = new(string(*s.mode))
	}
	if s.effort != nil {
		p.Effort = new(s.effort.level)
	}
	if s.child != nil {
		p.SubagentModel = new(s.child.Model)
	}
	return p
}

func (m *coreModel) currentDriver() string {
	if id := m.binding.selection.Driver; id != "" || m.target.TreeID != "" || m.target.Continue {
		return id
	}
	return driver.NativeID
}

func (m *coreModel) stageModel(ref, driverID string, declared []providerconfig.ProviderInstance) (string, error) {
	if m.draftKey == "" && m.starStartPending() {
		return "", fmt.Errorf("%s", m.ui().text("首轮待核实 · Ctrl+L → F3 核实原请求", "First turn unverified · Ctrl+L → F3 to check original request"))
	}
	providerID, _, ok := driver.SplitModelRef(ref)
	if !ok || starUnsafe(ref, false) || modelSensitive(ref) {
		return "", fmt.Errorf(m.ui().text("%w · provider/model 的两段均须为非空 UTF-8 且无首尾空白", "%w · Both parts of provider/model require valid nonempty UTF-8 without leading or trailing spaces."), driver.InvalidSelection)
	}
	explicit := driverID != ""
	if !explicit {
		for _, instance := range declared {
			if instance.ID == providerID {
				driverID = instance.Driver
				break
			}
		}
	}
	var notice string
	if driverID == "" {
		driverID = m.currentDriver()
		notice = m.ui().text("沿用当前 Driver", "Current driver")
		if driverID != "" {
			notice += " · " + driverID
		}
	}
	if m.needsPersistentDriver(driverID) {
		return "", fmt.Errorf(m.ui().text("%s 需要持久 Core", "%s requires persistent Core"), driverID)
	}
	m.setModelSelection(&coreModelTarget{ref: ref, driverID: driverID, explicitDriver: explicit})
	if m.selections[m.draftKey].profile != nil {
		notice = m.ui().text("本次指定模型覆盖恒星主备候选。预检依据模板，实际权限由 Core 核验", "This model overrides Star candidates. Preflight checks the template. Core verifies permissions.")
	}
	if s := m.selections[m.draftKey]; s.effort != nil && s.effort.target != s.model.reference(m.currentDriver()) {
		notice = strings.TrimSpace(notice + m.ui().text(" 目标已变，请在 Ctrl+L → F10 重选强度", " Target changed. Reselect effort in Ctrl+L → F10."))
	}
	return notice, nil
}

func (m *coreModel) setModelSelection(target *coreModelTarget) {
	selection := m.selections[m.draftKey]
	selection.model = target
	if target != nil {
		m.rememberModel(target.reference(m.currentDriver()))
	}
	m.saveSelection(m.draftKey, selection)
	m.initialModelError = ""
}

func (m *coreModel) needsPersistentDriver(driverID string) bool {
	return !m.cfg.Persistent && (driverID == providerconfig.CodexDriver ||
		driverID == providerconfig.ClaudeDriver || driverID == providerconfig.ACPDriver || driverID == providerconfig.AntigravityDriver)
}

func (m *coreModel) modeCommand(args []string) {
	if len(args) == 0 {
		m.input.Reset()
		m.toggleMode()
		return
	}
	mode := driver.Mode(args[0])
	if len(args) != 1 || !mode.Valid() {
		m.selectionNotice(m.ui().text("invalid_selection · 用法 /mode [agent|plan]", "invalid_selection · Use /mode [agent|plan]"))
		return
	}
	m.input.Reset()
	m.stageMode(mode)
}

func (m *coreModel) toggleMode() {
	mode := driver.Agent
	if staged := m.selections[m.draftKey].mode; staged != nil {
		mode = *staged
	}
	if mode == driver.Plan {
		m.stageMode(driver.Agent)
	} else {
		m.stageMode(driver.Plan)
	}
}

func (m *coreModel) stageMode(mode driver.Mode) {
	selection := m.selections[m.draftKey]
	if selection.profile != nil {
		m.selectionNotice(m.ui().text("模式由恒星模板指定 · Ctrl+L → F3 重选或清除", "Mode set by Star · Ctrl+L → F3 to reselect or clear"))
		return
	}
	selection.mode = new(mode)
	m.saveSelection(m.draftKey, selection)
	m.selectionNotice("")
}

func (m *coreModel) selectionNotice(notice string) {
	m.confirm = coreRunView{}
	m.notice = notice
	m.reconcileHandoff()
	m.refresh(false)
}
