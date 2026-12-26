package tui

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const draftLimit = 64 << 10

// Check the complete text, including pasted JSON, URLs and multiline secrets.
// The TUI must not read credentials or load a provider snapshot to do this.
var draftCredential = regexp.MustCompile(`(?i)(?:\b|_)(?:sk-|gh[pousr]_|github_pat_|glpat-|[sr]k_live_|ASIA[A-Z0-9]{16}|eyJ[\w-]{6,}\.[\w-]{6,}\.[\w-]{8,})|(?:\b|_)(?:api[ _-]?key|(?:private|secret|access)[ _-]?key|aws_(?:secret_access_key|access_key_id|session_token)|(?:access|auth|api|refresh|private|id|x)[ _-]?token|x-auth|cookie|authorization|password|passwd|token|secret|client[ _-]?secret)["']?\s*(?::?=|:)\s*\S|(?:密码|密钥|令牌)\s*[:：=]\s*\S`)

func privateText(s string) bool {
	return modelSensitive(s) || draftCredential.MatchString(s)
}

func ordinaryDraftText(s string) bool {
	if s == "" || len(s) > draftLimit || !utf8.ValidString(s) || starUnsafe(s, true) || privateText(s) {
		return false
	}
	// A restored string must never become a command, template or skill.
	body := strings.TrimSpace(s)
	return body != "" && !strings.HasPrefix(body, "/")
}

// T1 owns the editor and in-memory maps. The local file contains no paths,
// selections, attachments, form state, pending requests or editor metadata.
func draftFileKey(scope agentScope) string {
	return modelPathKey(scope.workspace) + ":" + scope.tree
}

func validDraftKey(key string) bool {
	project, tree, ok := strings.Cut(key, ":")
	return ok && driver.ValidProfileRevision(project) && (tree == "" || coreID.MatchString(tree))
}

type draftState struct {
	seen              map[string]bool
	scope             agentScope
	pending, excluded bool
	lastEdit          time.Time
}

type draftSaveMsg struct{ at time.Time }

func (m *coreModel) ordinaryDraftReady() bool {
	if m.phase != coreReady || m.target.Continue || m.root.TreeID != m.draftKey || m.target.TreeID != m.draftKey ||
		m.sessionReadOnly() || m.root.TreeKind == localipc.TreeKindWorkflow || m.treeSync.selection ||
		!m.client.Negotiated().Allows("start_turn") || m.agentStartBlocked() || m.pendingHandoffs[m.draftKey] != nil ||
		m.work != nil && m.work.kind == coreStart && m.work.draftKey == m.draftKey {
		return false
	}
	if m.draftKey == "" {
		return !m.starStartPending() || !sameStarsPath(m.starProfiles.pending.workspace, m.cfg.Workspace)
	}
	return coreID.MatchString(m.draftKey) && m.client.Negotiated().Allows(localipc.RootView) &&
		m.binding.handoffState != localipc.HandoffPending && m.binding.handoffState != localipc.HandoffUnconfirmed &&
		m.root.HandoffState != localipc.HandoffPending && m.root.HandoffState != localipc.HandoffUnconfirmed
}

// The first verified visit is the only opportunity to restore a disk copy.
// A failed lookup, --continue in flight, or newer editor always wins.
func (m *coreModel) stageDraft() bool {
	p := &m.preferences
	if !p.SaveDrafts || !m.persistentPreferences() || !m.ordinaryDraftReady() || !sessionPathOK(m.cfg.Workspace) {
		return false
	}
	key := draftFileKey(m.agentScope())
	text := m.input.Value()
	if p.seen == nil {
		p.seen = make(map[string]bool)
	}
	if !p.seen[key] {
		p.seen[key] = true
		if saved := p.Drafts[key]; text == "" && saved != "" {
			if m.client.Disconnected() || !p.current() {
				m.stopSavingPreferences()
				return false
			}
			next := m.input
			next.SetValue(saved)
			if next.Value() != saved {
				// Do not interpret an editor's rejected/truncated restore as
				// a deliberate clear on the next update.
				m.stopSavingPreferences()
				return false
			}
			next.CursorEnd()
			m.input = next
			if m.notice == "" {
				m.notice = m.ui().text("已恢复本机草稿。请核对历史、附件和本轮选项后再发送。", "Local draft restored. Check history, attachments and options before sending.")
			}
			m.refresh(false)
			return false
		}
	}
	if text == p.Drafts[key] && !p.excluded {
		return false
	}
	valid := ordinaryDraftText(text)
	body := strings.TrimSpace(text)
	hide := !valid && body != "" && !strings.HasPrefix(body, "/")
	if p.excluded != hide {
		p.excluded = hide
		m.refresh(false)
	}
	if !valid {
		m.forgetDraft(m.agentScope())
		return false
	}
	if p.Drafts == nil {
		p.Drafts = make(map[string]string)
	}
	p.Drafts[key] = text
	return true
}

// Coalesce ordinary typing on the UI thread. A timer carries no text or
// destination and can only publish the matching, still-pending edit.
func (m *coreModel) syncDrafts() tea.Cmd {
	p := &m.preferences
	if !p.SaveDrafts || !m.persistentPreferences() {
		return nil
	}
	// A Star first turn returns a Cmd directly, outside coreModel.begin.
	// Update calls us before handing that Cmd back to Bubble Tea.
	if m.starStartPending() {
		m.forgetDraft(agentScope{m.starProfiles.pending.workspace, ""})
	}
	if p.scope != m.agentScope() {
		if p.pending {
			m.savePreferences()
		}
		p.scope, p.excluded = m.agentScope(), false
	}
	if !m.stageDraft() {
		return nil
	}
	p.pending, p.lastEdit = true, time.Now()
	at := p.lastEdit
	return tea.Tick(350*time.Millisecond, func(time.Time) tea.Msg { return draftSaveMsg{at} })
}

func (m *coreModel) receiveDraftSave(msg draftSaveMsg) {
	if p := &m.preferences; p.pending && p.lastEdit == msg.at {
		m.savePreferences()
	}
}

// Retire before issuing a start, not on arrival of a possibly late receipt.
// Also used on confirmed removal, including delete_incomplete. Archiving and
// an unknown delete do not discard a saved draft.
func (m *coreModel) forgetDraft(scope agentScope) {
	p := &m.preferences
	if !p.SaveDrafts || !m.persistentPreferences() {
		return
	}
	key := draftFileKey(scope)
	if _, exists := p.Drafts[key]; exists {
		delete(p.Drafts, key)
		m.savePreferences()
	}
}

// A manually verified Star launch may belong to a blank page now held by
// another workspace. Retire only the original selection and exact text.
// A newer choice has a different profile pointer, even for the same Star.
func (m *coreModel) consumeStarDraft(w *starProfileWrite) {
	drafts := m.otherDrafts[w.workspace]
	current := w.workspace == m.cfg.Workspace
	if current {
		drafts = m.coreSessionDrafts
	}
	if drafts.selections[""] != w.selection {
		return
	}
	delete(drafts.selections, "")
	if drafts.drafts[""] == w.input {
		delete(drafts.drafts, "")
	}
	if current && m.blankStarDraft() && m.input.Value() == w.input {
		m.input.Reset()
	}
}

func (m *coreModel) closePreferences() error {
	p := &m.preferences
	if !p.SaveDrafts || p.failed {
		return nil
	}
	if m.input.Value() != "" && m.stageDraft() || p.pending {
		m.savePreferences()
	}
	if p.failed {
		return errors.New(m.preferenceWarning())
	}
	return nil
}
