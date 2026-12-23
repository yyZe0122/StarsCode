package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type ParentRef = driver.ParentRef
type NodeSpec = driver.NodeSpec
type AdmittedNode = driver.AdmittedNode

type treeLimits struct {
	MaxDepth     int `json:"max_depth"`
	MaxTreeNodes int `json:"max_tree_nodes"`
}

func (l *treeLimits) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"max_depth": &l.MaxDepth, "max_tree_nodes": &l.MaxTreeNodes}, nil)
}

type taskSource string

const (
	hostTask   taskSource = "host"
	nativeTask taskSource = "native_sync"
	admitted              = "admitted"
)

type taskAdmissionRecord struct {
	RunID           string                 `json:"run_id"`
	TaskID          string                 `json:"task_id"`
	ParentID        string                 `json:"parent_task_id"`
	ParentSeq       int64                  `json:"parent_seq"`
	Depth           int                    `json:"depth"`
	Op              string                 `json:"op"`
	Source          taskSource             `json:"source"`
	Selection       selectionRecord        `json:"selection"`
	OfficialScope   officialScope          `json:"official_scope,omitempty"`
	Binding         sessionBinding         `json:"session_binding,omitzero"`
	CandidateCount  int                    `json:"candidate_count,omitempty"`
	Profile         profileRecord          `json:"profile,omitzero"`
	SampledAt       utcTime                `json:"sampled_at"`
	Remaining       budgetRecord           `json:"remaining"`
	Budget          budgetRecord           `json:"budget"`
	FirstDeadline   utcTime                `json:"first_deadline,omitzero"`
	WorktreeMode    string                 `json:"worktree_mode,omitempty"`
	Worktree        *worktreeBinding       `json:"worktree,omitempty"`
	WorkflowAttempt *workflowAttemptRecord `json:"workflow_attempt,omitempty"`
	WorkflowModel   *string                `json:"workflow_model,omitempty"`
	Media           *providerapi.MediaRef  `json:"media,omitempty"`
	Input           *inputRecord           `json:"input,omitempty"`
}

func (r *taskAdmissionRecord) UnmarshalJSON(raw []byte) error {
	var count *int
	err := decodeRecordFields(raw, map[string]any{
		"run_id": &r.RunID, "task_id": &r.TaskID, "parent_task_id": &r.ParentID, "parent_seq": &r.ParentSeq,
		"depth": &r.Depth, "op": &r.Op, "source": &r.Source, "selection": &r.Selection,
		"sampled_at": &r.SampledAt, "remaining": &r.Remaining, "budget": &r.Budget,
	}, map[string]any{
		"profile":          &r.Profile,
		"official_scope":   &r.OfficialScope,
		"session_binding":  &r.Binding,
		"candidate_count":  &count,
		"workflow_attempt": &r.WorkflowAttempt,
		"workflow_model":   &r.WorkflowModel,
		"media":            &r.Media,
		"first_deadline":   &r.FirstDeadline, "worktree_mode": &r.WorktreeMode, "worktree": &r.Worktree, "input": &r.Input,
	})
	if err == nil && count != nil {
		if *count < 2 {
			return driver.BindingMismatch
		}
		r.CandidateCount = *count
	}
	return err
}

type taskNode struct {
	parent                 string
	depth                  int
	source                 taskSource
	selection              driver.Selection
	scope                  officialScope
	binding                sessionBinding
	profile                profileRecord
	budget                 budgetRecord          // first ceiling, with only the first explicit deadline
	started                bool                  // a task_start was confirmed in some run
	nativeStarted          bool                  // a Native shell remains owned after switching to an official backend
	previousCandidateModel string                // last rejected Native model, if the switch interrupted a private shell update
	usage                  providerapi.Usage     // usage of this node's confirmed official binding
	planetFailure          *planetFailureReceipt // latest admission only, retained across supervisor runs
	findingFailedSeq       int64                 // standalone review's successful task_end
	worktreeOwner          string
	worktree               worktreeBinding
	retained               worktreeAllocationRecord
}

type taskCall struct {
	mainCall, compactCall, drawingCall, handoffCall int64 // model.called sequence numbers
	mainMeasured, compactMeasured, drawingMeasured  bool  // one receipt per Native dispatch
	mainBudget                                      *localipc.ModelBudget
	planetModel                                     *modelCallRecord
	planetUsage                                     *planetUsageReceipt
	toolActivity                                    bool // observed on this admission, not proof of an effect
	workflowEffect                                  bool // a Native mutating handler was authorized to run
	oneTimeInput                                    bool // consumed a control input or review on admission

	requireApproval bool
	seq             int64
	parentSeq       int64
	state           string
	selection       driver.Selection
	budget          budgetRecord
	started         bool
	resumed         bool // the same backend was already bound before this admission
	candidateCount  int
	candidateEffect bool
	rejectedTargets []candidateTarget
	generateImage   bool // explicit output request on this root admission
	imageGenerated  bool // confirmed optional tool result on this invocation
	usageRecorded   bool // Claude reports at most one increment per admission
	children        []int64
	cancelReason    cancelReason
	interaction     localipc.Pending
}

func (s *treeState) checkTreeFit(limits treeLimits) error {
	for _, node := range s.nodes {
		if node.depth > limits.MaxDepth {
			return driver.TreeDepthLimit
		}
	}
	if len(s.nodes) > limits.MaxTreeNodes {
		return driver.TreeNodeLimit
	}
	return nil
}

func (s *treeState) checkRootBudget(row startRecord) error {
	if row.Limits == nil && row.Budget == nil && s.limits == (treeLimits{}) {
		return nil // Legacy prefixes do not bind the tree or its budgets.
	}
	if row.Limits == nil || row.Budget == nil || row.Selection.Driver == "" || row.Rules == nil {
		return errors.New("missing committed tree limits, budget, selection or rules")
	}
	l := *row.Limits
	b := *row.Budget
	if l.MaxDepth < 0 || l.MaxDepth > providerconfig.MaxTaskDepth ||
		l.MaxTreeNodes < 1 || l.MaxTreeNodes > providerconfig.MaxTaskTreeNodes ||
		(s.limits != (treeLimits{}) && s.limits != l) ||
		(l.MaxDepth == 0 || row.Selection.Driver == v2ACPDriver && l.MaxTreeNodes == 1) && row.Selection.Permission&driver.Task != 0 {
		return errors.New("invalid committed tree limits or root permissions")
	}
	if b.Duration < time.Second || b.Duration > 24*time.Hour ||
		(b.LimitedSteps && (b.Steps < 1 || b.Steps > 256)) {
		return errors.New("invalid committed root budget")
	}
	return s.checkTreeFit(l)
}

// parentPath follows this run's admissions, as opposed to the permanent
// parent edges alone. A completed or superseded invocation cannot be reused.
func (s *treeState) parentPath(p ParentRef) ([]string, error) {
	if s == nil || p.TreeID != s.view.TreeID || s.active == "" || p.RunID != s.active || p.Seq <= 0 || !s.handoffReady() {
		return nil, driver.TaskParentMismatch
	}
	var path []string
	for id, seq := p.TaskID, p.Seq; ; {
		node, exists := s.nodes[id]
		call := s.calls[id]
		valid := call.state == running || call.state == admitted
		if s.schedulerVersion != 0 {
			valid = call.cancelReason == "" && (call.state == running || (id != p.TaskID && call.state == waiting))
		}
		if !exists || call.seq != seq || !valid {
			return nil, driver.TaskParentMismatch
		}
		path = append(path, id)
		if id == p.TreeID {
			break
		}
		id, seq = node.parent, call.parentSeq
	}
	slices.Reverse(path)
	return path, nil
}

func (s *treeState) childBinding(id, parent string, source taskSource) (taskNode, bool, error) {
	if !idPattern.MatchString(id) || id == s.view.TreeID {
		return taskNode{}, false, driver.TaskParentMismatch
	}
	node, exists := s.nodes[id]
	if exists {
		current := s.calls[id]
		matchesSource := node.source == source || (s.schedulerVersion != 0 && node.source == nativeTask && source == hostTask)
		if node.parent != parent || !matchesSource || liveTaskState(current.state) {
			return taskNode{}, false, driver.TaskParentMismatch
		}
	}
	return node, exists, nil
}

func (s *treeState) checkAdmission(row taskAdmissionRecord, history v2DriverRules) error {
	path, err := s.parentPath(ParentRef{TreeID: s.view.TreeID, RunID: row.RunID, TaskID: row.ParentID, Seq: row.ParentSeq})
	if err != nil {
		return err
	}
	parent := s.calls[row.ParentID].selection
	parentRule := history[parent.Driver]
	if (parentRule.official || s.calls[row.ParentID].candidateCount != 0) && !s.rulesReady(row.ParentID) {
		return fmt.Errorf("%s task admission requires confirmed per-turn rules", parentRule.name)
	}
	if !parentRule.hostTasks || parent.Driver == v2ACPDriver && !s.taskTools(row.ParentID).TaskRegistered {
		return errors.New("committed parent cannot delegate")
	}
	first, exists, err := s.childBinding(row.TaskID, row.ParentID, row.Source)
	if err != nil {
		return err
	}
	if s.limits == (treeLimits{}) || row.Depth != len(path) || row.Depth > s.limits.MaxDepth ||
		(row.Op == "create" && (exists || len(s.nodes) >= s.limits.MaxTreeNodes)) ||
		(row.Op == "resume" && !exists) || (row.Op != "create" && row.Op != "resume") {
		return errors.New("invalid committed task operation, depth or count")
	}
	next := driver.Selection(row.Selection)
	if row.Media != nil && (s.workflow == nil || next.Driver != driver.NativeID) {
		return errors.New("unexpected committed task media")
	}
	if s.workflow != nil && (next.Permission&driver.Task != 0 || row.Input == nil || row.Input.State != inputUnrecorded) {
		return errors.New("invalid committed workflow child permission or input")
	}
	if err := validateRecordedSelection(next); err != nil {
		return err
	}
	rule, known := history[next.Driver]
	if (s.firstBinding.Identity == "") != (row.Binding.Identity == "") || exists && !first.binding.same(row.Binding) {
		return errors.New("missing or changed child session binding")
	}
	pick := row.Binding.Candidate
	if err := pick.validateAdmission(row.Binding.Identity != "" && row.Profile != (profileRecord{}), next,
		row.CandidateCount, !exists && s.workflow == nil, exists, true); err != nil {
		return err
	}
	if row.CandidateCount != 0 && (row.Source != hostTask || s.interactionVersion != interactionVersion) {
		return driver.BindingMismatch
	}
	if pick != nil && pick.Source == "handoff" {
		return driver.BindingMismatch
	}
	if err := row.Binding.validateAdmission(next, false); err != nil {
		return err
	}
	if (s.calls[row.ParentID].requireApproval || first.binding.PermissionMode == "approval") &&
		!row.Binding.honorsApproval(next) {
		return driver.PermissionEscalation
	}
	if row.OfficialScope != "" && (!rule.official || !ruleHashPattern.MatchString(string(row.OfficialScope))) ||
		exists && row.OfficialScope != first.scope {
		return errors.New("invalid or changed child authentication scope")
	}
	if known && !rule.canBeChild {
		return fmt.Errorf("%s cannot be admitted as a child", rule.name)
	}
	if next.Driver == v2ACPDriver && (s.workflow != nil ||
		!localACPBinding(next, row.OfficialScope, row.Binding) ||
		!exists && len(s.nodes)+1 >= s.limits.MaxTreeNodes && next.Permission&driver.Task != 0) {
		return errors.New("ACP cannot be admitted without an eligible local-command binding")
	}
	if exists && row.Profile != first.profile {
		return errors.New("committed task profile changed")
	}
	if p := row.Profile; p != (profileRecord{}) {
		if !known || p.Kind != agentprofile.Planet || s.worktreeVersion != worktreeVersion || string(p.Worktree) != row.WorktreeMode {
			return errors.New("invalid committed task profile binding")
		}
		if err := p.checkSelection(next, first.selection, parent.Permission); err != nil {
			return err
		}
	}
	switch row.Source {
	case nativeTask:
		if s.schedulerVersion != 0 || row.ParentID != s.view.TreeID || parent.Driver != driver.NativeID || next.Driver != driver.NativeID ||
			next.RequestedMode != parent.Mode || next.Permission&driver.Task != 0 {
			return errors.New("invalid committed native leaf")
		}
	case hostTask:
		if first.source == nativeTask && (next.Driver != driver.NativeID || next.RequestedMode != parent.Mode || next.Permission&driver.Task != 0) {
			return errors.New("resumed native leaf exceeded its legacy binding")
		}
		if next.Permission&driver.Task != 0 && (!rule.hostTasks || s.schedulerVersion == 0 && next.Driver == driver.NativeID) {
			return errors.New("committed host task driver cannot delegate")
		}
	default:
		return errors.New("invalid committed task source")
	}
	if parent.Permission&driver.Task == 0 ||
		next.CheckPermissionCeiling(parent) != nil ||
		(row.Depth == s.limits.MaxDepth && next.Permission&driver.Task != 0) {
		return errors.New("invalid committed task permissions")
	}
	if rule.official {
		if row.Source != hostTask || s.schedulerVersion == 0 || s.interactionVersion == 0 ||
			(rule.checkSelection != nil && rule.checkSelection(next) != nil) || row.Budget.LimitedSteps ||
			(row.Op == "create" && next.BackendRef != "") ||
			(row.Op == "resume" && (!first.started || !rule.validReference(next.BackendRef) ||
				next.BackendRef != first.selection.BackendRef || next.Permission != first.selection.Permission)) {
			return fmt.Errorf("invalid committed %s admission", rule.name)
		}
	} else if next.BackendRef != row.TaskID || !rule.validReference(next.BackendRef) {
		return errors.New("invalid committed child backend reference")
	} else if next.Driver == driver.NativeID && s.backendRefUsed(row.TaskID, next, "") {
		return errors.New("committed Native child reuses a root backend reference")
	}
	if err := s.checkWorktreeAdmission(row, first, next); err != nil {
		return err
	}
	if first.selection.Driver != "" &&
		(!sameTaskBinding(first.selection, next) || next.CheckPermissionCeiling(first.selection) != nil) {
		return errors.New("committed task binding changed or exceeded its permission ceiling")
	}
	at := time.Time(row.SampledAt)
	// A Native parent can dispatch an official child on its last step.
	// Validate the sampled time and the child's effective ceiling as at admission.
	ceiling := row.Remaining.forDriver(next.Driver)
	if at.IsZero() || row.Remaining.Steps < 0 || !ceiling.available(at) || !row.Budget.available(at) || !row.Budget.within(ceiling) {
		return errors.New("invalid committed task budget or sample")
	}
	for _, id := range path {
		if !row.Remaining.within(s.calls[id].budget) {
			return errors.New("committed sample exceeds an ancestor budget")
		}
	}
	if first.budget.Duration != 0 && !row.Budget.within(first.budget) {
		return errors.New("committed task exceeded its first budget")
	}
	if deadline := time.Time(row.FirstDeadline); !deadline.IsZero() {
		if !first.budget.Deadline.IsZero() || !deadline.Equal(row.Budget.Deadline) {
			return errors.New("invalid committed first task deadline")
		}
	} else if first.budget.Deadline.IsZero() && !row.Budget.Deadline.IsZero() &&
		(row.Remaining.Deadline.IsZero() || row.Budget.Deadline.Before(row.Remaining.Deadline)) {
		return errors.New("missing committed first task deadline")
	}
	return nil
}

func sameTaskBinding(a, b driver.Selection) bool {
	return a.Driver == b.Driver && a.Role == b.Role && a.Model == b.Model && a.Provider == b.Provider
}

// AdmitChild commits one host admission against the active parent's lease.
func (c *Core) AdmitChild(parent ParentRef, req NodeSpec) (AdmittedNode, error) {
	return c.admitChild(context.Background(), parent, req)
}

func (c *Core) admitChild(callCtx context.Context, parent ParentRef, req NodeSpec) (AdmittedNode, error) {
	var none AdmittedNode
	if !idPattern.MatchString(parent.TreeID) {
		return none, selectionFailure(driver.TaskParentMismatch)
	}
	t := c.tree(parent.TreeID)
	defer c.releaseTree(t)
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.lease.Load()
	if r == nil || r.id != parent.RunID {
		return none, selectionFailure(driver.TaskParentMismatch)
	}
	deadline, _ := callCtx.Deadline()
	child, err := c.admitLocked(t, r, parent, driver.TaskWork{Spec: req, Deadline: deadline}, callCtx)
	return child.node, err
}

func (c *Core) admitLocked(t *turnTree, r *turn, parent ParentRef, work driver.TaskWork, callCtx context.Context) (childDispatch, error) {
	var none childDispatch
	if work.Withdraw != nil && work.Withdraw.Err() != nil {
		return none, context.Canceled
	}
	if t.problem != nil {
		return none, t.problem
	}
	c.mu.Lock()
	owner := r.calls[parent.TaskID]
	active := t.lease.Load() == r && owner != nil && owner.ref == parent && owner.held && c.allowedLocked(owner)
	if r.workflowProfiles != nil {
		active = active && owner == r.root
	}
	c.mu.Unlock()
	if !active {
		return none, selectionFailure(driver.TaskParentMismatch)
	}
	s := t.state
	path, err := s.parentPath(parent)
	if err != nil {
		return none, selectionFailure(err)
	}
	// Only official threads have a frozen host-tool registration. Native
	// checks depth and the parent's effective permission in childPolicy.
	if owner.adapter.kind != inProcessDriver && !s.rulesReady(parent.TaskID) ||
		owner.adapter.kind == officialDriver && !s.taskTools(parent.TaskID).TaskRegistered {
		return none, selectionFailure(driver.PermissionUnsupported)
	}
	req, deadline := work.Spec, work.Deadline
	// Cap hosted tools even if a driver omitted its receipt deadline.
	// Direct admissions carry only the caller's own budget request.
	if work.Workflow != nil || work.Prompt != "" || work.Run != nil {
		if limit := time.Now().Add(driver.TaskToolTimeout); deadline.IsZero() || deadline.After(limit) {
			deadline = limit
		}
	}
	var planet *workflowPlanet
	if s.workflow != nil || r.workflowProfiles != nil || work.Workflow != nil {
		req, planet, err = c.planetStep(callCtx, r, parent, work)
		if err != nil {
			return none, err
		}
	}
	id, op := req.TaskID, "resume"
	var first taskNode
	if id == "" {
		op = "create"
	} else {
		var exists bool
		first, exists, err = s.childBinding(id, parent.TaskID, hostTask)
		if err != nil || !exists {
			return none, selectionFailure(driver.TaskParentMismatch)
		}
	}
	snapshot := r.snapshot
	profile, ref, err := c.childProfile(callCtx, r, parent.TaskID, req, first)
	if err != nil {
		return none, err
	}
	if id == "" {
		for {
			id = session.NewID()
			if _, exists := s.nodes[id]; !exists && !s.backendRefUsed("", driver.Selection{Driver: driver.NativeID, BackendRef: id}, "") {
				break
			}
		}
	}
	// A turn default applies only to a new, unpinned child. An explicit
	// model, a fixed planet, a resumed child and a workflow keep their target.
	if model := r.overrides.subagentModel; model != "" && op == "create" && planet == nil &&
		req.Selection.Driver == "" && req.Selection.Model == "" && (profile == nil || profile.Binding.Slot == agentprofile.DefaultSlot) {
		req.Selection.Model = model
	}
	caller := s.childParent(parent.TaskID, owner.adapter)
	var choice childChoice
	if planet != nil {
		choice, err = c.preparePlanetStep(callCtx, r, caller, req, id, profile, planet.node, planet.model)
	} else {
		choice, err = c.prepareChild(snapshot, caller, req, first, id, profile)
	}
	if err != nil {
		return none, selectionFailure(err)
	}
	adapter, selected := choice.adapter, choice.binding.selection
	if planet != nil {
		if owner.adapter.kind == nativeDriver && adapter.kind == nativeDriver && work.RunWorkflow == nil {
			// A separate Native segment would reset the supervisor's step meter.
			return none, selectionFailure(driver.InvalidSelection)
		}
		planet.media, err = c.workflowPlanetMedia(s, planet.attempt.Inputs)
		if err != nil {
			return none, err
		}
	}
	worktreeOwner := s.nodes[parent.TaskID].worktreeOwner
	if choice.mode == isolateWorktree {
		worktreeOwner = id
	}
	at, remaining := c.sampleBudget(r, s, path)
	if !deadline.IsZero() {
		callLimit := remaining
		callLimit.Deadline = deadline.UTC()
		remaining = remaining.intersect(callLimit)
	}
	ceiling := remaining.forDriver(selected.Driver)
	// An official parent has no iteration meter. Its Native descendants
	// still use the configured limit, narrowed by any Native ancestors.
	if steps := snapshot.Chat.MaxIterations; adapter.kind == nativeDriver && steps > 0 && (!ceiling.LimitedSteps || steps < ceiling.Steps) {
		ceiling.Steps, ceiling.LimitedSteps = steps, true
	}
	if first.budget.Duration != 0 {
		ceiling = ceiling.intersect(first.budget)
	}
	budget, err := ceiling.narrow(req.Budget, at)
	if err != nil {
		return none, selectionFailure(err)
	}
	if adapter.kind == officialDriver && req.Budget.Steps != nil {
		// An explicit per-node ceiling cannot be enforced by an official process.
		return none, selectionFailure(driver.SelectionError("step_limit_unsupported"))
	}
	var binding *worktreeBinding
	var retained taskNode
	workspace := r.workspace
	if worktreeOwner != "" {
		gitCtx, cancel := context.WithCancelCause(callCtx)
		stop := context.AfterFunc(owner.ctx, func() { cancel(context.Cause(owner.ctx)) })
		defer stop()
		defer cancel(nil)
		gitCtx = proctree.WithTeardownContextSource(gitCtx, func() context.Context { return owner.cleanup })
		if op == "create" && choice.mode == isolateWorktree {
			pinned, err := c.pinWorktree(gitCtx, r, id)
			if err != nil {
				return none, err
			}
			binding, workspace = &pinned, ""
		} else {
			retained = s.nodes[worktreeOwner]
			workspace, err = c.verifyRetainedWorktree(gitCtx, retained)
			if err != nil {
				return none, err
			}
		}
	}
	input, err := c.admissionInput(r, id, work.Prompt)
	if err != nil {
		return none, err
	}
	var record profileRecord
	var initialPrompt string
	if profile != nil {
		if op == "create" && planet == nil {
			if err := c.frozenProfiles.Freeze(ref, *profile); err != nil {
				return none, errStorage
			}
		}
		record, initialPrompt = recordProfile(ref, *profile), profile.InitialPrompt
		if planet != nil {
			record = s.workflowGrants.profile(s.workflow.Graph, planet.node.NodeID)
		}
	}
	if !c.canExecute(owner) {
		return none, selectionFailure(driver.TaskParentMismatch)
	}
	if !budget.Deadline.IsZero() && !budget.Deadline.After(time.Now()) {
		return none, selectionFailure(driver.TaskBudgetExceeded)
	}
	if err := callCtx.Err(); err != nil {
		if err == context.DeadlineExceeded {
			return none, selectionFailure(driver.TaskBudgetExceeded)
		}
		return none, err
	}
	depth := len(path)
	row := taskAdmissionRecord{
		RunID: r.id, TaskID: id, ParentID: parent.TaskID, ParentSeq: parent.Seq, Depth: depth, Op: op, Source: hostTask,
		Selection: selectionRecord(selected), SampledAt: utcTime(at.UTC()), Remaining: remaining, Budget: budget,
		WorktreeMode: choice.mode, Worktree: binding, Input: input, Profile: record, OfficialScope: choice.binding.scope,
		Binding:        choice.evidence,
		CandidateCount: choice.candidates.count(),
	}
	if first.budget.Deadline.IsZero() && req.Budget.Deadline != nil {
		row.FirstDeadline = utcTime(budget.Deadline)
	}
	if planet != nil {
		call := ParentRef{TreeID: t.id, RunID: r.id, TaskID: id, Seq: s.view.Seq + 1}
		row.WorkflowAttempt = recordWorkflowAttempt(call, planet.attempt)
		if planet.model != "" {
			row.WorkflowModel = &planet.model
		}
		row.Media = planet.media
	}
	if work.Withdraw != nil && work.Withdraw.Err() != nil {
		return none, context.Canceled
	}
	if err := c.commitWithConfirmation(owner.ctx, owner.cleanup, t, taskAdmitted, row); err != nil {
		if errors.Is(err, errStorage) {
			return none, err
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, driver.TaskBudgetExceeded) {
			return none, selectionFailure(driver.TaskBudgetExceeded)
		}
		if callAppendCanceled(owner.ctx, err) {
			return none, err
		}
		return none, commandError(errStorage, err)
	}
	node := AdmittedNode{
		ParentRef:    ParentRef{TreeID: t.id, RunID: r.id, TaskID: id, Seq: s.view.Seq},
		ParentTaskID: parent.TaskID, Depth: depth, Lineage: append(path, id), Selection: selected, Budget: driver.TaskBudget(budget),
		CompactModel: row.Binding.Compact.Model, Effort: row.Binding.childEffort(),
		PreviousCandidateModel: first.previousCandidateModel,
		Workspace:              workspace, WorktreeKey: retained.worktree.Key, BaseCommit: retained.worktree.BaseCommit,
		CreateMissingSession: op == "resume" && retained.retained.AdmissionSeq != 0 && !first.started,
	}
	c.mu.Lock()
	child := c.newCallLocked(r, node.ParentRef, owner, at, budget, adapter)
	child.binding = choice.binding
	if work.Withdraw != nil {
		c.bindWithdrawalLocked(child, work.Withdraw)
	}
	c.mu.Unlock()
	return childDispatch{call: child, node: node, create: op == "create", planet: planet, candidates: choice.candidates, profileRef: ref, initialPrompt: initialPrompt}, nil
}

func (c *Core) sampleBudget(r *turn, s *treeState, path []string) (time.Time, budgetRecord) {
	rootID := path[0]
	at := time.Now()
	actual := s.calls[rootID].budget
	for _, id := range path {
		projected := s.calls[id]
		limit := projected.budget
		c.mu.Lock()
		call := r.calls[id]
		c.mu.Unlock()
		sample, metered := call.sampleMeter()
		if metered && sample.At.After(at) {
			at = sample.At
		}
		c.mu.Lock()
		if !metered {
			limit.Duration = call.remainingDuration(at)
		} else {
			if call.clock == nil {
				c.tightenMeterBudgetLocked(call, sample)
				sample.Remaining.Duration = call.remainingDuration(at)
			}
			limit = limit.intersect(budgetRecord(sample.Remaining))
		}
		c.mu.Unlock()
		actual = actual.intersect(limit)
	}
	return at, actual
}

func (c *Core) selectChild(snapshot *providerconfig.Snapshot, req NodeSpec, parent driver.Selection, first taskNode) (driver.Selection, driverAdapter, error) {
	selected := req.Selection
	if selected.Driver == "" {
		var err error
		selected, err = chooseTaskModel(snapshot, selected, parent, first.selection)
		if err != nil {
			return driver.Selection{}, driverAdapter{}, err
		}
	}
	id := selected.Driver
	if first.selection.Driver != "" {
		id = first.selection.Driver
	}
	adapter, ok := c.drivers.lookup(id)
	if !ok {
		return driver.Selection{}, driverAdapter{}, driver.UnknownDriver
	}
	if err := adapter.restrict(snapshot, selected.Model); err != nil {
		return driver.Selection{}, driverAdapter{}, err
	}
	if !adapter.caps.CanBeChild {
		return driver.Selection{}, driverAdapter{}, driver.PermissionUnsupported
	}
	provider, _, valid := driver.SplitModelRef(selected.Model)
	if !valid || provider != selected.Provider || !driver.ValidRole(selected.Role) || !selected.RequestedMode.Valid() {
		return driver.Selection{}, driverAdapter{}, driver.InvalidSelection
	}
	if first.selection.Driver != "" && !sameTaskBinding(first.selection, selected) {
		return driver.Selection{}, driverAdapter{}, driver.BindingMismatch
	}
	return selected, adapter, nil
}

func (c *Core) chooseChild(snapshot *providerconfig.Snapshot, adapter driverAdapter, req NodeSpec, selected, parent driver.Selection, first taskNode, id string, atLimit, isolated bool) (driver.Selection, error) {
	if first.source == nativeTask && adapter.kind != nativeDriver {
		return driver.Selection{}, driver.InvalidSelection
	}
	if !snapshot.HasRole(selected.Role) {
		return driver.Selection{}, driver.UnknownRole
	}
	if selected.Role == driver.RoleWeb && !snapshot.Chat.WebEnabled() {
		return driver.Selection{}, driver.PermissionEscalation
	}
	ancestor := parent.Permission
	official := adapter.kind == officialDriver
	if official && (selected.RequestedMode == driver.Plan || selected.Role == driver.RoleExplore || parent.Mode == driver.Plan) {
		return driver.Selection{}, driver.StrictPlanUnsupported
	}
	if isolated {
		if adapter.kind != nativeDriver || req.Permission != nil && *req.Permission&driver.WorktreeForbiddenEffects != 0 {
			return driver.Selection{}, driver.PermissionUnsupported
		}
		ancestor &^= driver.WorktreeForbiddenEffects
	}
	if first.selection.Driver != "" {
		ancestor &= first.selection.Permission
	}
	if req.Permission != nil && *req.Permission&^ancestor != 0 {
		if official {
			return driver.Selection{}, driver.PermissionUnsupported
		}
		return driver.Selection{}, driver.PermissionEscalation
	}
	// A verified Native session may narrow the mode of its current call.
	if parent.Mode == driver.Plan || first.selection.Mode == driver.Plan || (adapter.kind == nativeDriver && selected.Mode == driver.Plan) {
		ancestor &^= driver.MutatingEffects
	}
	requested := providerconfig.EffectPermissions(snapshot.Chat, snapshot.MCP)
	if req.Permission != nil {
		requested &= *req.Permission
	}
	if atLimit || first.source == nativeTask {
		requested &^= driver.Task
	} else if !adapter.caps.HostTasks {
		if req.Permission != nil && requested&driver.Task != 0 {
			return driver.Selection{}, driver.PermissionUnsupported
		}
		requested &^= driver.Task
	}
	if official && !c.log.Persistent() {
		return driver.Selection{}, persistentDriverError(adapter.name)
	}
	if selected.PermissionTier == "" {
		selected.PermissionTier = parent.EffectiveTier()
		// A resumed child can have a narrower tier than its current parent,
		// for example when the official instance requires approvals.
		if first.selection.Driver != "" && selected.PermissionTier == driver.TierFull {
			selected.PermissionTier = first.selection.EffectiveTier()
		}
	}
	// A frozen profile keeps its requested mode even when its parent
	// forces a read-only effective mode.
	if selected.PermissionTier == driver.TierPlan && selected.RequestedMode == driver.Agent &&
		ancestor&driver.MutatingEffects == 0 {
		selected.PermissionTier = driver.TierWork
	}
	selected.PermissionRules = snapshot.PermissionRules.Summary()
	selected, err := selected.Admit(adapter.caps, driver.Admission{
		Ancestor: ancestor, Requested: requested, Ceiling: &parent, Resume: req.TaskID != "", ApprovalBridge: c.bindInteractions != nil,
	})
	if err != nil {
		return driver.Selection{}, err
	}
	if first.selection.Driver != "" {
		if err := selected.CheckPermissionCeiling(first.selection); err != nil {
			return driver.Selection{}, err
		}
	}
	if adapter.checkSelection != nil {
		if err := adapter.checkSelection(selected); err != nil {
			return driver.Selection{}, err
		}
	}
	selected.BackendRef = id
	if official {
		selected.BackendRef = ""
		if req.TaskID != "" {
			if !first.started {
				return driver.Selection{}, driver.TaskNotResumable
			}
			if !adapter.validRef(first.selection.BackendRef) {
				return driver.Selection{}, driver.BindingMismatch
			}
			if selected.Permission != first.selection.Permission {
				return driver.Selection{}, driver.PermissionUnsupported
			}
			selected.BackendRef = first.selection.BackendRef
		}
	}
	if req.Selection.BackendRef != "" && req.Selection.BackendRef != selected.BackendRef {
		return driver.Selection{}, driver.BindingMismatch
	}
	return selected, nil
}

func chooseTaskModel(snapshot *providerconfig.Snapshot, requested, parent, saved driver.Selection) (driver.Selection, error) {
	if saved.Driver != "" {
		if (requested.Role != "" && requested.Role != saved.Role) || (requested.Model != "" && requested.Model != saved.Model) {
			return driver.Selection{}, driver.BindingMismatch
		}
		saved.RequestedMode = parent.Mode
		return saved, nil
	}
	if requested.Role == "" {
		requested.Role = driver.RoleGeneral
	}
	if requested.Model == "" {
		requested.Model = snapshot.TaskModel(parent.Model, requested.Role)
	}
	driverID, err := snapshot.ModelDriver(requested.Model)
	if err != nil {
		return driver.Selection{}, err
	}
	requested.Driver = driverID
	requested.Provider, _, _ = driver.SplitModelRef(requested.Model)
	requested.RequestedMode = parent.Mode
	return requested, nil
}
