package tui

import (
	"context"
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// A pinned turn may have a different current recipient. Neither a new
// connection to the same instance nor a new visit owns the old results.
type reviewTarget struct {
	client                                         *coreclient.Client
	stream                                         *coreStream
	workspace, instance, latest, handoff, archived string
	turn                                           coreRunView
	start                                          int64
	selection, recipient                           localipc.HandoffSelection
	profiles                                       bool
}

func (m *coreModel) reviewTarget() reviewTarget {
	h := m.client.Negotiated()
	return reviewTarget{
		client: m.client, stream: m.stream, workspace: m.cfg.Workspace, instance: h.InstanceID,
		turn: m.turnView(), start: m.root.StartSeq, selection: m.root.Selection, archived: m.root.ArchivedAt,
		latest: m.binding.runID, recipient: m.binding.selection, handoff: m.binding.handoffState,
		profiles: h.Supports(localipc.GroupProfiles),
	}
}

// Reuse cursor, focus and text layout only. There is no workflow snapshot,
// graph subscription or workflow capability on this path.
type coreReview struct {
	starInspector
	target reviewTarget
	patch  inspectPatch
	rows   []reviewLine
	quote  *reviewQuote
	note   string
}

type coreReviewMsg struct {
	target *coreReview
	page   inspectPage
	patch  inspectPatch
	quote  *reviewQuote
	err    error
}

func (m *coreModel) closeReview() {
	if p := m.review; p != nil {
		if p.stop != nil {
			p.stop()
		}
		m.review = nil
	}
}

func (p *coreReview) current(m *coreModel) bool {
	return p == m.review && p.target == m.reviewTarget() && !m.client.Disconnected() &&
		m.client.Negotiated().Supports(localipc.GroupCore) && m.phase == coreReady &&
		m.draftKey == p.target.turn.TreeID && m.root.TreeKind != localipc.TreeKindWorkflow &&
		(m.root.TreeID != "" || m.blankStarDraft()) &&
		!m.treeSync.selection && m.root.HeadSeq >= p.head
}

func (p *coreReview) allowed(m *coreModel) bool {
	h := m.client.Negotiated()
	if !h.Allows(p.method) {
		return false
	}
	switch p.method {
	case localipc.WorkspaceDiff, localipc.WorkspaceGitSummary:
		return m.cfg.Persistent && m.terminalWorkspaceBlock(p.target.workspace) == ""
	case localipc.TurnDiff:
		return m.cfg.Persistent
	case localipc.RootTurns:
		return h.Allows(p.section)
	}
	return true
}

const (
	reviewExpired         = "连接、权限或会话已变化，已清除审阅内容。Esc 返回后重新打开"
	reviewNotebookChanged = "会话进度已更新，R 从当前分区首页重新核对"
)

// Keep the panel modal when a read expires, so the next key cannot reach
// the composer. The notebook is a projection for the current binding only.
func (m *coreModel) syncReview() {
	p := m.review
	if p == nil || p.problem == reviewExpired {
		return
	}
	switch {
	case !p.current(m) || p.problem == "" && !p.allowed(m):
		if p.stop != nil {
			p.stop()
		}
		*p = coreReview{starInspector: starInspector{problem: reviewExpired}}
	case p.method == localipc.ReadTaskNotebook && p.head != m.root.HeadSeq && p.problem == "":
		p.failReview(reviewNotebookChanged)
	}
}

func (m *coreModel) openReview(key string) tea.Cmd {
	if m.root.TreeKind == localipc.TreeKindWorkflow {
		m.selectionNotice(m.ui().starsReadOnly())
		return nil
	}
	q := inspectQuery{head: m.root.HeadSeq}
	switch key {
	case "h":
		q.method, q.task = localipc.TaskHistory, m.root.TreeID
		if m.panelMode == coreTasksPanel && m.tasks.focus != "" {
			if _, ok := m.tasks.position[m.tasks.focus]; !ok {
				m.selectionNotice(m.ui().text("请重新选择任务", "Reselect a task."))
				return nil
			}
			q.task = m.tasks.focus
		}
	case "b":
		q.method, q.section = localipc.ReadTaskNotebook, "requirements"
	case "r":
		q.method, q.run, q.admission = localipc.TurnRules, m.root.RunID, m.root.StartSeq
	case "d":
		q.method, q.section = localipc.WorkspaceDiff, "."
	default:
		return nil
	}
	if key != "d" && (m.root.TreeID == "" || m.root.RunID == "" || q.head == 0) {
		m.selectionNotice(m.ui().text("请先打开普通会话。空白草稿可按 D 查看项目改动", "Open a chat first. In a blank draft, D shows project changes."))
		return nil
	}
	m.confirm = coreRunView{}
	return m.readReview(key, inspectPlace{inspectQuery: q})
}

func (m *coreModel) readReview(key string, at inspectPlace) tea.Cmd {
	m.closeReview()
	at.lang = m.ui()
	m.motion.openPanel()
	p := &coreReview{starInspector: starInspector{key: key, inspectPlace: at}, target: m.reviewTarget()}
	m.review = p
	if !p.current(m) {
		m.syncReview()
		return nil
	}
	if !p.allowed(m) {
		p.problem = m.ui().text("当前连接未获此读取权限", "Read permission unavailable.")
		switch p.method {
		case localipc.WorkspaceDiff, localipc.WorkspaceGitSummary:
			p.problem = m.ui().text("项目 Git 改动需要持久模式、可用工作树和 inspection 权限", "Project Git changes require persistent mode, an available worktree and inspection permission.")
		case localipc.TurnDiff:
			p.problem = m.ui().text("单轮差异需要持久模式和 core 权限", "Turn diff requires persistent mode and core permission.")
		}
		return nil
	}
	ctx, stop := context.WithTimeout(m.ctx, 35*time.Second)
	p.stop = stop
	target, q := p.target, at.inspectQuery
	return func() tea.Msg {
		defer stop()
		msg := coreReviewMsg{target: p}
		c, workspace, tree := target.client, target.workspace, target.turn.TreeID
		switch q.method {
		case localipc.TaskHistory:
			msg.page, msg.err = q.historyPage(ctx, c, workspace, tree, false)
		case localipc.HistoryInputRead:
			msg.page, msg.err = q.input(ctx, c, workspace, tree)
		case localipc.ReadTaskNotebook:
			msg.page, msg.err = q.notebook(ctx, c, workspace, tree)
			if q.section == "progress" {
				msg.page.title = q.lang.text("进度", "Progress")
			}
		case localipc.TurnRules:
			msg.page, msg.err = q.reviewRules(ctx, c, tree)
		case localipc.RootTurns:
			msg.page, msg.err = q.turns(ctx, c, workspace, tree)
			if q.section == localipc.TurnRules {
				msg.page.title = q.lang.text("选择轮次 · 规则来源", "Choose turn · Rule sources")
			}
		case localipc.WorkspaceGitSummary:
			msg.page, msg.err = q.lang.reviewRepositories(ctx, c, workspace)
		case localipc.WorkspaceDiff:
			msg.page, msg.patch, msg.err = q.reviewWorkspace(ctx, c, workspace)
		case localipc.TurnDiff:
			msg.page, msg.err = q.diff(ctx, c, workspace, tree)
		}
		return msg
	}
}

func (p *coreReview) failReview(problem string) {
	if p.stop != nil {
		p.stop()
	}
	*p = coreReview{target: p.target, starInspector: starInspector{key: p.key, inspectPlace: p.inspectPlace, problem: problem}}
}

func (m *coreModel) receiveReview(msg coreReviewMsg) tea.Cmd {
	m.syncReview()
	p := m.review
	if p == nil || msg.target != p || p.stop == nil || p.quote != msg.quote {
		return nil
	}
	p.stop = nil
	if msg.err != nil {
		p.failReview(m.ui().reviewProblem(p.method, msg.err))
		return nil
	}
	if msg.quote != nil {
		m.finishReviewQuote(p, msg.quote)
		return nil
	}
	p.page, p.patch = msg.page, msg.patch
	if p.patch.text != "" {
		p.showReviewPatch()
	}
	p.focus = min(p.focus, max(0, len(p.page.items)-1))
	if p.focusID != "" {
		i := slices.IndexFunc(p.page.items, func(item inspectItem) bool { return item.open != nil && item.open.entry == p.focusID })
		p.focus = max(0, i)
		if i < 0 {
			p.focusID, p.note = "", m.ui().text("原条目已变化，请重新选择文件", "Entry changed. Select the file again.")
		}
	}
	p.expanded = p.page.full
	return nil
}

func (l uiLanguage) reviewProblem(method string, err error) string {
	switch coreErrorCode(err) {
	case localipc.CodeHeadConflict:
		return l.text("树头已变，原页不可用。R 重新核对", "Tree head changed. Page expired. R recheck.")
	case localipc.CodeDiffStale:
		return l.text("文件、分组或补丁已变化，未引用。R 重读清单", "File, group or patch changed. Nothing quoted. R reload.")
	case localipc.CodeNotGitRoot:
		return l.text("请选择 Git 工作树根目录", "Choose the root of a Git worktree.")
	case localipc.CodeUnsafeRepository:
		return l.text("仓库未通过安全检查，无法读取改动", "Repository failed safety checks. Cannot read changes.")
	case localipc.CodeCheckpointUnavailable, localipc.CodeRunUnresolved, localipc.CodeRunBusy:
		return l.text("会话未空闲、轮次未结算或检查点不可用", "Session busy, turn unsettled or checkpoint unavailable.")
	case localipc.CodeUnsupportedCommand, localipc.CodePermissionDenied:
		return l.text("当前连接或权限不允许读取", "Connection or permissions do not allow reading.")
	}
	if method == localipc.HistoryInputRead {
		return l.text("输入分片缺失或字节位置不匹配，内容不完整。R 重查本片", "Missing chunk or wrong byte offset. Input incomplete. R reload chunk.")
	}
	return fmt.Sprintf(l.text("未能核对本页，记录可能不完整。R 重查 · %s", "Page unverified. Records may be incomplete. R recheck · %s"), method)
}
