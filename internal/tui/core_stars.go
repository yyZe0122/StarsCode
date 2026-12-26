package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const (
	starsReadOnly    = "群星任务 · F4 查看进度，不能发送普通消息或交接"
	starsUnavailable = "Core 未授予 workflows，无法读取群星任务"
	starsOffline     = "连接已断开，按 R 重新连接"
)

var starsViews = [...]string{"active", "ended", "archived"}

// The Agent keeps its own stream, viewport, panels and composer. Only the
// selected Stars task has a graph subscription. Writes outlive both views.
type coreStars struct {
	controls               starControls
	chains                 starChains
	open                   bool
	client                 *coreclient.Client
	epoch                  uint64
	view                   int
	rows, shown            []localipc.WorkflowSessionSummary
	focus                  int
	selected, after        string
	partial, project, todo bool
	filter                 string
	search                 *coreAnswerEditor
	list                   *starsListRequest
	watch                  *starsWatch
	badge, note, problem   string
	help                   bool
	scroll                 int

	confirm, receipt *starsWrite
	armed            bool
	pending          []*starsWrite
}

func (m *coreModel) starsBadge() string {
	s := &m.stars
	pending := len(s.pending) + len(s.controls.pending) + s.chains.pendingCount()
	switch {
	case pending > 0:
		return fmt.Sprintf(m.ui().text("F4 群星 · 待核实 %d", "F4 Stars · Verify %d"), pending)
	case !m.client.Negotiated().Allows(localipc.ListWorkflowSessions):
		return ""
	case m.root.TreeKind == localipc.TreeKindWorkflow:
		return m.ui().text("F4 群星进度", "F4 Workflow")
	default:
		return m.ui().text("F4 群星", "F4 Stars") + s.badge
	}
}

func (s *coreStars) waiting() bool {
	if p := s.controls.panel; p != nil {
		return p.read != nil || p.receipt != nil && p.receipt.job != nil
	}
	if p := s.chains.panel; p != nil {
		return p.job != nil || p.page == "graph" && p.graph.job != nil
	}
	return s.list != nil || s.watch != nil && s.watch.loading ||
		slices.ContainsFunc(s.pending, func(w *starsWrite) bool { return w.job != nil })
}

func (m *coreModel) openStars() tea.Cmd {
	s := &m.stars
	s.open, s.client = true, m.client
	if m.confirm.gen != 0 {
		m.confirm = coreRunView{}
		m.refresh(false)
	}
	m.motion.openPanel()
	if m.root.TreeKind == localipc.TreeKindWorkflow && m.root.TreeID != "" {
		return m.openStarsTask(localipc.WorkflowSessionSummary{
			Workspace: m.cfg.Workspace, TreeID: m.root.TreeID, HeadSeq: m.root.HeadSeq, ArchivedAt: m.root.ArchivedAt,
		})
	}
	return m.loadStarsList(false)
}

func (m *coreModel) closeStars() {
	s := &m.stars
	s.leave()
	s.open = false
	m.motion.starFrames = 0
}

func (s *coreStars) leave() {
	s.controls.close()
	s.chains.close()
	s.epoch++
	if s.list != nil {
		s.list.stop()
		s.list = nil
	}
	if s.watch != nil {
		s.watch.stop()
		s.watch = nil
	}
	s.rows, s.shown, s.search = nil, nil, nil
	s.confirm, s.receipt, s.armed = nil, nil, false
	s.help, s.scroll, s.note, s.problem = false, 0, "", ""
}

// Reconnect with fresh read grants. Drop confirmations and keep the
// original receipt keys unchanged, even when a task is no longer listed.
func (m *coreModel) syncStarsClient() tea.Cmd {
	s := &m.stars
	if s.client == nil || s.client == m.client {
		return nil
	}
	s.client, s.badge = m.client, ""
	if !s.open {
		return nil
	}
	if s.watch != nil && m.client.Negotiated().Allows(localipc.WorkflowView) {
		return m.openStarsTask(s.watch.row)
	}
	receipt := s.receipt
	s.leave()
	s.receipt = receipt
	return m.loadStarsList(false)
}

func (m *coreModel) reconnectStars() tea.Cmd {
	m.stars.problem = starsOffline
	if m.cfg.Persistent && m.cfg.Redial != nil && m.stream == nil && m.work == nil && m.resume == nil {
		m.phase = coreReconnecting
		return m.advance()
	}
	return nil
}

type starsListRequest struct {
	client *coreclient.Client
	stop   context.CancelFunc
}

type starsListMsg struct {
	request *starsListRequest
	page    localipc.WorkflowSessionsPage
	err     error
}

func (m *coreModel) loadStarsList(more bool) tea.Cmd {
	s := &m.stars
	if s.list != nil {
		s.list.stop()
		s.list = nil
	}
	s.epoch++
	s.confirm, s.armed, s.problem = nil, false, ""
	if !more {
		s.rows, s.shown, s.after, s.partial = nil, nil, "", false
	}
	if !m.client.Negotiated().Allows(localipc.ListWorkflowSessions) {
		s.problem = starsUnavailable
		return nil
	}
	if m.client.Disconnected() {
		return m.reconnectStars()
	}
	ctx, stop := context.WithCancel(m.ctx)
	request := &starsListRequest{client: m.client, stop: stop}
	s.list = request
	params := localipc.ListWorkflowSessionsParams{View: starsViews[s.view], AfterID: s.after, Limit: localipc.WorkspaceIndexLimit}
	restore := s.selected
	return func() tea.Msg {
		defer stop()
		msg := starsListMsg{request: request}
		// Active tasks must be ranked across every project before we report
		// a pending count. History is extended one explicit page at a time.
		for {
			page, err := request.client.ListWorkflowSessions(ctx, params)
			if err != nil {
				msg.err = err
				return msg
			}
			msg.page.WorkflowSessions = append(msg.page.WorkflowSessions, page.WorkflowSessions...)
			msg.page.Partial = msg.page.Partial || page.Partial
			msg.page.NextAfterID = page.NextAfterID
			if page.NextAfterID == "" || params.View != "active" && (more || page.NextAfterID >= restore) {
				return msg
			}
			params.AfterID = page.NextAfterID
		}
	}
}

func (m *coreModel) receiveStarsList(msg starsListMsg) tea.Cmd {
	s := &m.stars
	if !s.open || msg.request != s.list || msg.request.client != m.client {
		return nil
	}
	s.list = nil
	if m.client.Disconnected() {
		return m.reconnectStars()
	}
	if msg.err != nil {
		s.problem = "任务列表读取失败，按 R 重读"
		return nil
	}
	s.partial = s.partial || msg.page.Partial
	s.after = msg.page.NextAfterID
	s.rows = append(s.rows, msg.page.WorkflowSessions...)
	slices.SortStableFunc(s.rows, func(a, b localipc.WorkflowSessionSummary) int {
		if order := starsPriority(a) - starsPriority(b); order != 0 {
			return order
		}
		if a.PinnedAt != b.PinnedAt {
			return starsLatest(a.PinnedAt, b.PinnedAt)
		}
		return starsLatest(a.UpdatedAt, b.UpdatedAt)
	})
	if s.view == 0 {
		running := 0
		for _, row := range s.rows {
			if row.Status == "running" {
				running++
			}
		}
		s.badge = fmt.Sprintf(m.ui().text(" 上次待办 %d 运行 %d", " Last pending %d running %d"), starsTodoCount(s.rows), running)
		if s.partial {
			s.badge += m.ui().text("（部分）", " (partial)")
		}
	}
	m.filterStars()
	return nil
}

func starsLatest(a, b string) int {
	at, _ := time.Parse(time.RFC3339Nano, a)
	bt, _ := time.Parse(time.RFC3339Nano, b)
	return bt.Compare(at)
}

// Apply pins and recency within a group. N cycles through the first three.
func starsPriority(row localipc.WorkflowSessionSummary) int {
	switch row.Status {
	case "needs_decision", "lost_run":
		return 0
	case "waiting":
		return 1
	case "unknown":
		return 2
	}
	return 3
}

func starsTodo(row localipc.WorkflowSessionSummary) bool {
	return starsPriority(row) < 3
}

func starsTodoCount(rows []localipc.WorkflowSessionSummary) int {
	n := 0
	for _, row := range rows {
		if starsTodo(row) {
			n++
		}
	}
	return n
}

func sameStarsPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

func (m *coreModel) filterStars() {
	s := &m.stars
	s.shown, s.focus = s.shown[:0], 0
	filter := s.filter
	if s.search != nil {
		filter = s.search.text
	}
	terms := strings.Fields(strings.ToLower(filter))
	project := m.cfg.Workspace
	if s.project {
		for _, r := range s.rows {
			if r.ProjectRoot != "" && sameStarsPath(m.cfg.Workspace, r.Workspace) {
				project = r.ProjectRoot
				break
			}
		}
	}
	for _, r := range s.rows {
		if s.todo && !starsTodo(r) || s.project && !sameStarsPath(m.cfg.Workspace, r.Workspace) && !sameStarsPath(project, r.ProjectRoot) {
			continue
		}
		if len(terms) != 0 {
			ref := ""
			if r.WorkflowRef != nil {
				ref = r.WorkflowRef.WorkflowID
			}
			text := strings.ToLower(strings.Join([]string{r.Title, r.Workspace, r.ProjectRoot, r.Branch, r.WorktreeID, r.TreeID,
				r.WorkflowName, ref, r.Status, starsStatus(r.Status)}, " "))
			if slices.ContainsFunc(terms, func(t string) bool { return !strings.Contains(text, t) }) {
				continue
			}
		}
		if r.TreeID == s.selected {
			s.focus = len(s.shown)
		}
		s.shown = append(s.shown, r)
	}
	if s.search == nil && len(s.shown) > 0 {
		s.selected = s.shown[s.focus].TreeID
	}
}

func (s *coreStars) current() localipc.WorkflowSessionSummary {
	if len(s.shown) == 0 {
		return localipc.WorkflowSessionSummary{}
	}
	return s.shown[s.focus]
}

func (m *coreModel) starsRowReady() bool {
	s, r := &m.stars, m.stars.current()
	return s.open && s.client == m.client && !m.client.Disconnected() && m.client.Negotiated().Allows(localipc.ListWorkflowSessions) &&
		s.list == nil && s.watch == nil && s.problem == "" && r.TreeID != "" && r.View() == starsViews[s.view] &&
		(m.root.TreeID != r.TreeID || m.root.HeadSeq <= r.HeadSeq)
}

func (m *coreModel) starsKey(msg tea.KeyPressMsg) tea.Cmd {
	s, key := &m.stars, msg.String()
	if s.watch != nil {
		s.watch.shortcut = nil
	}
	m.motion.key(key)
	if key == "f4" {
		m.closeStars()
		return nil
	}
	if p := s.controls.panel; p != nil {
		return p.key(m, msg)
	}
	if p := s.chains.panel; p != nil {
		return p.key(m, msg)
	}
	if s.search != nil {
		switch key {
		case "esc":
			s.search = nil
		case "enter":
			s.filter, s.search = s.search.text, nil
		case "ctrl+u":
			*s.search = coreAnswerEditor{}
		default:
			s.search.key(msg)
		}
		m.filterStars()
		return nil
	}
	if msg.IsRepeat {
		switch key {
		case "up", "down", "pgup", "pgdown":
		default:
			return nil
		}
	}
	if s.help {
		if key == "?" || key == "esc" {
			s.help, s.scroll = false, 0
		} else {
			s.scroll = starsMove(key, s.scroll, len(m.starsHelp()), m.starsPage())
		}
		return nil
	}
	if s.confirm != nil || s.receipt != nil {
		return m.starsWriteKey(key)
	}
	if s.watch != nil && s.watch.inspect != nil && key != "?" && key != "1" && key != "2" && key != "3" {
		return m.starsGraphKey(key)
	}
	switch key {
	case "?":
		s.epoch++
		s.help, s.scroll, s.note = true, 0, ""
		return nil
	case "1":
		if s.watch != nil {
			return m.backToStarsList()
		}
		return nil
	case "2":
		return m.openChain(nil)
	case "c", "C":
		return m.prepareSimilar()
	case "3":
		s.epoch++
		return m.openStarProfiles()
	case "v", "V":
		m.openControlReceipt(s.controls.find(""))
		return nil
	case "u", "U":
		if s.watch != nil {
			return m.starsGraphKey(key)
		}
		if len(s.pending) != 0 {
			s.epoch++
			s.receipt, s.scroll, s.note = s.pending[0], 0, ""
		}
		return nil
	}
	if s.watch != nil {
		return m.starsGraphKey(key)
	}
	s.note = ""
	selected := s.selected
	switch key {
	case "esc":
		if s.filter != "" {
			s.epoch++
			s.filter = ""
			m.filterStars()
		} else {
			m.closeStars()
		}
	case "tab", "right", "shift+tab", "left":
		step := 1
		if key == "left" || key == "shift+tab" {
			step = -1
		}
		s.view = (s.view + step + len(starsViews)) % len(starsViews)
		s.todo, s.selected = false, ""
		return m.loadStarsList(false)
	case "r", "R":
		return m.loadStarsList(false)
	case "m", "M":
		if s.list == nil && s.after != "" {
			return m.loadStarsList(true)
		}
	case "/":
		s.epoch++
		s.search = &coreAnswerEditor{text: s.filter, cursor: len(s.filter)}
	case "w", "W":
		s.epoch++
		s.project = !s.project
		m.filterStars()
	case "f", "F":
		if s.view == 0 {
			s.epoch++
			s.todo = !s.todo
			m.filterStars()
		}
	case "n", "N":
		if s.view != 0 {
			s.view, s.todo, s.selected = 0, true, ""
			return m.loadStarsList(false)
		}
		n := starsTodoCount(s.shown)
		if n == 0 {
			s.note = "当前筛选下未找到待办"
			return nil
		}
		if s.focus < n {
			s.focus = (s.focus + 1) % n
		} else {
			s.focus = 0
		}
		s.selected = s.current().TreeID
	case "up", "down", "pgup", "pgdown", "home", "end":
		s.focus = starsMove(key, s.focus, len(s.shown), m.starsPage())
		s.selected = s.current().TreeID
	case "enter", "p", "P", "a", "A", "d", "D", "delete":
		if !m.starsRowReady() {
			s.note = "请先按 R 核实任务列表"
			return nil
		}
		if key == "enter" {
			return m.openStarsTask(s.current())
		}
		if m.agentControlInFlight(s.current().TreeID) || s.controls.find(s.current().TreeID) != nil {
			s.note = "该任务有控制请求待核实，按 V 查看"
			return nil
		}
		m.prepareStarsWrite(strings.ToLower(key))
	default:
		return nil
	}
	if s.selected != selected || s.confirm != nil {
		s.epoch++
	}
	return nil
}

func starsMove(key string, pos, size, page int) int {
	switch key {
	case "up":
		pos--
	case "down":
		pos++
	case "pgup":
		pos -= page
	case "pgdown":
		pos += page
	case "home":
		pos = 0
	case "end":
		pos = size - 1
	}
	return max(0, min(size-1, pos))
}

func (m *coreModel) starsPaste(text string) {
	if p := m.stars.controls.panel; p != nil {
		p.paste(m, text)
		return
	}
	if p := m.stars.chains.panel; p != nil {
		p.paste(m, text)
		return
	}
	if e := m.stars.search; e != nil {
		e.insert(strings.Join(strings.Fields(text), " "))
		m.filterStars()
	}
}

func starsStatus(status string) string {
	switch status {
	case "needs_decision":
		return "待决策"
	case "waiting":
		return "待回应"
	case "lost_run":
		return "失租待裁决"
	case "unknown":
		return "待核实"
	case "between_turns":
		return "待续轮"
	case "terminated":
		return "已终止"
	case "pending":
		return "未执行"
	case "invalidated":
		return "已失效"
	case "approved":
		return "已通过"
	case "changes_requested":
		return "要求返工"
	}
	return taskStateName(status)
}
