package tui

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (r sessionEntry) status(l uiLanguage) string {
	switch {
	case r.pending.ID != "":
		return l.taskStateName(r.pending.Kind) + " #" + starText(r.pending.ID)
	case r.failedTask != "":
		return l.text("子任务失败", "Subtask failed")
	case r.State == "unresolved":
		return l.text("失租待核实", "Lost lease · Verify")
	case r.State == "waiting":
		return l.text("待处理", "Pending")
	case r.WorktreeState == "cleaned":
		return l.text("工作树已清理", "Worktree cleaned")
	}
	return l.taskStateName(r.State)
}

func (r sessionEntry) matches(filter string, l uiLanguage) bool {
	if filter == "" {
		return true
	}
	for _, s := range []string{r.Title, r.workspace, r.Branch, r.TreeID, r.Agent, r.State, r.status(l), r.run, r.failedTask, r.pending.TaskID} {
		if strings.Contains(strings.ToLower(starText(s)), filter) {
			return true
		}
	}
	return false
}

func (m *coreModel) filterSessionDirectory() {
	b, d := &m.sessionBook, m.directory
	d.rows = nil
	filter := strings.ToLower(d.filter)
	add := func(r sessionEntry) {
		if r.matches(filter, m.ui()) {
			d.rows = append(d.rows, r)
		}
	}
	if !m.sessionOnline() {
		return
	}
	switch d.page {
	case sessionProjects:
		// Even an empty startup workspace may own an unsubmitted draft.
		projects := make(map[string]localipc.WorkspaceProject)
		projects[m.cfg.Workspace] = localipc.WorkspaceProject{}
		for path := range m.otherDrafts {
			projects[path] = localipc.WorkspaceProject{}
		}
		for _, w := range b.projects.Workspaces {
			if sessionPathOK(w.Workspace) {
				projects[w.Workspace] = w.WorkspaceProject
			}
		}
		for path, project := range projects {
			r := sessionEntry{workspace: path}
			r.WorkspaceProject, r.Title = project, filepath.Base(path)
			add(r)
		}
	case sessionReceipts, sessionCleanup:
		list := b.pending
		if d.page == sessionCleanup {
			list = b.cleanup
		}
		for _, w := range list {
			r := sessionEntry{workspace: w.target.Workspace, write: w}
			r.TreeID, r.HeadSeq, r.Title = w.target.TreeID, w.target.BaseHeadSeq, w.label
			add(r)
		}
	case sessionTodo, sessionFailures:
		m.sessionAttention(d.page, add)
	default:
		for _, s := range b.pages[d.scope()].Sessions {
			if s.TreeKind == localipc.TreeKindAgent {
				add(sessionEntry{workspace: d.workspace, SessionSummary: s})
			}
		}
	}
	if d.page != sessionReceipts && d.page != sessionCleanup {
		slices.SortStableFunc(d.rows, func(a, b sessionEntry) int {
			if a.workspace != b.workspace {
				return strings.Compare(a.workspace, b.workspace)
			}
			if a.PinnedAt != b.PinnedAt {
				return starsLatest(a.PinnedAt, b.PinnedAt)
			}
			return starsLatest(a.UpdatedAt, b.UpdatedAt)
		})
	}
	d.focus = max(0, min(d.focus, len(d.rows)-1))
}

// ListSessions supplies only the latest root status. Never infer a failure
// from a cancellation, an unresolved lease, or a failed read. Only the live
// synchronized tree can supply individual cards and failed subtasks.
func (m *coreModel) sessionAttention(page int, add func(sessionEntry)) {
	root := m.root
	live := m.phase == coreReady && m.stream != nil && root.RunID != "" && root.RunID == m.binding.runID &&
		root.TreeKind != localipc.TreeKindWorkflow && root.ArchivedAt == "" && !m.treeSync.needed && m.treeSync.ahead == nil
	current := sessionEntry{workspace: m.cfg.Workspace, run: root.RunID}
	current.Title = m.ui().text("当前会话", "Current session")
	for scope, result := range m.sessionBook.pages {
		if scope.archived {
			continue
		}
		for _, row := range result.Sessions {
			if row.TreeKind != localipc.TreeKindAgent || row.ArchivedAt != "" {
				continue
			}
			if row.TreeID == root.TreeID && scope.workspace == m.cfg.Workspace {
				if root.ArchivedAt != "" || root.HeadSeq > row.HeadSeq || live && root.HeadSeq == row.HeadSeq {
					current.SessionSummary = row
					continue
				}
				if row.HeadSeq > root.HeadSeq {
					live = false
				}
			}
			if page == sessionTodo && (row.State == "waiting" || row.State == "unresolved") ||
				page == sessionFailures && row.State == "failed" {
				add(sessionEntry{workspace: scope.workspace, SessionSummary: row})
			}
		}
	}
	if !live {
		return
	}
	current.TreeID, current.HeadSeq, current.State = root.TreeID, root.HeadSeq, root.State
	current.TreeKind, current.PinnedAt = localipc.TreeKindAgent, root.PinnedAt
	if page == sessionTodo {
		for _, item := range root.Pending {
			current.pending = item
			add(current)
		}
		return
	}
	if root.State == "failed" {
		add(current)
	}
	for _, task := range root.TreeState {
		if task.TaskID != root.TreeID && task.State == "failed" {
			current.failedTask = task.TaskID
			add(current)
		}
	}
}
