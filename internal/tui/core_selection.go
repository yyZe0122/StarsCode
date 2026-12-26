package tui

import (
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Each edit replaces one field. A start receipt consumes only the edits it sent,
// even if the user picked the same value again while that receipt was pending.
type coreTurnSelection struct {
	profile *starTurnProfile
	model   *coreModelTarget
	mode    *driver.Mode
	role    *string
}

type coreModelTarget struct {
	ref, driverID  string
	explicitDriver bool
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
	m.saveSelection(w.draftKey, selection)
}

func (m *coreModel) currentDriver() string {
	if id := m.binding.selection.Driver; id != "" || m.target.TreeID != "" || m.target.Continue {
		return id
	}
	return driver.NativeID
}

func (m *coreModel) stageModel(ref, driverID string, declared []providerconfig.ProviderInstance) (string, error) {
	if m.draftKey == "" && m.starStartPending() {
		return "", fmt.Errorf("首轮待核实 · Ctrl+L → F3 核实原请求")
	}
	providerID, _, ok := driver.SplitModelRef(ref)
	if !ok {
		return "", fmt.Errorf("%w · provider/model 的两段均须为非空 UTF-8 且无首尾空白", driver.InvalidSelection)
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
		notice = "沿用当前 Driver"
		if driverID != "" {
			notice += " · " + driverID
		}
	}
	if m.needsPersistentDriver(driverID) {
		return "", fmt.Errorf("%s 需要持久 Core", driverID)
	}
	m.setModelSelection(&coreModelTarget{ref: ref, driverID: driverID, explicitDriver: explicit})
	if m.selections[m.draftKey].profile != nil {
		notice = "本次指定模型覆盖恒星主备候选。预检依据模板，实际权限由 Core 核验"
	}
	return notice, nil
}

func (m *coreModel) setModelSelection(target *coreModelTarget) {
	selection := m.selections[m.draftKey]
	selection.model = target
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
		m.selectionNotice("invalid_selection · 用法 /mode [agent|plan]")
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
		m.selectionNotice("模式由恒星模板指定 · Ctrl+L → F3 重选或清除")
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
