package tui

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (l uiLanguage) terminalTreeChanged() string {
	return l.text("项目、分支或工作树登记已变化，按 R 重新核对", "Project, branch or worktree registration changed. R rechecks.")
}

type terminalTrees struct {
	listing   localipc.RootWorktreeListing
	rows      []localipc.WorkspaceSummary
	selection int
	partial   bool
}

func terminalIndex(ctx context.Context, c *coreclient.Client) (localipc.ListWorkspacesResult, error) {
	var all localipc.ListWorkspacesResult
	q := localipc.ListWorkspacesParams{Limit: localipc.WorkspaceIndexLimit}
	for {
		page, err := c.ListWorkspaces(ctx, q)
		if err != nil {
			return localipc.ListWorkspacesResult{}, err
		}
		all.Workspaces = append(all.Workspaces, page.Workspaces...)
		all.Partial = all.Partial || page.Partial
		if !page.Truncated {
			return all, nil
		}
		q.AfterKey = page.NextAfterKey
	}
}

func (l uiLanguage) terminalTreeProblem(err error) string {
	tr := l.text
	switch coreErrorCode(err) {
	case "worktree_cleaned":
		return tr("工作树已被清理，只能查阅历史", "Worktree removed. History is read-only.")
	case "worktree_busy":
		return tr("有活动任务或待核实的请求，不能清理", "Cannot remove while tasks are active or requests need verification.")
	case "worktree_dirty":
		return tr("存在未提交、未跟踪或隐藏改动，不能清理", "Cannot remove. Uncommitted, untracked or hidden changes found.")
	case "worktree_no_branches":
		return tr("没有带提交的本地分支", "No local branches with commits.")
	case "worktree_base_changed":
		return tr("基准提交已变化，请重新选择", "Base commit changed. Select it again.")
	case "worktree_changed", "invalid_workspace", "diff_stale":
		return l.terminalTreeChanged()
	case "not_git_root", "unsafe_repository":
		return tr("需要可验证的 Git 项目主目录", "A verifiable Git project root is required.")
	case "git_unavailable", "git_failed":
		return tr("Git 不可用或查询失败，无法核实工作树", "Cannot verify worktree. Git is unavailable or the query failed.")
	case "cancelled":
		return tr("发送前取消，未提交", "Cancelled before sending. Nothing submitted.")
	case "core_closing", "idempotency_full":
		return tr("Core 暂无法接受新请求，未执行", "Core cannot accept requests right now. Nothing executed.")
	}
	return tr("无法核实工作树，请检查连接、权限和本地 Git 登记", "Cannot verify worktree. Check connection, permissions and local Git registration.")
}

func (p *terminalPanel) loadTrees(m *coreModel) tea.Cmd {
	tr := p.lang.text
	p.mode, p.focus, p.scroll, p.detail, p.watching = "worktree", 0, 0, false, nil
	p.trees = terminalTrees{}
	lang := p.lang
	host := p.target.workspace
	known := m.terminal.cleaned[host]
	return p.start(m, tr("核对项目与本地分支", "Checking project and local branches"), func(ctx context.Context, c *coreclient.Client) terminalMsg {
		index, err := terminalIndex(ctx, c)
		if err != nil {
			return terminalMsg{problem: lang.terminalTreeProblem(err)}
		}
		project := known
		for _, w := range index.Workspaces {
			if sameStarsPath(w.Workspace, host) {
				if project.ProjectID != "" && (w.ProjectID != project.ProjectID || w.WorktreeID != project.WorktreeID) {
					return terminalMsg{problem: lang.terminalTreeChanged()}
				}
				project = w.WorkspaceProject
			}
		}
		root := cmp.Or(project.ProjectRoot, host)
		if !sessionPathOK(root) {
			return terminalMsg{problem: tr("项目路径无法安全显示", "Cannot safely display project path.")}
		}
		refs, err := c.RootWorktreeBranches(ctx, localipc.RootWorktreeBranchesParams{ProjectRoot: root})
		if err != nil {
			return terminalMsg{problem: lang.terminalTreeProblem(err)}
		}
		if !sameStarsPath(root, refs.ProjectRoot) || project.ProjectID != "" && project.ProjectID != refs.ProjectID {
			return terminalMsg{problem: lang.terminalTreeChanged()}
		}
		// A main checkout without a session has no row in ListWorkspaces.
		main := localipc.WorkspaceSummary{Workspace: refs.ProjectRoot, WorkspaceKey: refs.ProjectID,
			WorkspaceProject: localipc.WorkspaceProject{ProjectRoot: refs.ProjectRoot, ProjectID: refs.ProjectID, Branch: strings.TrimPrefix(refs.HeadRef, "refs/heads/")}}
		trees := terminalTrees{listing: refs, rows: []localipc.WorkspaceSummary{main}, partial: index.Partial}
		for _, w := range index.Workspaces {
			if w.WorktreeID == "" || w.ProjectID != refs.ProjectID {
				continue
			}
			if !sameStarsPath(w.ProjectRoot, root) || !sessionPathOK(w.Workspace) || !safeTreeRef(w.Branch) || !safeTreeRef(w.BaseRef) {
				trees.partial = true
				continue
			}
			if sameStarsPath(w.Workspace, host) {
				trees.selection = len(trees.rows)
			}
			trees.rows = append(trees.rows, w)
		}
		return terminalMsg{apply: func(p *terminalPanel, m *coreModel) tea.Cmd {
			p.trees, p.focus = trees, trees.selection
			for _, w := range trees.rows {
				if w.WorktreeState == "cleaned" {
					m.markTreeCleaned(w)
				}
			}
			return nil
		}}
	})
}

func safeTreeRef(s string) bool { return !starUnsafe(s, false) && !starSensitive(s) }

func (p *terminalPanel) treeKey(m *coreModel, key string) tea.Cmd {
	tr := p.lang.text
	if p.mode == "receipts" {
		return p.receiptKey(m, key)
	}
	if key == "u" {
		p.showReceipts()
		return nil
	}
	t := &p.trees
	if p.mode == "branches" {
		if key == "enter" && p.focus < len(t.listing.Branches) {
			if !safeTreeRef(t.listing.Branches[p.focus].Ref) {
				p.note = tr("此分支名无法安全核对", "Cannot safely verify this branch name.")
				return nil
			}
			p.edit, p.note = tr("新分支名 · 可留空，Core 自动添加 starscode/ 前缀", "New branch name · Optional. Core adds the starscode/ prefix."), ""
		}
		return nil
	}
	if p.focus >= len(t.rows) {
		return nil
	}
	w := t.rows[p.focus]
	switch key {
	case "i":
		p.detail, p.scroll = true, 0
	case "enter":
		if reason := m.terminalWorkspaceBlock(w.Workspace); reason != "" {
			p.note = reason
			return nil
		}
		if w.WorktreeState == "cleaned" {
			p.note = tr("已清理，按 Ctrl+S 在会话目录查看历史", "Removed. Ctrl+S opens session history.")
			return nil
		}
		return p.switchTree(m, w)
	case "c":
		if problem := m.treeWriteBlock(t.listing.ProjectRoot, localipc.RootWorktreeCreate); problem != "" {
			p.note = problem
			return nil
		}
		t.selection = p.focus
		p.mode, p.note = "branches", ""
		p.focus = max(0, slices.IndexFunc(t.listing.Branches, func(b localipc.RootWorktreeBranch) bool { return b.Ref == t.listing.DefaultRef }))
	case "d":
		if w.WorktreeState != "active" || w.WorktreeID == "" {
			p.note = tr("仅可清理已登记的活动工作树", "Only registered active worktrees can be removed.")
			return nil
		}
		return p.checkClean(m, w, nil)
	}
	return nil
}

func sameTreeProject(a, b localipc.RootWorktreeListing) bool {
	return a.ProjectID == b.ProjectID && a.ProjectToken == b.ProjectToken && sameStarsPath(a.ProjectRoot, b.ProjectRoot)
}

// Repeat the index lookup before using a path from an earlier visit. A
// matching path alone cannot identify an existing registration.
func verifyTerminalTree(ctx context.Context, c *coreclient.Client, refs localipc.RootWorktreeListing, w localipc.WorkspaceSummary, lang uiLanguage) (string, string) {
	now, err := c.RootWorktreeBranches(ctx, localipc.RootWorktreeBranchesParams{ProjectRoot: refs.ProjectRoot})
	if err != nil {
		return "", lang.terminalTreeProblem(err)
	}
	if !sameTreeProject(refs, now) || w.ProjectID != now.ProjectID || !sameStarsPath(w.ProjectRoot, now.ProjectRoot) {
		return "", lang.terminalTreeChanged()
	}
	if w.WorktreeID == "" {
		if !sameStarsPath(w.Workspace, now.ProjectRoot) || refs.HeadRef != now.HeadRef || refs.HeadOID != now.HeadOID {
			return "", lang.terminalTreeChanged()
		}
		return now.HeadOID, ""
	}
	index, err := terminalIndex(ctx, c)
	if err != nil {
		return "", lang.terminalTreeProblem(err)
	}
	found := false
	for _, r := range index.Workspaces {
		if r.WorktreeID != w.WorktreeID && !sameStarsPath(r.Workspace, w.Workspace) {
			continue
		}
		if found || r.WorkspaceProject != w.WorkspaceProject || r.WorkspaceKey != w.WorkspaceKey || r.Workspace != w.Workspace || r.WorktreeState != "active" {
			return "", lang.terminalTreeChanged()
		}
		found = true
	}
	if found {
		for _, b := range now.Branches {
			if b.Ref == "refs/heads/"+w.Branch {
				return b.OID, ""
			}
		}
	}
	return "", lang.terminalTreeChanged()
}

func (p *terminalPanel) switchTree(m *coreModel, w localipc.WorkspaceSummary) tea.Cmd {
	tr := p.lang.text
	lang := p.lang
	refs := p.trees.listing
	if w.WorktreeID != "" && !m.client.Negotiated().Allows(localipc.RootWorktreeDiff) {
		p.note = tr("无法核对 Git 登记", "Cannot verify Git registration.")
		return nil
	}
	return p.start(m, tr("核对切换目标", "Checking target worktree"), func(ctx context.Context, c *coreclient.Client) terminalMsg {
		if _, problem := verifyTerminalTree(ctx, c, refs, w, lang); problem != "" {
			return terminalMsg{problem: problem}
		}
		if w.WorktreeID != "" {
			if _, problem := readTreeDiff(ctx, c, w, lang); problem != "" {
				return terminalMsg{problem: problem}
			}
		}
		return terminalMsg{apply: func(p *terminalPanel, m *coreModel) tea.Cmd {
			if reason := m.terminalWorkspaceBlock(w.Workspace); reason != "" {
				p.note = reason
				return nil
			}
			if m.work != nil || m.resume != nil {
				p.note = tr("请等待当前 Core 请求完成", "Wait for the current Core request to finish.")
				return nil
			}
			m.closeTerminal()
			return m.switchWorkspace(w.Workspace, CoreTarget{})
		}}
	})
}

func (p *terminalPanel) reviewCreate(m *coreModel) {
	tr := p.lang.text
	lang := p.lang
	refs := p.trees.listing
	base := refs.Branches[p.focus]
	name := strings.TrimSpace(p.editor.text)
	p.edit, p.editor, p.note = "", coreAnswerEditor{}, ""
	var id [16]byte
	rand.Read(id[:])
	req := localipc.RootWorktreeCreateParams{ProjectRoot: refs.ProjectRoot, ProjectToken: refs.ProjectToken, WorktreeID: fmt.Sprintf("%x", id),
		BaseRef: base.Ref, BaseOID: base.OID, Name: name}
	text := strings.Join([]string{tr("主目录 ", "Main directory ") + req.ProjectRoot, tr("基准 ", "Base ") + req.BaseRef, req.BaseOID, tr("名称 ", "Name ") + cmp.Or(name, "work"),
		fmt.Sprintf(tr("在本机创建独立检出 root-%s 和 starscode/ 分支。名称由 Core 规范化，重名会加序号。", "Create a local checkout root-%s and a starscode/ branch. Core normalizes names and numbers duplicates."), req.WorktreeID),
		tr("原目录未提交修改、草稿和附件不会带入。", "Uncommitted changes, drafts and attachments stay in the original directory.")}, "\n")
	p.review(tr("创建独立工作树", "Create worktree"), text, func(p *terminalPanel, m *coreModel) tea.Cmd {
		return p.start(m, tr("复核基准分支与提交", "Rechecking base branch and commit"), func(ctx context.Context, c *coreclient.Client) terminalMsg {
			now, err := c.RootWorktreeBranches(ctx, localipc.RootWorktreeBranchesParams{ProjectRoot: req.ProjectRoot})
			if err != nil {
				return terminalMsg{problem: lang.terminalTreeProblem(err)}
			}
			if !sameTreeProject(refs, now) || !slices.Contains(now.Branches, base) {
				return terminalMsg{problem: lang.terminalTreeChanged()}
			}
			return terminalMsg{apply: func(p *terminalPanel, m *coreModel) tea.Cmd {
				return m.submitTreeChange(&terminalWrite{project: req.ProjectRoot, id: req.WorktreeID, base: base, name: name}, req)
			}}
		})
	})
}

func (p *terminalPanel) treeScreen(m *coreModel) terminalScreen {
	tr := p.lang.text
	if p.mode == "receipts" {
		return p.receiptScreen(m)
	}
	t := &p.trees
	s := terminalScreen{title: tr("独立工作树", "Worktrees"), scope: t.listing.ProjectRoot, hints: tr("C 创建  Enter 切换  D 安全清理  I 详情  U 核实  R 重读", "C create  Enter switch  D safe removal  I details  U verify  R reload")}
	if n := len(m.terminal.pending); n > 0 {
		s.title += fmt.Sprintf(tr(" · U 待核实 %d", " · U verify %d pending"), n)
	}
	if p.mode == "branches" {
		s.title, s.hints = tr("选择本地基准分支", "Select a local base branch"), tr("Enter 输入新名称  R 重读", "Enter name  R reload")
		for _, b := range t.listing.Branches {
			s.rows = append(s.rows, inspectItem{label: strings.TrimPrefix(starText(b.Ref), "refs/heads/") + " · " + b.OID})
		}
		return s
	}
	if t.partial {
		s.title += tr(" · 索引不完整", " · Incomplete index")
	}
	for _, w := range t.rows {
		state := tr("主目录", "Main directory")
		if w.WorktreeID != "" {
			state = tr("独立", "Worktree")
		}
		if sameStarsPath(w.Workspace, m.cfg.Workspace) {
			state = tr("当前 · ", "Current · ") + state
		}
		if w.WorktreeState == "cleaned" || m.terminalWorkspaceBlock(w.Workspace) != "" {
			state += tr(" · 只读", " · Read-only")
		}
		label := state + " · " + cmp.Or(starText(w.Branch), tr("未绑定分支", "No branch")) + " · " + w.Workspace
		body := label + tr("\n项目 ", "\nProject ") + w.ProjectRoot
		if w.WorktreeID != "" {
			body += tr("\n工作树 ", "\nWorktree ") + w.WorktreeID + tr("\n创建基准 ", "\nOriginal base ") + w.BaseRef + "\n" + w.BaseOID
		}
		s.rows = append(s.rows, inspectItem{label: label, body: body})
	}
	return s
}
