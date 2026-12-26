package tui

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type terminalWrite struct {
	receipt                 coreclient.RootWorktreeReceipt
	project, id, name, head string
	base                    localipc.RootWorktreeBranch
	target                  localipc.WorkspaceSummary
	job                     *terminalWriteJob
}

type terminalWriteJob struct {
	client   *coreclient.Client
	checking bool
}

type terminalWriteMsg struct {
	write   *terminalWrite
	job     *terminalWriteJob
	receipt coreclient.RootWorktreeReceipt
	created localipc.RootWorktreeCreated
	err     error
}

func (w *terminalWrite) label(lang uiLanguage) string {
	tr := lang.text
	if w.receipt.Key().Method == localipc.RootWorktreeClean {
		return tr("清理 · ", "Remove · ") + w.target.Branch
	}
	return tr("创建 · ", "Create · ") + cmp.Or(w.name, "work")
}

func (w *terminalWrite) description(lang uiLanguage) string {
	tr := lang.text
	key := w.receipt.Key()
	lines := []string{w.label(lang), tr("项目 ", "Project ") + w.project, tr("工作树 ", "Worktree ") + w.id}
	if key.Method == localipc.RootWorktreeClean {
		lines = append(lines, tr("原目录 ", "Original directory ")+w.target.Workspace, tr("提交 ", "Commit ")+w.head, tr("核实原目录和 Git 登记是否都已移除，分支与会话历史应保留。", "Check that the original directory and Git registration are gone. The branch and session history should remain."))
	} else {
		lines = append(lines, tr("基准 ", "Base ")+w.base.Ref, w.base.OID, tr("核实 starscode/ 分支、原工作树 ID、独立目录和 Git 登记，勿重复创建。", "Verify the starscode/ branch, original worktree ID, directory and Git registration. Do not create it again."))
	}
	lines = append(lines, tr("原实例 ", "Original instance ")+key.OriginInstance, tr("请求 ", "Request ")+key.RequestID, tr("方法 ", "Method ")+key.Method)
	return strings.Join(lines, "\n")
}

func (p *terminalPanel) showReceipts() {
	p.stopRead()
	p.mode, p.note, p.focus, p.scroll, p.detail, p.watching = "receipts", "", 0, 0, false, nil
	p.trees = terminalTrees{}
}

func (m *coreModel) submitTreeChange(w *terminalWrite, params any) tea.Cmd {
	p := m.terminal.panel
	attempt, err := m.client.PrepareRootWorktreeChange(params)
	if err != nil {
		p.note = m.ui().text("请求或授权无效，未提交", "Request or permissions invalid. Nothing submitted.")
		return nil
	}
	w.receipt = attempt.Receipt()
	if problem := m.treeWriteBlock(w.project, w.receipt.Key().Method); problem != "" {
		p.note = problem
		return nil
	}
	m.terminal.pending = append(m.terminal.pending, w)
	p.showReceipts()
	p.focus = len(m.terminal.pending) - 1
	return m.runTreeChange(w, attempt)
}

func (m *coreModel) runTreeChange(w *terminalWrite, attempt *coreclient.RootWorktreeChange) tea.Cmd {
	tr := m.ui().text
	p := m.terminal.panel
	job := &terminalWriteJob{client: m.client, checking: attempt == nil}
	w.job, p.watching = job, job
	p.note = tr("正在提交一次，离开后请按 U 核实原请求", "Submitting once. If you leave, use U to verify the original request.")
	if job.checking {
		p.note = tr("只查原回执，不会重发", "Checking the original receipt only. No resend.")
	}
	receipt, life := w.receipt, m.ctx
	return func() tea.Msg {
		ctx, stop := context.WithTimeout(life, 60*time.Second)
		defer stop()
		msg := terminalWriteMsg{write: w, job: job, receipt: receipt}
		if job.checking {
			msg.created, msg.err = receipt.Check(ctx, job.client)
		} else {
			msg.created, msg.err = attempt.WriteOnce(ctx)
		}
		return msg
	}
}

func (p *terminalPanel) matchedReceipt(m *coreModel, w *terminalWrite) bool {
	return p != nil && p.mode == "receipts" && p.current(m) && p.focus < len(m.terminal.pending) &&
		m.terminal.pending[p.focus] == w && w.receipt.CanCheck(m.client)
}

func (m *coreModel) receiveTerminalWrite(msg terminalWriteMsg) tea.Cmd {
	tr := m.ui().text
	w, job := msg.write, msg.job
	if job == nil || w.job != job || !slices.Contains(m.terminal.pending, w) {
		return nil
	}
	w.job = nil
	p := m.terminal.panel
	// Leaving the receipt, closing the panel or switching clients can only
	// end this wait. They never settle a request or update a new visit.
	if !p.matchedReceipt(m, w) || p.watching != job || job.client != m.client || msg.receipt != w.receipt {
		return nil
	}
	p.watching = nil
	code := coreErrorCode(msg.err)
	if msg.err != nil && (code == "" || code == localipc.CodeRunUnresolved) {
		p.note = tr("结果未知，分支或目录可能已变 · 仍锁定原请求，R 查回执，勿重发", "Outcome unknown. Request locked. R checks receipt. Do not resend. Branch or directory may have changed.")
		return nil
	}
	note := ""
	clean := w.receipt.Key().Method == localipc.RootWorktreeClean
	switch {
	case msg.err != nil:
		note = p.lang.terminalTreeProblem(msg.err)
	case clean:
		note = tr("工作树已清理，保留分支与只读会话历史", "Worktree removed. Branch and read-only session history kept.")
	default:
		note = tr("工作树已创建 · ", "Worktree created · ") + starText(msg.created.Branch) + tr(" · Esc 查看并切换", " · Esc view and switch")
	}
	m.finishTreeChange(w, clean && (msg.err == nil || code == localipc.CodeWorktreeCleaned), note)
	return nil
}

func (m *coreModel) finishTreeChange(w *terminalWrite, cleaned bool, note string) {
	t := &m.terminal
	t.pending = slices.DeleteFunc(t.pending, func(v *terminalWrite) bool { return v == w })
	if cleaned {
		m.markTreeCleaned(w.target)
	}
	p := t.panel
	p.focus, p.note, p.detail, p.scroll = max(0, min(p.focus, len(t.pending)-1)), note, false, 0
	p.watching = nil
}

func (p *terminalPanel) receiptKey(m *coreModel, key string) tea.Cmd {
	tr := p.lang.text
	if p.focus >= len(m.terminal.pending) {
		return nil
	}
	w := m.terminal.pending[p.focus]
	if key == "enter" {
		p.watching, p.note = nil, ""
		p.detail, p.scroll = true, 0
		return nil
	}
	if !p.matchedReceipt(m, w) || w.job != nil {
		return nil
	}
	switch key {
	case "r":
		return m.runTreeChange(w, nil)
	case "m", "n":
		done := key == "m"
		verdict := tr("已逐项确认未执行，也没有遗留副作用", "I verified that this did not run and left no side effects")
		if done {
			verdict = tr("已逐项确认本次操作完成", "I verified that this operation completed")
		}
		p.review(tr("人工核实 · ", "Manual verification · ")+verdict, w.description(p.lang)+"\n"+verdict+tr("。仅解除这一笔锁定，不会发请求。结果仍不确定时请按 Esc 保留。", ". Unlock this request only. No request will be sent. If unsure, press Esc to keep it locked."),
			func(p *terminalPanel, m *coreModel) tea.Cmd {
				if !p.matchedReceipt(m, w) || w.job != nil {
					p.note = tr("原请求或权限已变化，未解锁", "Original request or permissions changed. Still locked.")
					return nil
				}
				m.finishTreeChange(w, done && w.receipt.Key().Method == localipc.RootWorktreeClean, tr("已按人工核实解除这一笔锁定，未重发", "Unlocked this request after manual verification. No resend."))
				return nil
			})
	}
	return nil
}

func (p *terminalPanel) receiptScreen(m *coreModel) terminalScreen {
	tr := p.lang.text
	s := terminalScreen{title: tr("工作树 · 原请求核实", "Worktrees · Verify original request"), scope: tr("跨项目 · 只核实所选的一笔", "All projects · Verify only the selected request"), empty: cmp.Or(p.note, tr("没有待核实的工作树请求", "No worktree requests to verify")) + tr("\nEsc 返回工作树列表", "\nEsc back to worktrees"),
		hints: tr("Enter 详情  R 查回执  M 已核实完成  N 已核实未执行", "Enter details  R receipt  M verified complete  N verified not run")}
	for _, w := range m.terminal.pending {
		state := tr("待核实", "Unverified")
		if w.job != nil {
			state = tr("等待中", "Waiting")
		}
		label := fmt.Sprintf("%s · %s · %s · %s", state, w.label(p.lang), w.project, w.id)
		s.rows = append(s.rows, inspectItem{label: label, body: w.description(p.lang)})
	}
	return s
}
