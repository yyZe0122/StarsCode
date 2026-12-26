package tui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type starsWrite struct {
	row    localipc.WorkflowSessionSummary
	label  string
	params any
	query  localipc.GetCommandReceiptParams
	job    *starsWriteJob
}

type starsWriteJob struct {
	client *coreclient.Client
	epoch  uint64
	check  bool
}

type starsWriteMsg struct {
	write *starsWrite
	job   *starsWriteJob
	query localipc.GetCommandReceiptParams
	err   error
}

func (s *coreStars) locked(tree string) bool {
	return slices.ContainsFunc(s.pending, func(w *starsWrite) bool { return w.row.TreeID == tree })
}

func (m *coreModel) prepareStarsWrite(key string) {
	s, r := &m.stars, m.stars.current()
	if s.locked(r.TreeID) {
		s.note = "该任务有写入待核实，按 U 查看原请求"
		return
	}
	w := &starsWrite{row: r}
	switch key {
	case "p":
		switch r.Status {
		case "running", "waiting", "lost_run", "unknown":
			s.note = "须等轮次结束并核实状态后才能置顶"
			return
		}
		if r.ArchivedAt != "" {
			s.note = "请先恢复任务"
			return
		}
		w.label = "置顶"
		if r.PinnedAt != "" {
			w.label = "取消置顶"
		}
		w.params = localipc.SetRootPinnedParams{Workspace: r.Workspace, TreeID: r.TreeID, BaseHeadSeq: r.HeadSeq, Pinned: r.PinnedAt == ""}
		w.query.Method = localipc.SetRootPinned
	case "a":
		if r.View() == "active" {
			s.note = "仅已结束的任务可归档"
			return
		}
		w.label = "归档"
		if r.ArchivedAt != "" {
			w.label = "恢复"
		}
		w.params = localipc.SetRootArchivedParams{Workspace: r.Workspace, TreeID: r.TreeID, BaseHeadSeq: r.HeadSeq, Archived: r.ArchivedAt == ""}
		w.query.Method = localipc.SetRootArchived
	case "d", "delete":
		if r.View() != "archived" {
			s.note = "只能永久删除已归档任务"
			return
		}
		w.label = "永久删除"
		w.params = localipc.DeleteRootParams{Workspace: r.Workspace, TreeID: r.TreeID, BaseHeadSeq: r.HeadSeq}
		w.query.Method = localipc.DeleteRoot
	default:
		return
	}
	w.query.OriginInstance = m.client.Negotiated().InstanceID
	s.confirm, s.armed, s.scroll = w, false, 0
}

func (m *coreModel) starsWriteKey(key string) tea.Cmd {
	s := &m.stars
	switch key {
	case "esc":
		if s.confirm != nil {
			s.confirm = nil
		} else {
			s.receipt = nil
		}
		s.armed, s.scroll, s.note = false, 0, ""
		s.epoch++
		return nil
	case "up", "down", "pgup", "pgdown", "home", "end":
		s.scroll = starsMove(key, s.scroll, len(m.starsWriteLines()), m.starsPage())
		return nil
	}
	if w := s.confirm; w != nil {
		switch key {
		case "left":
			s.armed = false
		case "right":
			s.armed = true
		case "enter":
			if !s.armed {
				return nil
			}
			s.confirm, s.armed = nil, false
			if s.receipt == w {
				s.note = "已按人工核实解除本笔锁定，未重发"
				return m.settleStarsWrite(w)
			}
			r := s.current()
			if !m.starsRowReady() || r.TreeID != w.row.TreeID || r.Workspace != w.row.Workspace || r.HeadSeq != w.row.HeadSeq ||
				s.locked(r.TreeID) || m.client.Negotiated().InstanceID != w.query.OriginInstance || !m.client.Negotiated().Allows(w.query.Method) {
				s.note = "任务或授权已变化，请重新核实"
				return nil
			}
			if reason := m.terminalWorkspaceBlock(r.Workspace); reason != "" {
				s.note = reason
				return nil
			}
			s.pending = append(s.pending, w)
			return m.submitStarsWrite(w, false)
		}
		return nil
	}
	w := s.receipt
	switch key {
	case "tab", "shift+tab", "left", "right":
		step := 1
		if key == "shift+tab" || key == "left" {
			step = -1
		}
		s.epoch++
		i := slices.Index(s.pending, w)
		s.receipt, s.scroll, s.note = s.pending[(i+step+len(s.pending))%len(s.pending)], 0, ""
	case "r", "R":
		if w.job == nil {
			if m.client.Disconnected() {
				return m.reconnectStars()
			}
			return m.submitStarsWrite(w, true)
		}
	case "v", "V":
		if w.job == nil {
			s.confirm, s.armed, s.scroll = w, false, 0
		}
	}
	return nil
}

func (m *coreModel) submitStarsWrite(w *starsWrite, check bool) tea.Cmd {
	s := &m.stars
	job := &starsWriteJob{client: m.client, epoch: s.epoch, check: check}
	w.job = job
	s.note = "正在" + w.label
	if check {
		s.note = "正在查询原写入回执"
	}
	query, params := w.query, w.params
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 30*time.Second)
		defer cancel()
		msg := starsWriteMsg{write: w, job: job, query: query}
		if check {
			msg.err = job.client.CheckStarsSessionWrite(ctx, query)
		} else {
			msg.query, msg.err = job.client.ManageStarsSessionOnce(ctx, params)
		}
		return msg
	}
}

func (m *coreModel) receiveStarsWrite(msg starsWriteMsg) tea.Cmd {
	s, w, job := &m.stars, msg.write, msg.job
	if job == nil || w.job != job {
		return nil
	}
	w.job = nil
	if !job.check {
		w.query.RequestID = msg.query.RequestID
	}
	// Leaving the submitting view cannot accept a late success or rejection.
	// Retain its exact receipt key, even when the tree is no longer listed.
	if !s.open || job.client != m.client || job.epoch != s.epoch || msg.query != w.query ||
		job.check && s.receipt != w {
		return nil
	}
	code := coreErrorCode(msg.err)
	if msg.err != nil && (code == "" || code == localipc.CodeRunUnresolved) {
		s.note = "写入结果未知，按 U 核实原请求"
		if job.check {
			s.note = "原回执尚未核实，保持锁定"
		}
		if m.client.Disconnected() {
			return m.reconnectStars()
		}
		return nil
	}
	switch code {
	case "":
		s.note = w.label + "已确认"
	case "delete_incomplete":
		s.note = "删除清理未完成，请核实原任务"
	case "head_conflict", "session_archived", "not_archived", "not_found":
		s.note = "任务已变化，未执行" + w.label
	case "run_busy":
		s.note = "任务仍在执行，未提交更改"
	default:
		s.note = w.label + "未提交"
	}
	m.motion.result(msg.err == nil)
	return m.settleStarsWrite(w)
}

func (m *coreModel) settleStarsWrite(w *starsWrite) tea.Cmd {
	s := &m.stars
	s.pending = slices.DeleteFunc(s.pending, func(p *starsWrite) bool { return p == w })
	s.receipt, s.scroll = nil, 0
	if s.watch != nil {
		return nil
	}
	return m.loadStarsList(false)
}
