package tui

import (
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

var coreModelDrivers = [...]string{driver.NativeID, providerconfig.CodexDriver, providerconfig.ClaudeDriver, providerconfig.ACPDriver, providerconfig.AntigravityDriver}

type coreModelRow struct {
	driverID   string
	ref        string
	instanceID string
	clear      bool
}

type coreModelPicker struct {
	stop      context.CancelFunc
	rows      []coreModelRow
	declared  []providerconfig.ProviderInstance
	available bool
	focus     int
	editor    *coreAnswerEditor
	notice    string
}

func (m *coreModel) loadModelSnapshot() *providerconfig.Snapshot {
	if m.cfg.ConfigDir == "" {
		return nil
	}
	inputs, err := providerconfig.ReadInputs(m.cfg.ConfigDir)
	if err != nil {
		return nil
	}
	// An unused default can lack a key. Core checks the actual selection.
	snapshot, _ := inputs.SelectionSnapshot()
	return snapshot
}

func (m *coreModel) openModelPicker() tea.Cmd {
	picker := &coreModelPicker{}
	if snapshot := m.loadModelSnapshot(); snapshot != nil {
		picker.available = true
		picker.declared = snapshot.ProviderInstances()
		for _, model := range snapshot.Models {
			if _, _, ok := driver.SplitModelRef(model.ID); ok {
				id, _ := snapshot.ModelDriver(model.ID)
				picker.rows = append(picker.rows, coreModelRow{ref: model.ID, driverID: id})
			}
		}
		for _, instance := range picker.declared {
			if instance.Driver != driver.NativeID {
				picker.rows = append(picker.rows, coreModelRow{instanceID: instance.ID, driverID: instance.Driver})
			}
		}
	}
	picker.rows = append(picker.rows, coreModelRow{})
	for _, id := range coreModelDrivers {
		picker.rows = append(picker.rows, coreModelRow{driverID: id})
	}
	picker.rows = append(picker.rows, coreModelRow{clear: true})
	m.setPanel(coreNoPanel)
	m.modelPicker = picker
	m.continuity = nil
	c := m.client
	if !c.HandoffNegotiated() || !c.Negotiated().Allows(localipc.ConfigCatalog) {
		m.refresh(false)
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	picker.stop = cancel
	m.refresh(false)
	return func() tea.Msg {
		defer cancel()
		reply := coreCatalogReply{picker: picker, client: c}
		items := make(map[coreModelRow]*localipc.HandoffContinuity)
		p := localipc.ConfigCatalogParams{View: "running"}
		var basis string
		for {
			v, err := c.ConfigCatalog(ctx, p)
			if err != nil || v.Catalog.View != p.View || v.Catalog.Basis != "running" && v.Catalog.Basis != "prospective" ||
				basis != "" && basis != v.Catalog.Basis {
				return reply
			}
			basis = v.Catalog.Basis
			for _, item := range v.Catalog.Items {
				key := coreModelRow{driverID: item.Driver, ref: item.Model}
				if item.Model == "" {
					key.instanceID = item.ProviderID
				} else if provider, _, ok := driver.SplitModelRef(item.Model); !ok || provider != item.ProviderID {
					return reply
				}
				if _, duplicate := items[key]; duplicate {
					return reply
				}
				items[key] = item.Capabilities.Continuity
			}
			if v.Catalog.NextCursor == "" {
				reply.items = items
				return reply
			}
			if p.Cursor == v.Catalog.NextCursor || len(v.Catalog.Items) == 0 {
				return reply
			}
			p.Cursor = v.Catalog.NextCursor
		}
	}
}

type coreCatalogReply struct {
	picker *coreModelPicker
	client *coreclient.Client
	items  map[coreModelRow]*localipc.HandoffContinuity
}

func (m *coreModel) stopCatalog() {
	if p := m.modelPicker; p != nil && p.stop != nil {
		p.stop()
		p.stop = nil
	}
}

func (m *coreModel) modelCommand(tail string) tea.Cmd {
	if strings.TrimSpace(tail) == "" {
		m.input.Reset()
		return m.openModelPicker()
	}
	// Consume just the argument delimiter so model references keep their exact bytes.
	_, n := utf8.DecodeRuneInString(tail)
	ref, driverID := tail[n:], ""
	if i := strings.IndexFunc(ref, unicode.IsSpace); i >= 0 && slices.Contains(coreModelDrivers[:], ref[:i]) {
		_, n := utf8.DecodeRuneInString(ref[i:])
		driverID, ref = ref[:i], ref[i+n:]
	}
	notice, err := m.stageModelFromConfig(ref, driverID)
	if err != nil {
		m.selectionNotice(err.Error())
		return nil
	}
	m.input.Reset()
	m.selectionNotice(notice)
	return nil
}

func (m *coreModel) stageModelFromConfig(ref, driverID string) (string, error) {
	var declared []providerconfig.ProviderInstance
	if driverID == "" {
		if snapshot := m.loadModelSnapshot(); snapshot != nil {
			declared = snapshot.ProviderInstances()
		}
	}
	return m.stageModel(ref, driverID, declared)
}

func (m *coreModel) modelPickerKey(msg tea.KeyPressMsg) {
	p := m.modelPicker
	row := p.rows[p.focus]
	pressed := msg.String()
	if p.editor != nil {
		if pressed == "enter" {
			ref := p.editor.text
			if row.instanceID != "" {
				ref = row.instanceID + "/" + ref
			}
			m.pickModel(ref, row.driverID)
		} else {
			before := p.editor.text
			p.editor.key(msg)
			if before != p.editor.text {
				p.notice = ""
			}
			m.refresh(false)
		}
		return
	}
	switch pressed {
	case "up":
		p.focus = max(0, p.focus-1)
	case "down":
		p.focus = min(len(p.rows)-1, p.focus+1)
	case "enter":
		if row.clear {
			m.setModelSelection(nil)
			m.stopCatalog()
			m.modelPicker = nil
			m.selectionNotice("")
			return
		}
		if m.needsPersistentDriver(row.driverID) {
			p.notice = row.driverID + " 需要持久 Core"
			m.refresh(false)
			return
		}
		if row.ref != "" {
			m.pickModel(row.ref, "")
			return
		}
		p.editor = &coreAnswerEditor{}
	default:
		return
	}
	p.notice = ""
	m.refresh(false)
}

func (m *coreModel) pickModel(ref, driverID string) {
	notice, err := m.stageModel(ref, driverID, m.modelPicker.declared)
	if err != nil {
		m.modelPicker.notice = err.Error()
		m.refresh(false)
		return
	}
	m.stopCatalog()
	m.modelPicker = nil
	m.selectionNotice(notice)
}

func (m *coreModel) modelPickerText() string {
	p := m.modelPicker
	lines := []string{"选择下一轮模型"}
	if !p.available {
		lines = append(lines, "本地候选不可用")
	} else {
		lines = append(lines, "本地候选仅供参考，发送时由 Core 核验")
	}
	row := p.rows[p.focus]
	if !row.clear {
		switch {
		case !m.client.HandoffNegotiated():
			lines = append(lines, continuityText(nil))
		case p.stop != nil:
			lines = append(lines, "正在读取模型目录")
		case m.continuity[row] != nil:
			lines = append(lines, m.handoffLines("目录上限 · "+continuityText(m.continuity[row]))...)
		default:
			lines = append(lines, "未取得该目标的目录能力，交接时由 Core 核实")
		}
	}
	if p.notice != "" {
		lines = append(lines, p.notice)
	}
	if p.editor != nil {
		row := p.rows[p.focus]
		prompt := "输入 provider/model"
		if row.instanceID != "" {
			prompt = "输入 " + row.instanceID + " 的模型名"
		} else if row.driverID != "" {
			prompt += " · " + row.driverID
		}
		return strings.Join(append(lines, prompt, coreAnswerEditorText(*p.editor, m.width)), "\n")
	}
	selected := ansi.Hardwrap("› "+m.modelPickerLabel(p.rows[p.focus]), m.width, true)
	visible := min(len(p.rows), max(1, m.outputAndPanelHeight()-len(lines)-2-strings.Count(selected, "\n")))
	start := min(max(0, p.focus-visible/2), len(p.rows)-visible)
	for i := start; i < start+visible; i++ {
		if i == p.focus {
			lines = append(lines, selected)
		} else {
			lines = append(lines, ansi.Truncate("  "+m.modelPickerLabel(p.rows[i]), m.width, "…"))
		}
	}
	return strings.Join(lines, "\n")
}

func (m *coreModel) modelPickerLabel(row coreModelRow) string {
	label := "手输 provider/model"
	switch {
	case row.clear:
		label = "清除模型选择"
	case row.ref != "":
		label = row.ref
		if row.driverID != "" {
			label += " · " + row.driverID
		}
	case row.instanceID != "":
		label = "实例 " + row.instanceID + " · " + row.driverID
	case row.driverID != "":
		label += " · 指定 " + row.driverID
	}
	if m.needsPersistentDriver(row.driverID) {
		label = "需要持久 Core · " + label
	}
	return cleanCoreText(answerLine.Replace(label))
}
