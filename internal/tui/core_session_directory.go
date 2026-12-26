package tui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const (
	sessionActive = iota
	sessionArchived
	sessionTodo
	sessionFailures
	sessionProjects
	sessionReceipts
	sessionCleanup
)

type sessionScope struct {
	workspace string
	archived  bool
}

// Keep the wire order and cursor separate from pinning, search and focus.
// Only pages explicitly opened on this connection participate in the inbox.
type sessionBook struct {
	client           *coreclient.Client
	projects         localipc.ListWorkspacesResult
	pages            map[sessionScope]localipc.ListSessionsResult
	pending, cleanup []*sessionWrite
}

func (b *sessionBook) invalidate(workspace string) {
	delete(b.pages, sessionScope{workspace, false})
	delete(b.pages, sessionScope{workspace, true})
}

func (b *sessionBook) forget(workspace, tree string) {
	for _, archived := range []bool{false, true} {
		scope := sessionScope{workspace, archived}
		page := b.pages[scope]
		if i, ok := slices.BinarySearchFunc(page.Sessions, tree, sessionByID); ok {
			page.Sessions = slices.Delete(page.Sessions, i, i+1)
			b.pages[scope] = page
		}
	}
}

func (b *sessionBook) cleaned(workspace string) bool {
	for _, archived := range []bool{false, true} {
		if rows := b.pages[sessionScope{workspace, archived}].Sessions; len(rows) != 0 && rows[0].WorktreeState == "cleaned" {
			return true
		}
	}
	return slices.ContainsFunc(b.projects.Workspaces, func(p localipc.WorkspaceSummary) bool {
		return p.Workspace == workspace && p.WorktreeState == "cleaned"
	})
}

// An ID cursor has no project component. Check the project binding on the
// returned rows, including when two project paths share the same prefix.
func (b *sessionBook) matchesProject(q *sessionRead, rows []localipc.SessionSummary) bool {
	if len(rows) == 0 {
		return true
	}
	first := rows[0]
	if first.WorktreeID == "" && first.ProjectRoot != "" && !sameStarsPath(first.ProjectRoot, q.scope.workspace) {
		return false
	}
	for _, row := range rows[1:] {
		if row.WorkspaceProject != first.WorkspaceProject {
			return false
		}
	}
	for _, project := range b.projects.Workspaces {
		if project.Workspace == q.scope.workspace && (project.ProjectID != first.ProjectID || project.WorktreeID != first.WorktreeID) {
			return false
		}
	}
	if prev := b.pages[q.scope].Sessions; q.after != "" && len(prev) > 0 {
		return prev[0].ProjectID == first.ProjectID && prev[0].WorktreeID == first.WorktreeID
	}
	return true
}

type sessionEntry struct {
	workspace string
	localipc.SessionSummary
	run, failedTask string
	pending         localipc.Pending
	write           *sessionWrite
}

type sessionDirectory struct {
	host                string
	owner               coreRunView
	fromRecent          bool
	workspace           string
	page, focus, scroll int
	rows                []sessionEntry
	filter, note        string
	edit                string
	editor              coreAnswerEditor
	help, detail        bool
	read                *sessionRead
	confirm             *sessionConfirm
	epoch               uint64
}

func (d *sessionDirectory) scope() sessionScope {
	return sessionScope{d.workspace, d.page == sessionArchived}
}

func (d *sessionDirectory) selected() sessionEntry {
	if d.focus >= len(d.rows) {
		return sessionEntry{}
	}
	return d.rows[d.focus]
}

func (d *sessionDirectory) leave() {
	if d.read != nil {
		d.read.stop()
		d.read = nil
	}
	d.epoch++
	d.help, d.detail, d.confirm = false, false, nil
	d.edit, d.editor, d.scroll, d.note = "", coreAnswerEditor{}, 0, ""
}

func (m *coreModel) stopSessionDirectory() {
	if d := m.directory; d != nil {
		d.leave()
		m.directory = nil
	}
}

func (m *coreModel) newSessionDirectory() {
	recent := m.sessions != nil
	m.setPanel(coreNoPanel)
	m.directory = &sessionDirectory{workspace: m.cfg.Workspace, host: m.cfg.Workspace, owner: m.turnView(), fromRecent: recent}
	m.syncSessionDirectory()
}

func (m *coreModel) openSessionDirectory() tea.Cmd {
	m.newSessionDirectory()
	m.filterSessionDirectory()
	return m.loadSessionPage(false)
}

func (m *coreModel) syncSessionDirectory() {
	b, d := &m.sessionBook, m.directory
	if d == nil && (b.client == nil || b.client == m.client && !m.client.Disconnected()) {
		return
	}
	client := m.client
	if client.Disconnected() || !client.Negotiated().Allows(localipc.ListSessions) || !client.Negotiated().Allows(localipc.ListWorkspaces) {
		client = nil
	}
	changed := b.client != client
	if changed {
		b.client, b.projects, b.pages = client, localipc.ListWorkspacesResult{}, make(map[sessionScope]localipc.ListSessionsResult)
	}
	if d == nil {
		return
	}
	if changed || d.owner != m.turnView() || d.host != m.cfg.Workspace {
		d.leave()
		d.owner, d.host = m.turnView(), m.cfg.Workspace
		d.filter, d.workspace, d.page, d.focus, d.rows = "", m.cfg.Workspace, sessionActive, 0, nil
		d.note = m.ui().text("连接或会话已变化，按 R 重新读取", "Connection or session changed. R reload.")
	}
	if c := d.confirm; c != nil && c.original == nil && !m.canChangeSession(c) {
		d.leave()
		d.note = m.ui().text("目标、树头或权限已变化，请重新读取", "Target, tree head or permissions changed. Reload.")
	}
}

func (m *coreModel) sessionPage(page int) tea.Cmd {
	d := m.directory
	d.leave()
	d.page, d.filter, d.focus = page, "", 0
	m.filterSessionDirectory()
	switch page {
	case sessionActive, sessionArchived:
		if _, ok := m.sessionBook.pages[d.scope()]; !ok {
			return m.loadSessionPage(false)
		}
	case sessionProjects:
		return m.loadSessionPage(false)
	}
	return nil
}

type sessionRead struct {
	client   *coreclient.Client
	stop     context.CancelFunc
	scope    sessionScope
	after    string
	projects bool
	entry    sessionEntry
	target   CoreTarget
	change   *sessionConfirm
}

type sessionReadMsg struct {
	read     *sessionRead
	projects localipc.ListWorkspacesResult
	page     localipc.ListSessionsResult
	view     coreWorkResult
	lost     bool
	err      error
}

func (m *coreModel) sessionOnline() bool {
	return m.sessionBook.client == m.client && !m.client.Disconnected() &&
		m.client.Negotiated().Allows(localipc.ListSessions) && m.client.Negotiated().Allows(localipc.ListWorkspaces)
}

func (m *coreModel) loadSessionPage(more bool) tea.Cmd {
	b, d := &m.sessionBook, m.directory
	if !m.sessionOnline() {
		d.note = m.ui().text("目录不可用，请核对连接与权限 · R 重连", "Directory unavailable. Check connection and permissions · R reconnect")
		return nil
	}
	q := &sessionRead{client: m.client, scope: d.scope(), projects: d.page == sessionProjects}
	if more {
		if q.projects {
			q.after = b.projects.NextAfterKey
		} else {
			q.after = b.pages[q.scope].NextAfterID
		}
		if q.after == "" {
			d.note = m.ui().text("已读到末页", "Last page reached")
			return nil
		}
	}
	d.leave()
	ctx, stop := context.WithTimeout(m.ctx, 30*time.Second)
	q.stop, d.read = stop, q
	return func() tea.Msg {
		defer stop()
		msg := sessionReadMsg{read: q}
		if q.projects {
			msg.projects, msg.err = q.client.ListWorkspaces(ctx, localipc.ListWorkspacesParams{AfterKey: q.after, Limit: localipc.WorkspaceIndexLimit})
		} else {
			msg.page, msg.err = q.client.ListSessions(ctx, localipc.ListSessionsParams{
				Workspace: q.scope.workspace, Archived: q.scope.archived, AfterID: q.after, Limit: localipc.WorkspaceIndexLimit,
			})
		}
		return msg
	}
}

func (m *coreModel) receiveSessionRead(msg sessionReadMsg) tea.Cmd {
	d, q := m.directory, msg.read
	if d == nil || q != d.read || q.client != m.client || d.scope() != q.scope || d.owner != m.turnView() || d.host != m.cfg.Workspace {
		return nil
	}
	d.read = nil
	if !m.sessionOnline() {
		d.note = m.ui().text("目录不可用，请核对连接与权限 · R 重连", "Directory unavailable. Check connection and permissions · R reconnect")
		return nil
	}
	if q.target != (CoreTarget{}) {
		return m.applySessionTarget(msg)
	}
	b := &m.sessionBook
	selected := d.selected()
	if q.projects {
		if q.after != "" && q.after != b.projects.NextAfterKey {
			d.note = m.ui().text("项目列表已变化，按 R 重读", "Project list changed. R reload.")
			return nil
		}
		page := msg.projects
		if msg.err != nil {
			b.projects = localipc.ListWorkspacesResult{}
			clear(b.pages)
		} else {
			if q.after != "" {
				page.Workspaces = append(b.projects.Workspaces, page.Workspaces...)
				page.Partial = page.Partial || b.projects.Partial
			}
			b.projects = page
			if !page.Truncated {
				visible := make(map[string]bool, len(page.Workspaces))
				for _, project := range page.Workspaces {
					visible[project.Workspace] = true
				}
				for scope := range b.pages {
					if !visible[scope.workspace] {
						delete(b.pages, scope)
					}
				}
			}
		}
	} else {
		prev := b.pages[q.scope]
		if q.after != "" && q.after != prev.NextAfterID {
			d.note = m.ui().text("会话列表已变化，按 R 重读", "Session list changed. R reload.")
			return nil
		}
		page := msg.page
		if msg.err != nil || !b.matchesProject(q, page.Sessions) {
			b.invalidate(q.scope.workspace)
			d.note = m.ui().text("会话目录或项目身份不可用，按 R 重读", "Directory or project identity unavailable. R reload.")
		} else {
			if q.after != "" {
				page.Sessions = append(prev.Sessions, page.Sessions...)
				page.Partial = page.Partial || prev.Partial
			}
			b.pages[q.scope] = page
			// A restore or archive in another client can move the same tree
			// into the opposite index while this directory remains open.
			other := sessionScope{q.scope.workspace, !q.scope.archived}
			if old, ok := b.pages[other]; ok {
				old.Sessions = slices.DeleteFunc(old.Sessions, func(r localipc.SessionSummary) bool {
					_, found := slices.BinarySearchFunc(page.Sessions, r.TreeID, sessionByID)
					return found
				})
				b.pages[other] = old
			}
		}
	}
	if msg.err != nil {
		d.note = m.ui().text("目录读取失败 · 按 R 重读", "Directory read failed · R reload")
	}
	m.filterSessionDirectory()
	if i := slices.IndexFunc(d.rows, func(r sessionEntry) bool {
		return r.TreeID == selected.TreeID && r.workspace == selected.workspace
	}); i >= 0 {
		d.focus = i
	}
	return nil
}
