package tui

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

// Keep the opt-in and all its text in one publication. Turning it off
// cannot leave a second file of drafts for a future opt-in to rediscover.
type preferenceFile struct {
	UI         promptlang.Language `json:"ui,omitempty"`
	Prompts    promptlang.Language `json:"prompts,omitempty"`
	SaveDrafts bool                `json:"save_drafts,omitempty"`
	Drafts     map[string]string   `json:"drafts,omitempty"`
}

type corePreferences struct {
	preferenceFile
	path     string
	revision [32]byte
	failed   bool
	draftState
}

func (m *coreModel) englishUI() bool { return m.preferences.UI == promptlang.EN }

// Leave the field omitted until the user chooses a language. The terminal
// default is English; an explicit "en" also changes handoff confirmation bytes.
func (m *coreModel) promptLanguage() promptlang.Language { return m.preferences.Prompts }

const preferenceLimit = 4 << 20

func (m *coreModel) loadPreferences() {
	if !m.cfg.Persistent || m.cfg.ConfigDir == "" || m.client.Negotiated().Mode != localipc.ModePersistent {
		return
	}
	p := &m.preferences
	if !filepath.IsAbs(m.cfg.ConfigDir) {
		p.failed = true
		return
	}
	p.path = filepath.Join(m.cfg.ConfigDir, "tui-preferences.json")
	raw, ok := readPreferences(p.path)
	if !ok {
		p.failed = true
		return
	}
	if len(raw) == 0 {
		return
	}
	var data preferenceFile
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) || !json.Valid(raw) || !driver.ValidJSONUnicode(raw) ||
		d.Decode(&data) != nil || !data.SaveDrafts && len(data.Drafts) != 0 {
		p.failed = true
		return
	}
	for key, text := range data.Drafts {
		if !validDraftKey(key) || !ordinaryDraftText(text) {
			p.failed = true
			return
		}
	}
	p.preferenceFile, p.revision = data, sha256.Sum256(raw)
}

func readPreferences(path string) ([]byte, bool) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, true
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > preferenceLimit ||
		runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, preferenceLimit+1))
	return raw, err == nil && len(raw) > 0 && len(raw) <= preferenceLimit
}

func (p *corePreferences) current() bool {
	raw, ok := readPreferences(p.path)
	if !ok {
		return false
	}
	if raw == nil {
		return p.revision == [32]byte{}
	}
	return p.revision == sha256.Sum256(raw)
}

// Use the same exclusive temporary-file convention as the model picker.
// Compare under the writer lock. Never retry against a newer revision.
func (p *corePreferences) publish() bool {
	raw, err := json.Marshal(p.preferenceFile)
	if err != nil || len(raw) > preferenceLimit {
		return false
	}
	tmp := p.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false
	}
	if !p.current() {
		_ = f.Close()
		_ = os.Remove(tmp)
		return false
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil || os.Rename(tmp, p.path) != nil {
		_ = os.Remove(tmp)
		return false
	}
	p.revision = sha256.Sum256(raw)
	return true
}

func (m *coreModel) persistentPreferences() bool {
	p := &m.preferences
	return !p.failed && p.path != "" && m.cfg.Persistent && m.client.Negotiated().Mode == localipc.ModePersistent
}

func (m *coreModel) stopSavingPreferences() {
	p := &m.preferences
	p.failed, p.pending, p.Drafts = true, false, nil
	m.refresh(false)
}

func (m *coreModel) savePreferences() {
	p := &m.preferences
	p.pending = false
	if m.persistentPreferences() && !p.publish() {
		m.stopSavingPreferences()
	}
}

func (m *coreModel) preferenceWarning() string {
	t := m.ui().text
	if m.preferences.failed {
		return t("偏好与草稿仅保留在内存。请核对 tui-preferences.json 的版本和权限，磁盘可能仍有旧稿。",
			"Preferences and drafts are memory only. Check tui-preferences.json for conflicts, permissions and old drafts.")
	}
	if m.preferences.excluded {
		return t("草稿含敏感内容、特殊字符或超出上限，仅留在内存。", "Draft kept in memory only. Check secrets, control characters or size.")
	}
	return ""
}

func (m *coreModel) applyPreference(id string) {
	p := &m.preferences
	switch id {
	case "ui":
		if m.englishUI() {
			p.UI = promptlang.ZH
		} else {
			p.UI = promptlang.EN
		}
	case "prompts":
		if p.Prompts == promptlang.ZH {
			p.Prompts = promptlang.EN
		} else {
			p.Prompts = promptlang.ZH
		}
	case "drafts":
		p.SaveDrafts = !p.SaveDrafts
		p.Drafts, p.draftState = nil, draftState{}
		if p.SaveDrafts {
			m.stageDraft()
		}
	}
	m.savePreferences()
	m.refresh(false)
}
