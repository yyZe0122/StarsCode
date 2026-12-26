package tui

import (
	"cmp"
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Only cursor positions survive a page change. Back never restores a cached
// body, and one new request pointer identifies each visit to the same page.
type inspectQuery struct {
	lang                              uiLanguage
	method, task, run, section, entry string
	head, admission, offset           int64
	before                            bool
	bytes                             int
}

type inspectPlace struct {
	inspectQuery
	previous []int64
	focus    int
	focusID  string
	parent   *inspectPlace
}

type inspectItem struct {
	label, body string
	open        *inspectQuery
	run         string
	admission   int64
}

type inspectPage struct {
	title, note, empty string
	details            []string
	items              []inspectItem
	first, last, next  int64
	full               bool
}

type starInspector struct {
	key string
	inspectPlace
	page     inspectPage
	stop     context.CancelFunc
	problem  string
	expanded bool
	scroll   int
	width    int
	lines    []string
}

type starInspectMsg struct {
	target *starInspector
	head   int64
	page   inspectPage
	err    error
}

func (w *starsWatch) clearInspect(reason string) {
	if p := w.inspect; p != nil {
		if p.stop != nil {
			p.stop()
		}
		*p = starInspector{key: p.key, problem: reason}
		if reason == "" {
			w.inspect = nil
		}
	}
}

func (m *coreModel) openStarInspect(key string) tea.Cmd {
	if !m.starsGraphCurrent() {
		return nil
	}
	w := m.stars.watch
	v := w.snapshot
	g := v.Items["graph"].Graph
	n := v.Items["node/"+g.Nodes[w.focus].NodeID].Node
	q := inspectQuery{head: v.HeadSeq}
	key = strings.ToUpper(key)
	switch key {
	case "H":
		q.method, q.task, q.run, q.admission = localipc.TaskHistory, n.TaskID, n.RunID, n.AdmissionSeq
	case "U":
		star := v.Items["node/"+g.StarID()].Node
		q.method, q.run = localipc.TurnUsage, cmp.Or(n.RunID, v.Items["state"].State.RunID, star.RunID)
		if q.run == star.RunID {
			q.admission = star.AdmissionSeq
		}
	case "D":
		q.method = localipc.WorkspaceDiff
	case "B":
		q.method, q.section = localipc.ReadTaskNotebook, "requirements"
	}
	m.motion.openPanel()
	m.stars.note = ""
	return m.readStarInspect(key, inspectPlace{inspectQuery: q}, true)
}

func (m *coreModel) readStarInspect(key string, place inspectPlace, fresh bool) tea.Cmd {
	w := m.stars.watch
	w.clearInspect("")
	p := &starInspector{key: key, inspectPlace: place}
	w.inspect = p
	c, v, row := w.client, w.snapshot, w.row
	if !m.starsGraphCurrent() || !c.Negotiated().Allows(localipc.WorkflowView) || !c.Negotiated().Allows(p.method) {
		p.problem = "当前连接或模式无此读取权限"
		if p.method == localipc.WorkspaceDiff {
			p.problem += " · 目录差异需要持久模式和 inspection"
		}
		if p.method == localipc.TurnUsage {
			p.problem += " · 逐轮用量需要 core 和 profiles"
		}
		return nil
	}
	if p.method == localipc.TaskHistory && (p.task == "" || fresh && (p.admission == 0 || p.run == "")) {
		p.problem = "节点尚无可查的执行"
		return nil
	}
	if p.method == localipc.TurnUsage && p.run == "" {
		p.problem = "尚无可查的轮次"
		return nil
	}
	q := place.inspectQuery
	ctx, stop := context.WithCancel(w.ctx)
	p.stop = stop
	return func() tea.Msg {
		defer stop()
		msg := starInspectMsg{target: p}
		// Ordinary output can advance the physical head between graph
		// changes. Pin it once per visit, never combine two graph versions.
		if fresh && q.method != localipc.WorkspaceDiff && v.Items["state"].State.RunID != "" {
			r, err := c.WorkflowView(ctx, localipc.WorkflowViewParams{Workspace: row.Workspace, TreeID: row.TreeID})
			if err != nil {
				msg.err = err
				return msg
			}
			if r.WorkflowView.TreeID != row.TreeID || r.WorkflowView.StateSeq != v.StateSeq || r.WorkflowView.HeadSeq < v.HeadSeq {
				msg.err = localipc.Error{Code: "head_conflict"}
				return msg
			}
			q.head = r.WorkflowView.HeadSeq
		}
		msg.head = q.head
		msg.page, msg.err = q.read(ctx, c, row.Workspace, v)
		return msg
	}
}

func (q inspectQuery) read(ctx context.Context, c *coreclient.Client, workspace string, v coreclient.WorkflowSnapshot) (inspectPage, error) {
	switch q.method {
	case localipc.TaskHistory:
		return q.history(ctx, c, workspace, v)
	case localipc.HistoryInputRead:
		return q.input(ctx, c, workspace, v.TreeID)
	case localipc.TurnUsage:
		return q.usage(ctx, c, workspace, v)
	case localipc.RootTurns:
		return q.turns(ctx, c, workspace, v.TreeID)
	case localipc.ReadTaskNotebook:
		return q.notebook(ctx, c, workspace, v.TreeID)
	case localipc.TurnDiff, localipc.WorkspaceDiff:
		return q.diff(ctx, c, workspace, v.TreeID)
	}
	return inspectPage{}, localipc.Error{Code: "unsupported_command"}
}

func (m *coreModel) receiveStarInspect(msg starInspectMsg) {
	w, p := m.stars.watch, msg.target
	if w == nil || w.inspect != p || p.stop == nil || !m.starsGraphCurrent() {
		return
	}
	p.stop = nil
	if msg.err != nil {
		e, _ := msg.err.(localipc.Error)
		switch e.Code {
		case "head_conflict", "invalid_cursor":
			p.problem = "树头或游标已变化，返回执行图按 R 重新核实"
		case "diff_stale":
			p.problem = "文件清单已变化，按 R 重读"
		case "not_git_root":
			p.problem = "所选工作目录不是 Git 工作树根目录"
		case "unsafe_repository":
			p.problem = "仓库未通过安全检查，无法读取差异"
		case "run_unresolved", "checkpoint_unavailable":
			p.problem = "轮次未结算或检查点不可用"
		case "unsupported_command", "not_found":
			p.problem = "授权或记录不可用，请返回执行图重新核实"
		default:
			p.problem = "读取失败，按 R 重读或 Esc 返回"
		}
		return
	}
	p.page, p.head = msg.page, msg.head
	p.focus = min(p.focus, max(0, len(p.page.items)-1))
	if p.focusID != "" {
		i := slices.IndexFunc(p.page.items, func(item inspectItem) bool { return item.open != nil && item.open.entry == p.focusID })
		p.focus = max(0, i)
	}
	p.expanded = p.page.full
}

func (m *coreModel) starInspectKey(key string) tea.Cmd {
	w := m.stars.watch
	p := w.inspect
	switch key {
	case "esc", "left":
		m.motion.openPanel()
		if p.expanded && !p.page.full {
			p.expanded, p.lines, p.scroll = false, nil, 0
		} else if p.parent != nil && m.starsGraphCurrent() {
			return m.readStarInspect(p.key, *p.parent, false)
		} else {
			w.clearInspect("")
		}
		return nil
	case "r", "R":
		if !m.starsGraphCurrent() {
			return m.openStarsTask(w.row)
		}
		return m.openStarInspect(p.key)
	}
	if !m.starsGraphCurrent() || p.stop != nil {
		return nil
	}
	if p.problem != "" || len(p.page.items) == 0 {
		lines := m.starsWrap(cmp.Or(p.problem, p.page.empty))
		p.scroll = starsMove(key, p.scroll, max(1, len(lines)-m.starsPage()+1), m.starsPage())
		// Turn snapshots have a separate grant from workspace inspection.
		if p.problem != "" && (p.method != localipc.WorkspaceDiff || key != "tab" && key != "shift+tab") {
			return nil
		}
	}
	at := p.inspectPlace
	var item inspectItem
	if len(p.page.items) > 0 {
		item = p.page.items[p.focus]
	}
	open := func(q inspectQuery) tea.Cmd {
		m.motion.openPanel()
		q.head = p.head
		at.focusID = q.entry
		return m.readStarInspect(p.key, inspectPlace{inspectQuery: q, parent: &at}, false)
	}
	switch key {
	case "enter", "right":
		if p.expanded || len(p.page.items) == 0 {
			return nil
		}
		if item.open != nil {
			return open(*item.open)
		}
		m.motion.openPanel()
		p.expanded, p.scroll = true, 0
	case "u", "U":
		if p.method == localipc.TaskHistory && item.run != "" {
			return open(inspectQuery{method: localipc.TurnUsage, run: item.run})
		}
	case "tab", "shift+tab":
		switch p.method {
		case localipc.TaskHistory:
			if p.admission == 0 {
				if item.admission != 0 {
					return open(inspectQuery{method: p.method, task: p.task, run: item.run, admission: item.admission})
				}
				return nil
			}
			if p.parent != nil && p.parent.method == p.method && p.parent.task == p.task && p.parent.admission == 0 {
				return m.readStarInspect(p.key, *p.parent, false)
			}
			return m.readStarInspect(p.key, inspectPlace{inspectQuery: inspectQuery{method: p.method, task: p.task, head: p.head}, parent: p.parent}, false)
		case localipc.TurnUsage, localipc.WorkspaceDiff, localipc.TurnDiff:
			if p.parent != nil && p.parent.method == localipc.RootTurns {
				return m.readStarInspect(p.key, *p.parent, false)
			}
			target := localipc.TurnUsage
			if p.method != localipc.TurnUsage {
				if !m.client.Negotiated().Allows(localipc.TurnDiff) {
					return nil
				}
				target = localipc.TurnDiff
			}
			return open(inspectQuery{method: localipc.RootTurns, section: target})
		case localipc.ReadTaskNotebook:
			at.section = inspectSection(p.section, key == "shift+tab")
			at.focus, at.previous, at.offset = 0, nil, 0
			return m.readStarInspect(p.key, at, false)
		}
	case "[", "]":
		if !at.movePage(p.page, key == "]") {
			return nil
		}
		return m.readStarInspect(p.key, at, false)
	default:
		if p.expanded {
			n := len(p.bodyLines(m.width))
			p.scroll = starsMove(key, min(p.scroll, max(0, n-m.starsPage())), max(1, n-m.starsPage()+1), m.starsPage())
		} else {
			p.focus = starsMove(key, p.focus, len(p.page.items), m.starsPage())
		}
	}
	return nil
}

func (at *inspectPlace) movePage(page inspectPage, next bool) bool {
	at.focus, at.focusID = 0, ""
	if at.method == localipc.TaskHistory {
		if next && page.last < at.head && page.last > 0 {
			at.offset, at.before = page.last, false
			return true
		}
		if !next && page.first > max(1, at.admission) {
			at.offset, at.before = page.first, true
			return true
		}
		return false
	}
	if next && page.next > 0 {
		at.previous = append(at.previous, at.offset)
		at.offset = page.next
		return true
	}
	if !next && len(at.previous) > 0 {
		i := len(at.previous) - 1
		at.offset, at.previous = at.previous[i], at.previous[:i]
		return true
	}
	return false
}
