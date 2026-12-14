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
	waiting         map[string]map[int64]struct{}
	cancelled       map[string]bool
	pending         map[string]localipc.Pending
	candidates      map[string]coreTaskCandidate
	candidateOffset int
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
	title := ansi.Hardwrap("任务树", m.width, true)
	if len(t.visible) == 0 {
		return title + "\n" + ansi.Hardwrap("暂无任务", m.width, true)
	}
	pos := t.position[t.focus]
	detail := ansi.Hardwrap(t.focus, m.width, true)
	focus := m.taskTreeRow(pos) + "\n" + detail
	rows := m.taskCandidateRows()
	height := min(maxHeight, (m.height-m.input.Height())/2)
	if len(rows) != 0 {
		height = maxHeight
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
	line := cursor + indent + branch + node.TaskID[:8] + " · " + node.State
	if t.pending[node.TaskID].ID != "" {
		line += " · 人工待项"
	}
	if t.candidates[node.TaskID].exhausted {
		line += " · 候选已用尽"
	}
	return ansi.Hardwrap(line, m.width, true)
}
