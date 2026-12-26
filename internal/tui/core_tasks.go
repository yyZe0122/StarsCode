package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const maxCoreTasks = 256

// All IDs in a coreTaskTree belong to the current tree and run. A change of
// either replaces the whole index and its navigation state.
type coreTaskTree struct {
	index           map[string]int
	children        map[string][]int
	visible         []coreTaskRow
	position        map[string]int
	focus           string
	expanded        map[string]bool
	admitted        map[int64]string
	executions      map[string]coreTaskExecution
	waiting         map[string]map[int64]struct{}
	cancelled       map[string]bool
	pending         map[string]localipc.Pending
	candidates      map[string]coreTaskCandidate
	candidateOffset int
}

// Keep display metadata after the scheduler releases an admission.
// A new tree snapshot has no subtask execution or attempt numbers.
type coreTaskExecution struct {
	admission, start int64
}

func (t *coreTaskTree) noteExecution(task string, admission, start int64) {
	if admission == 0 {
		return
	}
	prev := t.executions[task]
	if admission > prev.admission || admission == prev.admission && start > prev.start {
		t.executions[task] = coreTaskExecution{admission, start}
	}
}

func (l uiLanguage) taskName(tree, task string) string {
	if task == tree {
		return l.text("主任务", "Main task")
	}
	return l.text("子任务 ", "Subtask ") + task[:8] + "…"
}

func (l uiLanguage) executionSuffix(tree, task string, admission int64) string {
	if admission == 0 {
		return ""
	}
	if task == tree {
		return fmt.Sprintf(l.text(" · 轮次起始 #%d", " · Turn start #%d"), admission)
	}
	return fmt.Sprintf(l.text(" · 执行 #%d", " · Execution #%d"), admission)
}

func taskStateName(state string) string {
	return uiLanguage(false).taskStateName(state)
}

func (l uiLanguage) taskStateName(state string) string {
	switch state {
	case "admitted":
		return l.text("已准入", "Admitted")
	case "queued":
		return l.text("排队中", "Queued")
	case "running":
		return l.text("运行中", "Running")
	case "waiting":
		return l.text("等待中", "Waiting")
	case "children":
		return l.text("等待子任务", "Waiting for subtasks")
	case localipc.ApprovalKind:
		return l.text("待审批", "Pending approval")
	case localipc.QuestionKind:
		return l.text("待回答", "Pending answer")
	case "cancelling":
		return l.text("正在取消", "Cancelling")
	case "unknown":
		return l.text("未知", "Unknown")
	case "completed":
		return l.text("已完成", "Completed")
	case "failed":
		return l.text("失败", "Failed")
	case "cancelled":
		return l.text("已取消", "Cancelled")
	}
	return state
}

func (m *coreModel) taskStatus(node localipc.TreeNode) string {
	if driver.TaskTerminal(node.State).Valid() {
		return node.State
	}
	// An exact turn receipt can arrive before the last child records.
	if m.root.State != "running" {
		return "unknown"
	}
	if m.tasks.cancelled[node.TaskID] {
		return "cancelling"
	}
	if p := m.tasks.pending[node.TaskID]; p.ID != "" {
		return p.Kind
	}
	if node.State == "waiting" && len(m.tasks.waiting[node.TaskID]) != 0 && !m.inCancelledScope(node.TaskID) {
		return "children"
	}
	return node.State
}

func (m *coreModel) taskProgress() string {
	// The index covers the whole current turn, including collapsed branches.
	counts := make(map[string]int)
	total := 0
	for id, i := range m.tasks.index {
		if id != m.root.TreeID {
			total++
			counts[m.taskStatus(m.root.TreeState[i])]++
		}
	}
	active := total - counts["completed"] - counts["failed"] - counts["cancelled"] - counts["unknown"]
	text := fmt.Sprintf(m.ui().text("本轮 %d 个子任务 · 已完成 %d · 活动 %d", "Subtasks %d · Completed %d · Active %d"), total, counts["completed"], active)
	for _, state := range []string{"failed", "cancelled", "running", "queued", "admitted", "children",
		localipc.ApprovalKind, localipc.QuestionKind, "waiting", "cancelling", "unknown"} {
		if count := counts[state]; count > 0 {
			text += fmt.Sprintf(" · %s %d", m.ui().taskStateName(state), count)
		}
	}
	return text
}

type coreTaskCandidate struct {
	text      string
	exhausted bool
}

type coreTaskRow struct {
	index, depth int
}

func sameTaskEdges(a, b []localipc.TreeNode) bool {
	return slices.EqualFunc(a, b, func(a, b localipc.TreeNode) bool {
		return a.TaskID == b.TaskID && a.ParentTaskID == b.ParentTaskID
	})
}

func (t *coreTaskTree) reindex(nodes []localipc.TreeNode) {
	t.index = make(map[string]int, len(nodes))
	t.children = make(map[string][]int)
	for i, node := range nodes {
		t.index[node.TaskID] = i
		t.children[node.ParentTaskID] = append(t.children[node.ParentTaskID], i)
	}
	t.rebuildRows(nodes)
}

func (t *coreTaskTree) rebuildRows(nodes []localipc.TreeNode) {
	t.visible = t.visible[:0]
	t.position = make(map[string]int, len(nodes))
	var descend func(string, int)
	descend = func(parent string, depth int) {
		for _, i := range t.children[parent] {
			id := nodes[i].TaskID
			t.position[id] = len(t.visible)
			t.visible = append(t.visible, coreTaskRow{i, depth})
			if t.expanded[id] {
				descend(id, depth+1)
			}
		}
	}
	descend("", 0)
	for t.focus != "" {
		if _, visible := t.position[t.focus]; visible {
			return
		}
		t.focus = t.parent(nodes, t.focus)
	}
	if len(t.visible) != 0 {
		t.focus = nodes[t.visible[0].index].TaskID
	}
}

func (t *coreTaskTree) parent(nodes []localipc.TreeNode, id string) string {
	if i, ok := t.index[id]; ok {
		return nodes[i].ParentTaskID
	}
	return ""
}

func (m *coreModel) admitTask(seq int64, row coreEventData) error {
	t, nodes := &m.tasks, m.root.TreeState
	i, exists := t.index[row.TaskID]
	_, parentExists := t.index[row.ParentTaskID]
	if !coreID.MatchString(row.TaskID) || !parentExists || row.TaskID == m.root.TreeID ||
		exists && nodes[i].ParentTaskID != row.ParentTaskID || !exists && len(nodes) >= maxCoreTasks {
		return fmt.Errorf("tui: invalid task.admitted edge %q → %q", row.ParentTaskID, row.TaskID)
	}
	if exists {
		m.setNodeState(row.TaskID, "admitted")
	} else {
		m.root.TreeState = append(nodes, localipc.TreeNode{TaskID: row.TaskID, ParentTaskID: row.ParentTaskID, State: "admitted"})
		t.reindex(m.root.TreeState)
	}
	delete(t.cancelled, row.TaskID)
	t.admitted[seq] = row.TaskID
	t.noteExecution(row.TaskID, seq, 0)
	return nil
}

func (m *coreModel) setNodeState(taskID, state string) bool {
	i, ok := m.tasks.index[taskID]
	if !ok {
		return false
	}
	if taskID == m.root.TreeID && driver.TaskTerminal(m.root.State).Valid() {
		state = m.root.State
	}
	m.root.TreeState[i].State = state
	if state != "waiting" {
		delete(m.tasks.waiting, taskID)
	}
	return true
}

func (m *coreModel) waitForTasks(taskID string, children []int64) bool {
	t := &m.tasks
	incomplete := !m.setNodeState(taskID, "waiting")
	if len(children) == 0 {
		delete(t.waiting, taskID)
		return true
	}
	batch := make(map[int64]struct{}, len(children))
	for _, seq := range children {
		batch[seq] = struct{}{}
		if id, ok := t.admitted[seq]; !ok || !m.setNodeState(id, "queued") {
			incomplete = true
		}
	}
	t.waiting[taskID] = batch
	return incomplete
}

func (m *coreModel) finishTask(taskID, state string, admissionSeq int64) bool {
	t, nodes := &m.tasks, m.root.TreeState
	delete(t.admitted, admissionSeq)
	if !m.setNodeState(taskID, state) {
		return true
	}
	parent := t.parent(nodes, taskID)
	i, ok := t.index[parent]
	if !ok || nodes[i].State != "waiting" || t.pending[parent].ID != "" {
		return false
	}
	for id := parent; id != ""; id = t.parent(nodes, id) {
		if t.cancelled[id] {
			return false
		}
	}
	batch, known := t.waiting[parent]
	if !known || admissionSeq == 0 {
		// The first screen omits the batch and invocation sequences.
		return true
	}
	if _, waiting := batch[admissionSeq]; waiting {
		delete(batch, admissionSeq)
		if len(batch) == 0 {
			m.setNodeState(parent, "queued")
		}
	}
	return false
}

func (m *coreModel) inCancelledScope(taskID string) bool {
	for id := taskID; id != ""; id = m.tasks.parent(m.root.TreeState, id) {
		if m.tasks.cancelled[id] {
			return true
		}
	}
	return false
}

func (m *coreModel) cancelTask(taskID string) {
	m.tasks.cancelled[taskID] = true
	m.removePending(func(p localipc.Pending) bool { return m.inCancelledScope(p.TaskID) })
}

func (m *coreModel) tasksKey(pressed string) {
	t, nodes := &m.tasks, m.root.TreeState
	if len(t.visible) == 0 {
		return
	}
	focus := t.focus
	pos := t.position[focus]
	children := t.children[focus]
	switch pressed {
	case "pgup", "pgdown":
		rows := m.taskCandidateRows()
		if pressed == "pgup" {
			t.candidateOffset = max(0, t.candidateOffset-1)
		} else if t.candidateOffset+1 < len(rows) {
			t.candidateOffset++
		}
	case "up":
		t.focus = nodes[t.visible[max(0, pos-1)].index].TaskID
	case "down":
		t.focus = nodes[t.visible[min(len(t.visible)-1, pos+1)].index].TaskID
	case "right":
		if len(children) == 0 {
			return
		}
		if t.expanded[focus] {
			t.focus = nodes[children[0]].TaskID
		} else {
			t.expanded[focus] = true
			t.rebuildRows(nodes)
		}
	case "left":
		if t.expanded[focus] && len(children) != 0 {
			delete(t.expanded, focus)
			t.rebuildRows(nodes)
		} else if parent := nodes[t.visible[pos].index].ParentTaskID; parent != "" {
			t.focus = parent
		}
	default:
		return
	}
	if t.focus != focus {
		t.candidateOffset = 0
	}
	m.refresh(false)
}

func (t *coreTaskTree) setCandidate(task string, n *localipc.CandidateNotice) {
	if n != nil && n.AdmissionSeq < t.executions[task].admission {
		return
	}
	if t.focus == task {
		t.candidateOffset = 0
	}
	if n == nil {
		delete(t.candidates, task)
		return
	}
	if t.candidates == nil {
		t.candidates = make(map[string]coreTaskCandidate)
	}
	t.candidates[task] = coreTaskCandidate{CandidateText(n), n.Steps[len(n.Steps)-1].Reason != "selected"}
}

func (m *coreModel) taskCandidateText() string {
	id := m.tasks.focus
	if id == m.root.TreeID {
		// Use only the current run's retained root blocks. Older pages
		// must not replace a newer selection already received live.
		for _, section := range []*coreOutputSection{&m.output.coreOutputSection, &m.history.output} {
			for _, b := range slices.Backward(section.blocks) {
				if b.id.RunID == m.root.RunID && b.candidate != "" {
					return b.candidate
				}
			}
		}
	}
	return m.tasks.candidates[id].text
}

func (m *coreModel) taskCandidateRows() []string {
	text := m.taskCandidateText()
	if text == "" {
		return nil
	}
	return coreWrappedLines(text, m.width)
}

func (m *coreModel) taskTreeText(maxHeight int) string {
	t := &m.tasks
	title := ansi.Hardwrap(m.ui().text("任务树", "Task tree"), m.width, true)
	if len(t.visible) == 0 {
		return title + "\n" + ansi.Hardwrap(m.ui().text("暂无任务", "No tasks yet"), m.width, true)
	}
	pos := t.position[t.focus]
	detail := m.ui().text("任务 ID ", "Task ID ") + t.focus
	if start := t.executions[t.focus].start; start > 0 {
		detail += fmt.Sprintf(m.ui().text(" · 尝试起始 #%d", " · Attempt start #%d"), start)
	}
	detail = ansi.Hardwrap(detail, m.width, true)
	focus := m.taskTreeRow(pos) + "\n" + detail
	rows := m.taskCandidateRows()
	height := min(maxHeight, (m.height-m.input.Height())/2)
	if len(rows) != 0 {
		height = maxHeight
	}
	if progress := ansi.Hardwrap(m.ui().text("任务树 · ", "Task tree · ")+m.taskProgress(), m.width, true); lipgloss.Height(progress)+lipgloss.Height(focus) <= height {
		title = progress
	}
	remaining := height - lipgloss.Height(title) - lipgloss.Height(focus)
	if remaining > 0 && len(rows) != 0 {
		start := min(t.candidateOffset, max(0, len(rows)-remaining))
		lines := rows[start:min(len(rows), start+remaining)]
		focus += "\n" + strings.Join(lines, "\n")
		remaining -= len(lines)
	}
	var above, below []string
	for prev, next := pos-1, pos+1; remaining > 0 && (prev >= 0 || next < len(t.visible)); {
		if prev >= 0 {
			row := m.taskTreeRow(prev)
			if height := lipgloss.Height(row); height <= remaining {
				above = append(above, row)
				remaining -= height
				prev--
			} else {
				prev = -1
			}
		}
		if next < len(t.visible) {
			row := m.taskTreeRow(next)
			if height := lipgloss.Height(row); height <= remaining {
				below = append(below, row)
				remaining -= height
				next++
			} else {
				next = len(t.visible)
			}
		}
	}
	slices.Reverse(above)
	lines := append([]string{title}, above...)
	return strings.Join(append(append(lines, focus), below...), "\n")
}

func (m *coreModel) taskTreeRow(i int) string {
	t := &m.tasks
	row := t.visible[i]
	node := m.root.TreeState[row.index]
	cursor, branch := "  ", "  "
	if node.TaskID == t.focus {
		cursor = "› "
	}
	if len(t.children[node.TaskID]) != 0 {
		branch = "▸ "
		if t.expanded[node.TaskID] {
			branch = "▾ "
		}
	}
	indent := strings.Repeat(" ", min(row.depth*2, m.width/3))
	seq := t.executions[node.TaskID].admission
	if node.TaskID == m.root.TreeID {
		seq = m.root.StartSeq
	}
	state := m.taskStatus(node)
	line := cursor + indent + branch + m.ui().taskName(m.root.TreeID, node.TaskID) +
		m.ui().executionSuffix(m.root.TreeID, node.TaskID, seq) + " · " + m.ui().taskStateName(state)
	if t.candidates[node.TaskID].exhausted {
		line += m.ui().text(" · 角色候选已耗尽", " · No role candidates left")
	}
	line = ansi.Hardwrap(line, m.width, true)
	if m.motion.taskFrames > 0 && node.TaskID == m.motion.changedTask {
		return accent.Bold(m.motion.taskFrames > 1).Render(line)
	}
	if node.TaskID == t.focus {
		return m.connectRow(line, true)
	}
	switch state {
	case "completed":
		return positive.Render(line)
	case "failed":
		return danger.Render(line)
	case localipc.ApprovalKind, localipc.QuestionKind, "waiting", "children":
		return caution.Render(line)
	}
	return line
}
