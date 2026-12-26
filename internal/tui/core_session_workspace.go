package tui

import (
	"path/filepath"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// The existing composer addresses the blank page as "" and a conversation
// by its full tree ID. Swap all three maps together, including the blank page.
type coreSessionDrafts struct {
	drafts     map[string]string
	selections map[string]coreTurnSelection
	unresolved map[string]string
	blankGen   uint64
}

func newSessionDrafts() coreSessionDrafts {
	return coreSessionDrafts{drafts: make(map[string]string), selections: make(map[string]coreTurnSelection), unresolved: make(map[string]string)}
}

func sessionPathOK(workspace string) bool {
	return filepath.IsAbs(workspace) && !starUnsafe(workspace, false) && !starSensitive(workspace)
}

func (m *coreModel) changeDraftWorkspace(workspace string) {
	if workspace == m.cfg.Workspace {
		return
	}
	if text := m.input.Value(); text != "" {
		m.drafts[m.draftKey] = text
	}
	m.otherDrafts[m.cfg.Workspace] = m.coreSessionDrafts
	next, ok := m.otherDrafts[workspace]
	if !ok {
		next = newSessionDrafts()
	}
	delete(m.otherDrafts, workspace)
	m.coreSessionDrafts = next
	m.input.Reset()
	m.draftKey = ""
	m.continuity = nil
	m.cfg.Workspace = workspace
}

// switchWorkspace is also the entry point for a newly created worktree.
// A tree opens only after Core has checked its workspace. Browsing a project
// alone never moves the composer, cancels a turn or changes the process cwd.
func (m *coreModel) switchWorkspace(workspace string, target CoreTarget) tea.Cmd {
	if !sessionPathOK(workspace) || target.TreeID != "" && !coreID.MatchString(target.TreeID) ||
		target.RunID != "" && (target.TreeID == "" || !coreID.MatchString(target.RunID)) || target.TreeID != "" && target.Continue {
		m.sessionNotice(m.ui().text("项目或会话 ID 无效", "Invalid project or session ID."))
		return nil
	}
	// The main writer restores rejected starts into the original workspace's
	// maps. Its receipt must settle before replacing those maps. Live streams
	// and directory writes are independent and do not delay a switch.
	if m.work != nil || m.resume != nil {
		m.sessionNotice(m.ui().text("请等待当前 Core 请求完成再切换项目", "Wait for the current Core request before switching projects."))
		return nil
	}
	if target.TreeID != "" || target.Continue {
		if m.directory == nil {
			m.newSessionDirectory()
		}
		entry := sessionEntry{workspace: workspace}
		if target.RunID == "" {
			rows := m.sessionBook.pages[sessionScope{workspace: workspace}].Sessions
			if i, ok := slices.BinarySearchFunc(rows, target.TreeID, sessionByID); ok && rows[i].State == "unresolved" && rows[i].TreeKind == localipc.TreeKindAgent {
				entry.SessionSummary = rows[i]
			}
		}
		return m.readSessionTarget(entry, target, nil)
	}
	if reason := m.terminalWorkspaceBlock(workspace); reason != "" {
		m.sessionNotice(reason)
		return nil
	}
	if (chainDirectory{path: workspace}).check() != nil {
		m.sessionNotice(m.ui().text("项目目录不可用", "Project directory unavailable."))
		return nil
	}
	m.changeDraftWorkspace(workspace)
	return m.enterView(CoreTarget{})
}

func (m *coreModel) sessionNotice(text string) {
	if d := m.directory; d != nil {
		d.note = text
	} else {
		m.selectionNotice(text)
	}
}

func (m *coreModel) sessionReadOnly() bool { return m.sessionReadOnlyReason() != "" }

func (m *coreModel) sessionReadOnlyReason() string {
	if m.root.TreeKind == localipc.TreeKindWorkflow {
		return ""
	}
	if reason := m.terminalWorkspaceBlock(m.cfg.Workspace); reason != "" {
		return reason
	}
	if m.root.TreeID == "" {
		return ""
	}
	switch {
	case m.sessionBook.locked(m.root.TreeID):
		return m.ui().text("会话写入待核实 · Ctrl+S → Tab → U", "Verify session write · Ctrl+S → Tab → U")
	case m.root.ArchivedAt != "":
		return m.ui().text("已归档，只读 · Ctrl+S → Tab 恢复", "Archived, read only · Ctrl+S → Tab to restore")
	case m.root.State == "run_unresolved":
		return m.ui().text("轮次未核实，只读", "Turn unverified, read only")
	}
	return ""
}

// applyStream advances the sequence for these metadata-only events. Apply
// their access changes before it reconciles a handoff or paints the next frame.
func (m *coreModel) observeSessionChange(msg coreStreamMsg) {
	f, ok := msg.frame.(localipc.Event)
	if !ok || m.stream == nil || msg.stream != m.stream || msg.gen != m.gen || f.Event.TreeID != m.root.TreeID || f.Event.Seq <= m.root.HeadSeq {
		return
	}
	switch f.Event.Type {
	case "root.archived":
		m.root.ArchivedAt, m.root.PinnedAt = f.Event.At, ""
	case "root.unarchived":
		m.root.ArchivedAt = ""
	case "root.pinned":
		m.root.PinnedAt = f.Event.At
	case "root.unpinned":
		m.root.PinnedAt = ""
	case "root.renamed":
	default:
		return
	}
	m.sessionBook.forget(m.cfg.Workspace, f.Event.TreeID)
	if d := m.directory; d != nil && d.workspace == m.cfg.Workspace && d.page <= sessionFailures {
		if d.read != nil && d.read.target == (CoreTarget{}) {
			d.leave()
		}
		d.note = m.ui().text("会话已变化，按 R 重新读取", "Session changed. R reload.")
	}
}
