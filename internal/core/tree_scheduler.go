package core

import (
	"errors"
	"fmt"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const schedulerVersion = 1

type cancelReason string

const (
	cancelRun                cancelReason = "cancel_run"
	cancelSubtree            cancelReason = "cancel_subtree"
	cancelDeadline           cancelReason = "deadline"
	cancelClosing            cancelReason = "core_closing"
	cancelFailure            cancelReason = "failed"
	cancelBackendInterrupted cancelReason = "backend_interrupted"
)

type taskStateRecord struct {
	Failure  *providerapi.Failure `json:"failure,omitempty"`
	RunID    string               `json:"run_id"`
	TaskID   string               `json:"task_id"`
	Seq      int64                `json:"admission_seq"`
	State    string               `json:"state"`
	Reason   string               `json:"reason,omitempty"`
	Children []int64              `json:"children,omitempty"`
}

type taskCancelRecord struct {
	RunID  string       `json:"run_id"`
	TaskID string       `json:"task_id"`
	Seq    int64        `json:"admission_seq"`
	Reason cancelReason `json:"reason"`
}

func liveTaskState(state string) bool {
	return state == admitted || state == queued || state == running || state == waiting
}

func finishLiveTasks(nodes []localipc.TreeNode, state string) []localipc.TreeNode {
	nodes = slices.Clone(nodes)
	for i := range nodes {
		if liveTaskState(nodes[i].State) {
			nodes[i].State = state
		}
	}
	return nodes
}

func (s *treeState) cancelledScope(id string) bool {
	for id != "" {
		if s.calls[id].cancelReason != "" {
			return true
		}
		id = s.nodes[id].parent
	}
	return false
}

func (s *treeState) liveChildren(id string) bool {
	for child, call := range s.calls {
		if s.nodes[child].parent == id && liveTaskState(call.state) {
			return true
		}
	}
	return false
}

func (s *treeState) checkTaskCancel(row taskCancelRecord, history v2DriverRules) error {
	call := s.calls[row.TaskID]
	if s.schedulerVersion == 0 || row.RunID != s.active || row.Seq <= 0 || row.Seq != call.seq ||
		!liveTaskState(call.state) || s.cancelledScope(row.TaskID) {
		return errors.New("cancellation does not identify an active, open call")
	}
	switch row.Reason {
	case cancelRun, cancelClosing:
		if row.TaskID != s.view.TreeID {
			return errors.New("root cancellation requires the root call")
		}
	case cancelBackendInterrupted:
		rule := history[call.selection.Driver]
		if !rule.official || !call.started || !s.rulesReady(row.TaskID) ||
			(!rule.canBeChild && row.TaskID != s.view.TreeID) ||
			(rule.usage == v2InterruptedUsage && !s.handoffReady()) {
			return errors.New("backend interruption requires a started official turn with confirmed rules")
		}
	case cancelSubtree, cancelDeadline, cancelFailure:
	default:
		return errors.New("invalid task cancellation reason")
	}
	return nil
}

func (s *treeState) projectTaskState(view localipc.TreeView, row taskStateRecord, history v2DriverRules) (localipc.TreeView, error) {
	var bad localipc.TreeView
	call := s.calls[row.TaskID]
	if s.schedulerVersion == 0 || row.RunID != s.active || row.Seq <= 0 || row.Seq != call.seq {
		return bad, errors.New("task state does not identify the current call")
	}
	if row.State != waiting && row.Children != nil {
		return bad, errors.New("only a waiting call can name a batch")
	}
	if row.Reason != "" && (row.State != failed || !driver.ValidTaskStartReason(row.Reason)) {
		return bad, errors.New("invalid task startup failure reason")
	}
	switch row.State {
	case waiting:
		if call.state != running || s.cancelledScope(row.TaskID) || len(row.Children) == 0 {
			return bad, errors.New("a running call must yield to a nonempty batch")
		}
		rule := history[call.selection.Driver]
		officialBatch := rule.official && len(row.Children) > 1
		// Independence is checked at live dispatch. The log proves the
		// registration and the identity, order and operation of each child.
		if officialBatch && (!rule.hostTasks || s.workflow != nil || call.generateImage ||
			call.selection.Permission&driver.Task == 0 || !s.taskTools(row.TaskID).TaskRegistered || !s.rulesReady(row.TaskID)) {
			return bad, fmt.Errorf("a %s batch requires a registered ordinary task tool", rule.name)
		}
		children := make(map[int64]string)
		for id, child := range s.calls {
			if child.parentSeq == row.Seq && s.nodes[id].parent == row.TaskID && child.state == admitted && !s.cancelledScope(id) {
				children[child.seq] = id
			}
		}
		view.TreeState = slices.Clone(view.TreeState)
		queuedIDs := make(map[string]bool, len(row.Children))
		for i, seq := range row.Children {
			id, ok := children[seq]
			if !ok {
				return bad, errors.New("waiting batch contains an invalid or repeated admission")
			}
			if officialBatch && (s.calls[id].resumed || s.nodes[id].source != hostTask || i > 0 && seq <= row.Children[i-1]) {
				return bad, errors.New("an official batch requires ordered new task admissions")
			}
			delete(children, seq)
			queuedIDs[id] = true
		}
		for i, node := range view.TreeState {
			if queuedIDs[node.TaskID] {
				view.TreeState[i].State = queued
			}
		}
	case running:
		if call.state != queued || s.cancelledScope(row.TaskID) ||
			(row.TaskID != s.view.TreeID && (call.selection.Driver == driver.NativeID || history[call.selection.Driver].official) && !call.started) {
			return bad, errors.New("running event requires a ready call and its actual start")
		}
	case failed, cancelled:
		if row.TaskID == s.view.TreeID || call.started || (call.state != admitted && call.state != queued) ||
			!s.validTaskTerminal(row.TaskID, row.State) {
			return bad, errors.New("pre-start terminal event requires an unstarted child")
		}
	default:
		return bad, errors.New("invalid scheduled task state")
	}
	view.TreeState = setNode(view.TreeState, localipc.TreeNode{
		TaskID: row.TaskID, ParentTaskID: s.nodes[row.TaskID].parent, State: row.State,
	})
	if row.State == failed || row.State == cancelled {
		view.TreeState = s.wakeParent(view.TreeState, row.TaskID)
	}
	return view, nil
}

func (s *treeState) projectRunFinish(view localipc.TreeView, row finishRecord) (localipc.TreeView, error) {
	root := view.TreeID
	call := s.calls[root]
	state := row.State
	valid := s.validTaskTerminal(root, state)
	if row.BackendInterrupted && call.cancelReason != cancelBackendInterrupted {
		valid = state == cancelled && call.state == running && call.cancelReason == "" &&
			!s.liveChildren(root) && call.interaction.ID == ""
	} else if !row.BackendInterrupted && call.cancelReason == cancelBackendInterrupted {
		valid = false
	}
	if !driver.TaskTerminal(state).Valid() || !liveTaskState(call.state) ||
		(state == completed && call.state != running) || !valid {
		return localipc.TreeView{}, errors.New("invalid root terminal transition")
	}
	view.TreeState = setNode(view.TreeState, localipc.TreeNode{TaskID: root, State: state})
	return view, nil
}

func (s *treeState) validTaskTerminal(id, state string) bool {
	if s.liveChildren(id) || s.calls[id].interaction.ID != "" {
		return false
	}
	switch s.calls[id].cancelReason {
	case cancelFailure:
		return state == failed
	case "":
		return state != cancelled || s.cancelledScope(id)
	default:
		return state == cancelled
	}
}

func (s *treeState) checkScheduledOutput(row outputRecord, history v2DriverRules) error {
	if !s.handoffReady() {
		return errors.New("driver output requires a committed handoff receipt")
	}
	event := row.Event
	id := event.TaskID
	if id == "" {
		id = s.view.TreeID
	}
	call := s.calls[id]
	root := id == s.view.TreeID
	if !liveTaskState(call.state) || (root && row.AdmissionSeq != nil) ||
		(!root && (row.AdmissionSeq == nil || *row.AdmissionSeq != call.seq)) {
		return errors.New("output does not identify a live invocation")
	}
	if event.Type == "task_end" {
		if root || !call.started || !event.State.Valid() || row.Selection != (selectionRecord{}) ||
			(event.State == driver.TaskCompleted && call.candidateCount != 0 && !s.rulesReady(id)) ||
			(event.State == driver.TaskCompleted && call.state != running) ||
			row.BackendInterrupted != (call.cancelReason == cancelBackendInterrupted) ||
			!s.validTaskTerminal(id, string(event.State)) {
			return errors.New("invalid started child terminal output")
		}
		return history[call.selection.Driver].checkFinishUsage(s.backendUsage(id), call.usageRecorded, row.BackendInterrupted, event.Usage)
	}
	if event.State != "" || s.cancelledScope(id) {
		return errors.New("unexpected terminal state or output after cancellation")
	}
	if event.Type == "usage" {
		if _, measured := call.nativeSlot(event.Purpose); measured != nil && *measured {
			return errors.New("repeated Native usage receipt")
		}
	}
	if event.Type == "task_start" {
		if call.candidateCount != 0 && (event.Tool != "" || event.Purpose != "") {
			return driver.BindingMismatch
		}
		if root || call.state != queued || call.started || event.Text != call.selection.Role || event.Usage != nil || !s.worktreeReady(id) {
			return errors.New("task start does not match a queued admission")
		}
		actual, admitted := driver.Selection(row.Selection), call.selection
		rule := history[admitted.Driver]
		switch {
		case rule.official:
			if actual.Driver != admitted.Driver || !rule.validReference(actual.BackendRef) ||
				(admitted.BackendRef != "" && admitted.BackendRef != actual.BackendRef) ||
				s.backendRefUsed(id, actual, s.nodes[id].scope) {
				return errors.New("task start has an incompatible official binding")
			}
			admitted.BackendRef = actual.BackendRef
		case admitted.Driver == driver.NativeID:
		default:
			return errors.New("driver does not record a child start")
		}
		if actual != admitted {
			return errors.New("task start changed the admitted selection")
		}
		return nil
	}
	if call.state != running || row.Selection != (selectionRecord{}) || call.candidateCount != 0 && !s.rulesReady(id) {
		return errors.New("output requires a running call")
	}
	if s.interactionVersion != 0 && call.selection.Driver == driver.NativeID && privateQuestionEvent(event) && event.Text != "" {
		return errors.New("question tool event contains private text")
	}
	return nil
}

// A terminal child advances its waiting parent in the same publication.
func (s *treeState) wakeParent(nodes []localipc.TreeNode, id string) []localipc.TreeNode {
	parent := s.nodes[id].parent
	p := s.calls[parent]
	seq := s.calls[id].seq
	if p.state != waiting || !slices.Contains(p.children, seq) || s.cancelledScope(parent) {
		return nodes
	}
	for child, call := range s.calls {
		if child != id && liveTaskState(call.state) && slices.Contains(p.children, call.seq) {
			return nodes
		}
	}
	return setNode(nodes, localipc.TreeNode{TaskID: parent, ParentTaskID: s.nodes[parent].parent, State: queued})
}

func (s *treeState) applyTaskStates(nodes []localipc.TreeNode) {
	for _, node := range nodes {
		call := s.calls[node.TaskID]
		call.state = node.State
		if call.state != waiting {
			call.children = nil
		}
		if !liveTaskState(call.state) {
			call.interaction = localipc.Pending{}
		}
		s.calls[node.TaskID] = call
	}
}
