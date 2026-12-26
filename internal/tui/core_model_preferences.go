package tui

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Only explicit choices belong here. In particular a profile is an exact
// reference and an origin, never its prompt, capabilities or preflight model.
type coreModelPreset struct {
	Name   string             `json:"name"`
	Main   *coreModelRef      `json:"main,omitempty"`
	Effort string             `json:"effort,omitempty"`
	Child  *coreModelRef      `json:"child,omitempty"`
	Role   string             `json:"role,omitempty"`
	Star   *driver.ProfileRef `json:"star,omitempty"`
	Origin string             `json:"origin,omitempty"`
}

type coreModelPreferences struct {
	Favorites []coreModelRef    `json:"favorites,omitempty"`
	Recent    []coreModelRef    `json:"recent,omitempty"`
	Presets   []coreModelPreset `json:"presets,omitempty"`
	Defaults  map[string]string `json:"defaults,omitempty"`
	revision  [32]byte
}

func (p coreModelPreset) valid() bool {
	if p.Main == nil && p.Child == nil && p.Star == nil && p.Role == "" ||
		!driver.ValidProfileID(p.Name) || p.Name != strings.TrimSpace(p.Name) || starUnsafe(p.Name, false) || modelSensitive(p.Name) ||
		p.Main != nil && !p.Main.valid() || p.Child != nil && !p.Child.valid() ||
		p.Effort != "" && (p.Main == nil || !driver.SelectionValue(p.Effort) || starUnsafe(p.Effort, false) || modelSensitive(p.Effort)) ||
		p.Role != "" && (p.Star != nil || !driver.ValidRole(p.Role) || p.Role == driver.RoleWeb || starUnsafe(p.Role, false) || modelSensitive(p.Role)) {
		return false
	}
	if p.Star == nil {
		return p.Origin == ""
	}
	if !p.Star.Valid() || modelSensitive(p.Star.ProfileID) || starUnsafe(p.Star.ProfileID, false) {
		return false
	}
	if p.Star.Scope == driver.GlobalScope {
		return p.Origin == ""
	}
	return driver.ValidProfileRevision(p.Origin)
}

func (p coreModelPreferences) valid() bool {
	if len(p.Recent) > 32 {
		return false
	}
	for _, refs := range [][]coreModelRef{p.Favorites, p.Recent} {
		seen := map[coreModelRef]bool{}
		for _, ref := range refs {
			if !ref.valid() || seen[ref] {
				return false
			}
			seen[ref] = true
		}
	}
	names := map[string]string{}
	for _, item := range p.Presets {
		key := strings.ToLower(item.Name)
		if !item.valid() || names[key] != "" {
			return false
		}
		names[key] = item.Name
	}
	for project, name := range p.Defaults {
		if !driver.ValidProfileRevision(project) || name == "" || names[strings.ToLower(name)] != name {
			return false
		}
	}
	return true
}

func (m *coreModel) modelPreferencePath() string {
	if !m.cfg.Persistent || m.client.Negotiated().Mode != localipc.ModePersistent || !filepath.IsAbs(m.cfg.ConfigDir) {
		return ""
	}
	return filepath.Join(m.cfg.ConfigDir, "tui-models.json")
}

const modelPreferenceLimit = 1 << 20
const modelPreferenceReadError = "模型偏好不可用，未读取或覆盖，请核对 tui-models.json"
const modelPreferenceChanged = "本机偏好已变化，请重新打开核对"

func (m *coreModel) modelPreferences() (coreModelPreferences, string) {
	var p coreModelPreferences
	path := m.modelPreferencePath()
	if path == "" {
		p = m.models.memory
		p.Presets = slices.Clone(p.Presets)
		p.Favorites = slices.Clone(p.Favorites)
		p.Recent = slices.Clone(p.Recent)
		p.Defaults = maps.Clone(p.Defaults)
		return p, ""
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return p, ""
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > modelPreferenceLimit {
		return p, m.ui().text(modelPreferenceReadError, "Cannot read or overwrite model preferences. Check tui-models.json.")
	}
	f, err := os.Open(path)
	if err != nil {
		return p, m.ui().text(modelPreferenceReadError, "Cannot read or overwrite model preferences. Check tui-models.json.")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, modelPreferenceLimit+1))
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err != nil || len(raw) > modelPreferenceLimit || !driver.ValidJSONUnicode(raw) || !json.Valid(raw) ||
		!bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) || d.Decode(&p) != nil || !p.valid() {
		return coreModelPreferences{}, m.ui().text(modelPreferenceReadError, "Cannot read or overwrite model preferences. Check tui-models.json.")
	}
	p.revision = sha256.Sum256(raw)
	return p, ""
}

func (m *coreModel) writeModelPreferences(p coreModelPreferences) string {
	if !p.valid() {
		return m.ui().text("名称重复或选择无效，未保存", "Duplicate name or invalid choices. Nothing saved.")
	}
	raw, err := json.Marshal(p)
	if err != nil || len(raw) > modelPreferenceLimit {
		return m.ui().text("模型偏好过大，未保存", "Preferences too large. Nothing saved.")
	}
	path := m.modelPreferencePath()
	if path == "" {
		if m.models.memory.revision != p.revision {
			return m.ui().text(modelPreferenceChanged, "Local preferences changed. Reopen to verify.")
		}
		p.revision = sha256.Sum256(raw)
		m.models.memory = p
		return ""
	}
	// One exclusive temporary name serializes TUI writers. Compare the
	// reviewed version under that lock before publishing a complete file.
	problem := m.ui().text("未能安全保存，请检查配置目录权限和 tui-models.json.tmp 是否正被占用", "Cannot save safely. Check directory permissions and whether tui-models.json.tmp is in use.")
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return problem
	}
	current, reason := m.modelPreferences()
	if reason != "" || current.revision != p.revision {
		_ = f.Close()
		_ = os.Remove(tmp)
		return m.ui().text(modelPreferenceChanged, "Local preferences changed. Reopen to verify.")
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil || os.Rename(tmp, path) != nil {
		_ = os.Remove(tmp)
		return problem
	}
	return ""
}

func (m *coreModel) modelPreferenceScope() string {
	if path := m.modelPreferencePath(); path != "" {
		return m.ui().text("本机 · ", "Local · ") + starText(path)
	}
	return m.ui().text("仅本窗口 · 退出后丢弃", "This window only · Discarded on exit")
}

func (m *coreModel) reviewModelPreferences(details []string, commit func() tea.Cmd) {
	m.modelPicker.options.ask(append([]string{m.modelPreferenceScope() + m.ui().text(" · 仅保存选择，不发送", " · Save choices only. Nothing sent.")}, details...), commit)
}

func (m *coreModel) saveModelPreferences(p coreModelPreferences) tea.Cmd {
	o := m.modelPicker.options
	if problem := m.writeModelPreferences(p); problem != "" {
		o.note = problem
		return nil
	}
	m.modelOptionsMenu()
	o.note = m.ui().text("已更新 · ", "Updated · ") + m.modelPreferenceScope()
	return nil
}

func (m *coreModel) reviewModelHistory(p coreModelPreferences, details []string, refs []coreModelRef) {
	o := m.modelPicker.options
	m.reviewModelPreferences(details, func() tea.Cmd {
		if len(refs) == 0 {
			return m.saveModelPreferences(p)
		}
		return m.readModelOptions(m.ui().text("核实可保存的完整引用", "Checking full references"), m.ui().readTurnModels, func(d coreModelData) tea.Cmd {
			for _, ref := range refs {
				if item, ok := findTurnModel(d.catalog, ref); !ok || !m.allowsTurnModel(item, o.selection) {
					o.note = m.ui().modelCatalogProblem()
					return nil
				}
			}
			return m.saveModelPreferences(p)
		})
	})
}

func (m *coreModel) rememberModel(ref coreModelRef) {
	if !m.client.Negotiated().Allows(localipc.ConfigCatalog) || !ref.valid() {
		return
	}
	refs := append([]coreModelRef{ref}, slices.DeleteFunc(m.models.recent, func(r coreModelRef) bool { return r == ref })...)
	m.models.recent = refs[:min(32, len(refs))]
}

func (m *coreModel) openModelHistory(recent bool) tea.Cmd {
	o := m.modelPicker.options
	if !m.client.Negotiated().Allows(localipc.ConfigCatalog) || !m.client.Negotiated().Allows("start_turn") {
		o.note = m.ui().text("缺少模型目录或发轮权限", "Missing catalog or start permission.")
		return nil
	}
	prefs, problem := m.modelPreferences()
	if problem != "" {
		o.note = problem
		return nil
	}
	return m.readModelOptions(m.ui().text("核对当前可用模型", "Checking available models"), m.ui().readTurnModels, func(d coreModelData) tea.Cmd {
		refs := prefs.Favorites
		if recent {
			o.show("history", m.ui().text("最近选用 · 本窗口优先，最多 32 项", "Recent · This window first, up to 32"))
			refs = slices.Concat(m.models.recent, prefs.Recent)
		} else {
			o.show("history", m.ui().text("收藏 · 按完整引用选用", "Favorites · Select by full reference"))
			if item, ok := findTurnModel(d.catalog, o.focused); ok && o.focused.valid() && m.allowsTurnModel(item, o.selection) {
				label := m.ui().text("收藏 ", "Favorite ")
				i := slices.Index(refs, o.focused)
				if i >= 0 {
					label = m.ui().text("取消收藏 ", "Remove favorite ")
				}
				o.add(label+o.focused.Model, func() tea.Cmd {
					next := prefs
					var added []coreModelRef
					if i >= 0 {
						next.Favorites = slices.Delete(slices.Clone(refs), i, i+1)
					} else {
						next.Favorites = append(slices.Clone(refs), o.focused)
						added = []coreModelRef{o.focused}
					}
					m.reviewModelHistory(next, []string{label + o.focused.Driver + " · " + o.focused.Model}, added)
					return nil
				})
			}
		}
		var shown []coreModelRef
		for _, ref := range refs {
			item, ok := findTurnModel(d.catalog, ref)
			if !ok || slices.Contains(shown, ref) || !m.allowsTurnModel(item, o.selection) {
				continue
			}
			shown = append(shown, ref)
			o.add(ref.Model+" · "+ref.Driver, func() tea.Cmd {
				return m.readModelOptions(m.ui().text("核实选用目标", "Verifying selection"), m.ui().readTurnModels, func(now coreModelData) tea.Cmd {
					item, ok := findTurnModel(now.catalog, ref)
					if !ok || !m.allowsTurnModel(item, o.selection) {
						o.note = m.ui().modelCatalogProblem()
						return nil
					}
					next := o.selection
					next.model = ref.target()
					if problem := m.checkTurnModels(next, now.catalog); problem != "" {
						o.note = problem
						return nil
					}
					return m.stageModelOptions(next, m.ui().text("已暂存主模型", "Main model staged"))
				})
			})
			if recent && len(shown) == 32 {
				break
			}
		}
		if recent && len(shown) > 0 && m.modelPreferencePath() != "" {
			o.add(m.ui().text("保存当前最近列表到本机", "Save this recent list locally"), func() tea.Cmd {
				next := prefs
				next.Recent = shown
				lines := []string{m.ui().text("用以下完整引用替换已保存的最近列表", "Replace saved recent models with these full references")}
				for _, ref := range shown {
					lines = append(lines, ref.Driver+" · "+ref.Model)
				}
				m.reviewModelHistory(next, lines, shown)
				return nil
			})
		}
		if len(o.rows) == 0 {
			o.note = m.ui().text("没有当前可用的记录，请先聚焦并选用已配置模型", "No available entries. Focus and choose a configured model first.")
		}
		return nil
	})
}
