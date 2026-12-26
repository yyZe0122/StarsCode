package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) terminalWorkspaceBlock(workspace string) string {
	for _, w := range m.terminal.pending {
		if sameStarsPath(workspace, w.target.Workspace) || strings.EqualFold(filepath.Base(workspace), "root-"+w.id) {
			return m.ui().text("工作树写入待核实 · F1 工作树 → U", "Worktree changes awaiting verification · F1 Worktrees → U")
		}
	}
	for path := range m.terminal.cleaned {
		if sameStarsPath(path, workspace) {
			return m.ui().text("工作树已清理，只能查看历史", "Worktree removed. History is read-only.")
		}
	}
	if m.sessionBook.cleaned(workspace) {
		return m.ui().text("工作树已清理，只能查看历史", "Worktree removed. History is read-only.")
	}
	return ""
}

func (m *coreModel) markTreeCleaned(w localipc.WorkspaceSummary) {
	w.WorktreeState = "cleaned"
	if m.terminal.cleaned == nil {
		m.terminal.cleaned = make(map[string]localipc.WorkspaceProject)
	}
	m.terminal.cleaned[w.Workspace] = w.WorkspaceProject
	b := &m.sessionBook
	b.invalidate(w.Workspace)
	for i, v := range b.projects.Workspaces {
		if v.WorktreeID == w.WorktreeID && v.WorkspaceKey == w.WorkspaceKey {
			b.projects.Workspaces[i].WorktreeState = "cleaned"
		}
	}
	if d := &m.stars.chains.dir; sameStarsPath(d.path, w.Workspace) {
		d.cleaned = true
	}
}

func (m *coreModel) treeWriteBlock(project, method string) string {
	tr := m.ui().text
	ack := m.client.Negotiated()
	if !m.readyToWrite() || m.client.Disconnected() || !m.cfg.Persistent || !ack.Allows(method) || !ack.Allows(localipc.GetCommandReceipt) {
		return tr("请核对持久 Core 权限并等当前请求结束", "Check persistent Core permissions and wait for the current request.")
	}
	for _, a := range m.terminal.pending {
		if sameStarsPath(a.project, project) {
			return tr("该项目有工作树请求待核实，按 U 查看", "Press U to verify this project’s pending worktree request.")
		}
	}
	if method == localipc.RootWorktreeClean && (!ack.Allows(localipc.ListSessions) || !ack.Allows(localipc.WorkspaceGitSummary) ||
		!ack.Allows(localipc.WorkspaceDiff) || !ack.Allows(localipc.RootWorktreeDiff)) {
		return tr("缺少会话或 Git 检查权限，不能清理", "Cannot remove. Session or Git inspection access missing.")
	}
	return ""
}

func (m *coreModel) locallyBusy(workspace string, trees []string) bool {
	if sameStarsPath(workspace, m.cfg.Workspace) && m.busy() {
		return true
	}
	if w := m.connect.pending; w != nil && w.target.ruleWorkspace != "" && sameStarsPath(w.target.ruleWorkspace, workspace) {
		return true
	}
	for _, a := range m.agentControl.pending {
		if sameStarsPath(a.workspace, workspace) {
			return true
		}
	}
	for _, a := range m.sessionBook.pending {
		if sameStarsPath(a.target.Workspace, workspace) {
			return true
		}
	}
	for _, a := range m.stars.pending {
		if sameStarsPath(a.row.Workspace, workspace) {
			return true
		}
	}
	for _, a := range m.stars.controls.pending {
		if sameStarsPath(a.workspace, workspace) {
			return true
		}
	}
	for _, a := range m.stars.chains.launches {
		if a.started.TreeID == "" && sameStarsPath(a.target.workspace, workspace) {
			return true
		}
	}
	if b := m.stars.chains.batch; b != nil && b.pending != nil && sameStarsPath(b.dir.path, workspace) {
		return true
	}
	if g := m.stars.chains.graph; g != nil && g.locked() && sameStarsPath(g.workspace, workspace) {
		return true
	}
	if a := m.starProfiles.pending; a != nil && sameStarsPath(a.workspace, workspace) {
		return true
	}
	for _, tree := range trees {
		if m.pendingHandoffs[tree] != nil {
			return true
		}
		for k, q := range m.questionGroups {
			if k.TreeID == tree && q.requestID != "" {
				return true
			}
		}
	}
	return false
}

func readTreeDiff(ctx context.Context, c *coreclient.Client, w localipc.WorkspaceSummary, lang uiLanguage) (localipc.RootWorktreeDiffPage, string) {
	d, err := c.RootWorktreeDiff(ctx, localipc.RootWorktreeDiffParams{WorktreeID: w.WorktreeID})
	if err != nil {
		return d, lang.terminalTreeProblem(err)
	}
	if d.WorktreeID != w.WorktreeID || d.BaseOID != w.BaseOID || d.Offset != 0 {
		return d, lang.terminalTreeChanged()
	}
	return d, ""
}

type terminalClean struct {
	head     string
	diff     localipc.RootWorktreeDiffPage
	sessions []string
}

// RootWorktreeDiff validates the registered checkout and compares to its
// original base. Committed work there is retained. Only WorkspaceDiff shows
// the index and uncommitted files that must block removal.
func readTerminalClean(ctx context.Context, c *coreclient.Client, refs localipc.RootWorktreeListing, w localipc.WorkspaceSummary, lang uiLanguage) (terminalClean, string) {
	tr := lang.text
	var v terminalClean
	head, problem := verifyTerminalTree(ctx, c, refs, w, lang)
	if problem != "" {
		return v, problem
	}
	v.head = head
	q := localipc.ListSessionsParams{Workspace: w.Workspace, Limit: localipc.WorkspaceIndexLimit}
	for {
		page, err := c.ListSessions(ctx, q)
		if err != nil || page.Partial {
			return v, tr("会话状态不完整，不能清理", "Cannot remove. Session status is incomplete.")
		}
		for _, s := range page.Sessions {
			if s.WorkspaceProject != w.WorkspaceProject {
				return v, lang.terminalTreeChanged()
			}
			switch s.State {
			case "completed", "failed", "cancelled":
				v.sessions = append(v.sessions, s.TreeID)
			default:
				return v, tr("工作树中有任务仍在运行、等待或未核实，不能清理", "Cannot remove. Tasks are running, waiting or unverified.")
			}
		}
		if !page.Truncated {
			break
		}
		q.AfterID = page.NextAfterID
	}
	summary, err := c.WorkspaceGitSummary(ctx, localipc.WorkspaceGitSummaryParams{Workspace: w.Workspace})
	if err != nil {
		return v, lang.terminalTreeProblem(err)
	}
	s := summary.WorkspaceGitSummary
	if s.HeadState != "branch" || s.Branch != w.Branch || s.ShortSHA == "" || !strings.HasPrefix(head, s.ShortSHA) {
		return v, lang.terminalTreeChanged()
	}
	if s.Incomplete {
		return v, tr("Git 状态不完整，不能安全清理", "Cannot safely remove. Git status is incomplete.")
	}
	// A clean parent can still hide an ignored repository, including its
	// only copy of the Git history. The parent branch cannot preserve it.
	if len(s.Subrepos) != 0 {
		return v, tr("发现独立子仓，删除目录可能丢失其历史。请先移走子仓", "Move the nested repository first. Removing the directory could erase its history.")
	}
	if s.Additions != 0 || s.Deletions != 0 || s.UntrackedCount != 0 {
		return v, tr("存在未提交改动或未跟踪文件，不能清理", "Cannot remove. Uncommitted changes or untracked files found.")
	}
	files, err := c.WorkspaceDiff(ctx, localipc.WorkspaceDiffParams{Workspace: w.Workspace})
	if err != nil {
		return v, lang.terminalTreeProblem(err)
	}
	d := files.WorkspaceDiff
	if d.Truncated || len(d.Staged)+len(d.Unstaged)+len(d.Untracked) != 0 {
		return v, tr("工作目录不干净或清单截断，不能清理", "Cannot remove. Working tree is dirty or the file list was truncated.")
	}
	v.diff, problem = readTreeDiff(ctx, c, w, lang)
	return v, problem
}

// Read once for the review and again after explicit confirmation. Core
// takes its own admission lock and checks leases, registration and Git at
// removal time. A changed comparison requires a new operator review.
func (p *terminalPanel) checkClean(m *coreModel, w localipc.WorkspaceSummary, prior *terminalClean) tea.Cmd {
	tr := p.lang.text
	refs, lang := p.trees.listing, p.lang
	if reason := m.terminalWorkspaceBlock(w.Workspace); reason != "" {
		p.note = reason
		return nil
	}
	if problem := m.treeWriteBlock(refs.ProjectRoot, localipc.RootWorktreeClean); problem != "" {
		p.note = problem
		return nil
	}
	return p.start(m, tr("核对工作树登记、活动任务与 Git 差异", "Checking registration, active tasks and Git changes"), func(ctx context.Context, c *coreclient.Client) terminalMsg {
		v, problem := readTerminalClean(ctx, c, refs, w, lang)
		if problem != "" {
			return terminalMsg{problem: problem}
		}
		if prior != nil && (prior.head != v.head || prior.diff.NextOffset != v.diff.NextOffset ||
			!slices.Equal(prior.diff.Entries, v.diff.Entries) || !slices.Equal(prior.sessions, v.sessions)) {
			return terminalMsg{problem: lang.terminalTreeChanged()}
		}
		return terminalMsg{apply: func(p *terminalPanel, m *coreModel) tea.Cmd {
			if m.locallyBusy(w.Workspace, v.sessions) {
				p.note = tr("此工作树仍有活动或待核实请求，不能清理", "Cannot remove. Requests are active or awaiting verification.")
				return nil
			}
			if prior != nil {
				return m.submitTreeChange(&terminalWrite{project: w.ProjectRoot, id: w.WorktreeID, target: w, head: v.head},
					localipc.RootWorktreeCleanParams{WorktreeID: w.WorktreeID})
			}
			lines := []string{tr("将移除 ", "Remove ") + w.Workspace, tr("项目 ", "Project ") + w.ProjectRoot, tr("分支 ", "Branch ") + w.Branch, tr("工作树 ", "Worktree ") + w.WorktreeID,
				tr("当前提交 ", "Current commit ") + v.head, tr("创建基准 ", "Original base ") + w.BaseRef, w.BaseOID,
				tr("未发现活动任务、未提交改动和未被忽略的未跟踪文件。", "No active tasks, uncommitted changes or non-ignored untracked files found."),
				tr("请先保存编辑内容。被忽略的文件也可能随目录删除，需要保留请先移走。", "Save your edits first. Ignored files may also be deleted with the directory. Move any files you want to keep."),
				tr("保留 Git 分支和会话历史，清理后的会话只能查看。", "Git branch and session history will be kept. Sessions become read-only."),
				fmt.Sprintf(tr("相对创建基准的差异 · 本页 %d 项", "Changes since original base · %d entries on this page"), len(v.diff.Entries))}
			if v.diff.NextOffset != 0 {
				lines = append(lines, tr("清单还有后续页，此处仅显示首页", "More entries exist. Only the first page is shown here."))
			}
			for _, e := range v.diff.Entries {
				lines = append(lines, starText(e.Status+" "+e.Path))
			}
			p.review(tr("安全清理工作树", "Remove worktree safely"), strings.Join(lines, "\n"), func(p *terminalPanel, m *coreModel) tea.Cmd { return p.checkClean(m, w, &v) })
			return nil
		}}
	})
}
