package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	runStarted        = "run.started"
	taskAdmitted      = "task.admitted"
	candidateSwitched = "candidate.switched"
	worktreeAllocated = "worktree.allocated"
	taskState         = "task.state"
	taskCancel        = "task.cancel_requested"
	driverOutput      = "driver.event"
	rulesApplied      = "rules.applied"
	handoffApplied    = "handoff.applied"
	backendProgress   = "backend.progress"
	backendBaseline   = "backend.baseline"
	runFinished       = "run.finished"
	rootRenamed       = "root.renamed"
	rootArchived      = session.RootArchived
	rootUnarchived    = "root.unarchived"
	rootPinned        = "root.pinned"
	rootUnpinned      = "root.unpinned"

	running   = "running"
	queued    = "queued"
	waiting   = "waiting"
	completed = "completed"
	failed    = "failed"
	cancelled = "cancelled"

	partialTextLimit = 8 * 1024
)

const (
	errNotFound          = localipc.CommandError("not_found")
	errUnsupportedTree   = localipc.CommandError("unsupported_session")
	errWorkspaceMismatch = localipc.CommandError("workspace_mismatch")
	errRunBusy           = localipc.CommandError("run_busy")
	errRunUnresolved     = localipc.CommandError("run_unresolved")
	errStorage           = localipc.CommandError("storage_error")
)

var (
	idPattern           = regexp.MustCompile(`^[0-9a-f]{32}$`)
	longestSubscription = strings.Repeat("s", 64)
)

type treeLog interface {
	Persistent() bool
	Append(context.Context, session.TreeDelta) (session.TreeEvent, error)
	Database() *session.SQLiteStore
	RecentTrees(context.Context, string, bool, *session.TreeRow, int) ([]session.TreeRow, error)
	CheckpointFull(context.Context) error
	NativeOwner(context.Context, string) (string, error)
	WalkCommitted(context.Context, string, int64, func(session.TreeEvent) error) error
	ConfirmEvent(context.Context, string, session.TreeEvent) (session.TreeEvent, error)
	FirstEvent(context.Context, string) (session.TreeEvent, error)
	ReadPage(context.Context, string, int64, int64, int) ([]session.TreeEvent, error)
	WalkTreePrefix(context.Context, string, int64, func(session.TreeEvent) error) error
	ReadTreeInput(context.Context, session.TreeInputRef) (string, error)
	WriteTreeArtifact(context.Context, session.TreeArtifactRef, string) error
	ReadTreeArtifact(context.Context, session.TreeArtifactRef) (string, error)
}

type turnTree struct {
	rewind          *rewindAuthorization // under mu, single use at exactly one head
	mu              treeLock
	id              string
	state           *treeState
	seeded          bool
	graph           *workflowHistory
	unverified      *handoffRecord       // Resume rejected before run.started, valid at this head only.
	lease           atomic.Pointer[turn] // assigned under mu, also read by contenders
	problem         error
	problemRecorded bool

	refs   int       // protected by Core.mu
	cached bool      // protected by Core.mu
	idle   idleSlot  // protected by Core.mu
	cold   *coldTree // written with both mu and Core.mu held
}

// A cancellation marker can give up waiting for the writer at its cutoff.
type treeLock chan struct{}

func (m treeLock) Lock()   { m <- struct{}{} }
func (m treeLock) Unlock() { <-m }

func (m treeLock) lockUntil(ctx context.Context) bool {
	select {
	case m <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

type treeState struct {
	history            treeHistory
	view               localipc.TreeView
	workspace          string
	workspaceID        string
	archivedAt         string
	pinnedAt           string
	active             string
	instance           string
	lastRun            string
	promptLanguage     promptlang.Language // From the latest committed run.started.
	runs               map[string]string
	runEnds            map[string]int64
	conversation       ConversationProjection
	index              treeIndex
	selection          driver.Selection
	selectionSeq       int64
	firstRoot          driver.Selection
	firstBinding       sessionBinding
	rootProfile        profileRecord
	rootBackends       map[backendIdentity]rootBackend
	codexTurns         map[codexTurn]bool
	agyToolRun         string // a tool step precludes a text-only progress proof
	handoffs           map[string]handoffAttempt
	handoffHistory     handoffHistory
	shared             sharedContextState
	notebook           notebookState
	steers             map[string]steerEntry
	pendingSteers      []string
	steerMedia         bool
	limits             treeLimits
	nodes              map[string]taskNode        // permanent parent edges and first ceilings
	calls              map[string]taskCall        // current run only
	openTools          map[int64]openToolCall     // tool_start sequence, current run only
	ruleStarts         map[string][]turnRuleStart // run ID, then committed start sequence
	recordedRules      bool                       // rules appeared on a root start
	schedulerVersion   int
	worktreeVersion    int
	interactionVersion int
	inputVersion       int
	media              map[string]providerapi.MediaRef
	generatedImages    map[string]bool
	workflowMedia      map[workflowMediaVersion]string
	rootMediaIDs       map[string][]string // ordinary user inputs by Native backend reference
	seedMedia          *providerapi.MediaRef
	seedPortID         string
	workflow           *workflow.Runtime
	workflowRef        workflow.Ref
	workflowDigest     string
	workflowModels     []workflowPlanetModel
	workflowGrants     *workflowPermissions
	strictAcceptance   *bool // nil for trees opened before supervised acceptance
	acceptance         *workflowAcceptance
	gapApproval        workflowGapApproval
	mixedSupplementOK  bool
	taskSummary        *workflowTaskSummary
	workflowResults    map[int64]workflowResultRef
	workflowReworkSeq  int64
}

type startRecord struct {
	Route              *session.RoutingUsage    `json:"routing,omitempty"`
	RunID              string                   `json:"run_id"`
	PromptLanguage     promptlang.Language      `json:"prompt_language,omitempty"`
	InstanceID         string                   `json:"instance_id"`
	Workspace          string                   `json:"workspace"`
	WorkspaceID        string                   `json:"workspace_id"`
	Selection          selectionRecord          `json:"selection,omitzero"`
	Profile            profileRecord            `json:"profile,omitzero"`
	SteeredFrom        *steerSource             `json:"steered_from,omitempty"`
	Handoff            *handoffRecord           `json:"handoff,omitempty"`
	CodexToolsSHA256   string                   `json:"codex_tools_sha256,omitempty"`
	Rules              *rulesRecord             `json:"rules,omitempty"`
	Limits             *treeLimits              `json:"tree_limits,omitempty"`
	Budget             *budgetRecord            `json:"budget,omitempty"`
	SchedulerVersion   int                      `json:"scheduler_version,omitempty"`
	WorktreeVersion    int                      `json:"worktree_version,omitempty"`
	InteractionVersion int                      `json:"interaction_version,omitempty"`
	ACPProfile         *acpProfileRecord        `json:"acp_profile,omitempty"`
	OfficialScope      officialScope            `json:"official_scope,omitempty"`
	Binding            sessionBinding           `json:"session_binding,omitzero"`
	CandidateCount     int                      `json:"candidate_count,omitempty"`
	WorkflowVersion    int                      `json:"workflow_version,omitempty"`
	WorkflowRef        workflow.Ref             `json:"workflow_ref,omitzero"`
	WorkflowDigest     string                   `json:"workflow_digest,omitempty"`
	WorkflowGraph      *workflow.ExecutionGraph `json:"workflow_graph,omitempty"`
	WorkflowModels     []workflowPlanetModel    `json:"workflow_models,omitempty"`
	WorkflowGrants     *workflowPermissions     `json:"workflow_permissions,omitempty"`
	StrictAcceptance   *bool                    `json:"strict_acceptance,omitempty"`
	WorkflowAmendment  *workflowPlanetModel     `json:"workflow_amendment,omitempty"`
	WorkflowAttempt    *workflowAttemptRecord   `json:"workflow_attempt,omitempty"`
	WorkflowControl    *workflow.Control        `json:"workflow_control,omitempty"`
	Media              *providerapi.MediaRef    `json:"media,omitempty"`       // single input or workflow seed
	Attachments        []providerapi.MediaRef   `json:"attachments,omitempty"` // ordered ordinary multi-image input
	SeedPortID         string                   `json:"seed_port_id,omitempty"`
	OutputModality     string                   `json:"output_modality,omitempty"`
	InputVersion       int                      `json:"input_version,omitempty"`
	Input              *inputRecord             `json:"input,omitempty"`
}

func (r startRecord) validIdentity() bool {
	return idPattern.MatchString(r.RunID) && idPattern.MatchString(r.InstanceID) &&
		r.Workspace != "" && utf8.ValidString(r.Workspace) && r.WorkspaceID != "" && utf8.ValidString(r.WorkspaceID)
}

type outputRecord struct {
	ContextBinding     string                  `json:"binding_seq,omitempty"`
	Failure            *providerapi.Failure    `json:"failure,omitempty"`
	PlanetFailure      *localipc.PlanetFailure `json:"planet_failure,omitempty"`
	CandidateExhausted *candidateExhaustion    `json:"candidate_exhausted,omitempty"`
	RunID              string                  `json:"run_id"`
	Event              driver.Event            `json:"event"`
	Shared             *sharedEvidence         `json:"shared,omitempty"`
	Selection          selectionRecord         `json:"selection,omitzero"`
	Rules              *rulesRecord            `json:"rules,omitempty"`
	AdmissionSeq       *int64                  `json:"admission_seq,omitempty"`
	ReclaimScope       string                  `json:"reclaim_scope,omitempty"`
	ReclaimError       string                  `json:"reclaim_error,omitempty"`
	BackendInterrupted bool                    `json:"backend_interrupted,omitempty"`
	Outputs            []workflow.Output       `json:"outputs,omitempty"`
	Review             string                  `json:"review,omitempty"`
	FindingFailed      bool                    `json:"finding_failed,omitempty"`
	WorkflowResult     *workflowResultRecord   `json:"workflow_result,omitempty"`
	Media              *providerapi.MediaRef   `json:"media,omitempty"`
}

type finishRecord struct {
	Failure            *providerapi.Failure  `json:"failure,omitempty"`
	CandidateExhausted *candidateExhaustion  `json:"candidate_exhausted,omitempty"`
	RunID              string                `json:"run_id"`
	State              string                `json:"state"`
	AgyConversationID  string                `json:"agy_conversation_id,omitempty"`
	Error              string                `json:"error,omitempty"`
	ReclaimScope       string                `json:"reclaim_scope,omitempty"`
	ReclaimError       string                `json:"reclaim_error,omitempty"`
	BackendInterrupted bool                  `json:"backend_interrupted,omitempty"`
	Usage              *providerapi.Usage    `json:"usage,omitempty"`
	NeedsDecision      *workflow.Decision    `json:"needs_decision,omitempty"`
	RunResolution      string                `json:"run_resolution,omitempty"`
	WorkflowResolution *workflow.Resolution  `json:"workflow_resolution,omitempty"`
	Media              *providerapi.MediaRef `json:"media,omitempty"`
}

func (c *Core) tree(id string) *turnTree {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.trees[id]
	if t == nil {
		t = &turnTree{id: id, mu: make(treeLock, 1)}
		c.trees[id] = t
	}
	c.acquireTreeLocked(t)
	return t
}

func (c *Core) releaseTree(t *turnTree) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t.refs--
	if t.refs != 0 {
		return
	}
	if !t.cached {
		delete(c.trees, t.id)
	} else if c.treeCache != nil && !c.closing && t.cold == nil {
		c.queueIdleLocked(t)
	}
}

func (c *Core) retainTree(t *turnTree) {
	c.mu.Lock()
	t.cached = true
	c.mu.Unlock()
}

// The caller holds t.mu. Late driver callbacks can still inspect this object.
// Drop the projection but keep the same lock until the last releaseTree.
func (c *Core) invalidateTree(t *turnTree) {

	t.dropWorkflowHistory()
	t.rewind = nil
	t.state, t.seeded, t.unverified = emptyTree(t.id), false, nil
	c.mu.Lock()
	t.cached = false
	t.cold = nil
	c.mu.Unlock()
}

func (c *Core) stopTree(t *turnTree, err error) error {
	if t.problem == nil {
		t.problem = commandError(errStorage, err)
		t.dropWorkflowHistory()
		t.rewind = nil
		c.mu.Lock()
		if r := t.lease.Load(); r != nil && r.root != nil {
			trigger := time.Now()
			var signal driver.Cancellation
			if errors.As(err, &signal) {
				trigger = signal.At
			}
			c.cancelCallLocked(r.root, cancelFailure, driver.Cancellation{At: trigger, Cause: t.problem})
			c.grantSlotsLocked()
		}
		c.mu.Unlock()
		c.retainTree(t)
	}
	if !t.problemRecorded && c.recordShutdownError(t.problem) {
		t.problemRecorded = true
	}
	return t.problem
}

func emptyTree(id string) *treeState {
	return &treeState{
		history: treeHistory{bytes: 8192},
		view:    localipc.TreeView{TreeID: id}, runs: make(map[string]string), nodes: make(map[string]taskNode),
		ruleStarts: make(map[string][]turnRuleStart), rootBackends: make(map[backendIdentity]rootBackend),
		steers: make(map[string]steerEntry), handoffs: make(map[string]handoffAttempt), runEnds: make(map[string]int64),
		media: make(map[string]providerapi.MediaRef), rootMediaIDs: make(map[string][]string),
		generatedImages: make(map[string]bool), workflowMedia: make(map[workflowMediaVersion]string),
	}
}

// loadTree runs with t.mu held. The local lease owns the in-memory head
// until it is released. An idle tree can still advance on disk.
func (c *Core) loadTree(t *turnTree) (*treeState, error) {
	return c.loadTreeChecked(t, nil)
}

func (c *Core) loadTreeChecked(t *turnTree, check func(*treeState) error) (*treeState, error) {
	if t.lease.Load() == nil {
		return c.syncTreeChecked(c.life, t, nil, check)
	}
	if check != nil {
		return t.state, check(t.state)
	}
	return t.state, nil
}

// syncTree validates and confirms the whole new boundary before publishing
// any part of it. matchWorkspace, when supplied, gates the first cold event.
// The caller holds t.mu.
func (c *Core) syncTree(ctx context.Context, t *turnTree, matchWorkspace func(path, id string) bool) (*treeState, error) {
	return c.syncTreeChecked(ctx, t, matchWorkspace, nil)
}

// checkHead sees the confirmed projection, including an unchanged head, before
// either a cold seed or any incremental events become visible.
func (c *Core) syncTreeChecked(ctx context.Context, t *turnTree, matchWorkspace func(path, id string) bool, checkHead func(*treeState) error) (*treeState, error) {
	state := t.state
	incremental := t.seeded && t.cold == nil
	if !incremental {
		state = emptyTree(t.id)
	}
	if t.problem != nil {
		return nil, t.problem
	}

	type publication struct {
		row     session.TreeEvent
		history treeHistory
		view    treeProjection
		record  any
	}
	var pending []publication
	var last session.TreeEvent
	err := c.log.WalkCommitted(ctx, t.id, state.view.Seq, func(row session.TreeEvent) error {
		if incremental && len(pending) == 0 {
			draft := *state
			draft.conversation = state.conversation.clone()
			draft.shared = state.shared.clone()
			draft.notebook = state.notebook.clone()
			draft.workflowResults = maps.Clone(state.workflowResults)
			draft.steers = maps.Clone(state.steers)
			draft.pendingSteers = slices.Clone(state.pendingSteers)
			draft.handoffHistory.recent[0].steers = slices.Clip(state.handoffHistory.recent[0].steers)
			draft.runs = maps.Clone(state.runs)
			draft.runEnds = maps.Clone(state.runEnds)
			draft.nodes = maps.Clone(state.nodes)
			draft.calls = maps.Clone(state.calls)
			draft.openTools = maps.Clone(state.openTools)
			draft.ruleStarts = maps.Clone(state.ruleStarts)
			draft.rootBackends = maps.Clone(state.rootBackends)
			draft.codexTurns = maps.Clone(state.codexTurns)
			draft.handoffs = maps.Clone(state.handoffs)
			draft.media = maps.Clone(state.media)
			draft.generatedImages = maps.Clone(state.generatedImages)
			draft.workflowMedia = maps.Clone(state.workflowMedia)
			draft.rootMediaIDs = maps.Clone(state.rootMediaIDs)
			for backend, ids := range draft.rootMediaIDs {
				draft.rootMediaIDs[backend] = slices.Clip(ids)
			}
			// Receipts and task ends can mutate starts only in the active run.
			if state.active != "" {
				draft.ruleStarts[state.active] = slices.Clone(state.ruleStarts[state.active])
			}
			state = &draft
		}
		if row.Seq == 1 && row.Type != runStarted {
			return errUnsupportedTree
		}
		record, err := decodeVersionedTreeRecord(row, state.interactionVersion)
		if err != nil {
			return err
		}
		view, err := state.project(row.Seq, record, c.history)
		if err != nil {
			return c.stopTree(t, err)
		}
		if row.Seq == 1 && matchWorkspace != nil {
			start := record.(startRecord)
			if !matchWorkspace(start.Workspace, start.WorkspaceID) {
				return errNotFound
			}
		}
		if c.treeCache != nil {
			state.history.add(row)
			if t.cold != nil && row.Seq == t.cold.head && state.history.proof != t.cold.proof {
				return session.ErrTreeCorrupt
			}
		}
		public, _, err := checkedTreePayload(view, row.Type, record, row.Payload)
		if err != nil {
			return err
		}
		state.applyCommitted(view, record, c.history, row.At)
		last = row
		if incremental {
			row.Payload = public
			pending = append(pending, publication{row: row, view: view, record: record, history: state.history})
		}
		return nil
	})
	if !t.seeded && errors.Is(err, fs.ErrNotExist) {
		return nil, errNotFound
	}
	if err != nil {
		if errors.Is(err, errUnsupportedTree) || errors.Is(err, errNotFound) {
			return nil, err
		}
		return nil, commandError(errStorage, err)
	}
	if t.cold != nil && last.Seq < t.cold.head {
		return nil, commandError(errStorage, session.ErrTreeCorrupt)
	}
	if last.Seq != 0 {
		if _, err := c.confirmTreeEvent(ctx, t, last); err != nil {
			return nil, commandError(errStorage, err)
		}
		if err := context.Cause(ctx); err != nil {
			return nil, commandError(errStorage, err)
		}
	}
	if checkHead != nil {
		if err := checkHead(state); err != nil {
			return nil, err
		}
	}
	if last.Seq == 0 {
		return state, nil
	}
	if incremental {
		for _, event := range pending {
			if err := c.server.Publish(t.id, ipcEvent(t.id, event.row, event.record), event.view.TreeView); err != nil {
				return nil, c.stopTree(t, err)
			}
			t.state.apply(event.view, event.record, c.history)
			t.state.history = event.history
			c.publishWorkflow(t)
		}
		// The draft already assembled the entire conversation suffix.
		t.state.conversation = state.conversation
		t.state.index = state.index
		return t.state, nil
	}
	if t.cold != nil {
		err = c.server.RestoreTree(t.id, t.cold.head, state.view)
	} else {
		err = c.server.Seed(t.id, state.view.Seq, state.view)
	}
	if err != nil {
		return nil, c.stopTree(t, err)
	}
	t.state = state
	t.seeded = true
	c.publishWorkflow(t)
	c.mu.Lock()
	t.cached, t.cold = true, nil
	c.mu.Unlock()

	return state, nil
}

func decodeTreeRecord(row session.TreeEvent) (any, error) {
	return decodeVersionedTreeRecord(row, 0)
}

type strictCost providerapi.Cost

func (c *strictCost) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"currency": &c.Currency, "micros": &c.Micros,
	}, nil)
}

type strictUsage providerapi.Usage

func (u *strictUsage) UnmarshalJSON(raw []byte) error {
	var cost strictCost
	err := decodeRecordFields(raw, nil, map[string]any{
		"input_tokens": &u.InputTokens, "output_tokens": &u.OutputTokens, "total_tokens": &u.TotalTokens,
		"cache_read_tokens": &u.CacheReadTokens, "cache_write_tokens": &u.CacheWriteTokens, "cost": &cost,
		"reported": &u.Reported, "reasoning_tokens": &u.ReasoningTokens,
	})
	if err == nil {
		u.Cost = providerapi.Cost(cost)
	}
	return err
}

type strictDriverEvent driver.Event

func (e *strictDriverEvent) UnmarshalJSON(raw []byte) error {
	var usage *strictUsage
	err := decodeRecordFields(raw, map[string]any{"type": &e.Type}, map[string]any{
		"task_id": &e.TaskID, "purpose": &e.Purpose, "text": &e.Text,
		"tool": &e.Tool, "tool_call_seq": (*driver.ToolCallSequence)(&e.ToolCallSeq), "usage": &usage, "state": &e.State,
		"context_usage": &e.ContextUsage, "plan": &e.Plan, "commands": &e.Commands, "notification": &e.Notification,
	})
	if err == nil && usage != nil {
		u := providerapi.Usage(*usage)
		e.Usage = &u
	}
	return err
}

func decodeVersionedTreeRecord(row session.TreeEvent, interactions int) (any, error) {
	// These envelopes carry identifiers outside the nested template codecs,
	// including seed ports, attempt nodes, model assignments and rework edges.
	if (row.Type == runStarted || row.Type == taskAdmitted || row.Type == workflowReworked || row.Type == backendProgress || row.Type == handoffCompacted || row.Type == contextRecall) && !driver.ValidJSONUnicode(row.Payload) {
		return nil, errors.New("invalid Unicode in committed admission or workflow record")
	}
	switch row.Type {
	case backendBaseline:
		var r usageBaselineRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &r.RunID, "task_id": &r.TaskID, "admission_seq": &r.AdmissionSeq,
			"backend_ref": &r.BackendRef, "total": &r.Total,
		}, nil)
		return r, err
	case modelCalled:
		var r modelCallRecord
		if !driver.ValidJSONUnicode(row.Payload) {
			return nil, driver.BindingMismatch
		}
		err := decodeRecordFields(row.Payload, map[string]any{"run_id": &r.RunID, "task_id": &r.TaskID, "admission_seq": &r.AdmissionSeq,
			"provider_id": &r.ProviderID, "model_ref": &r.ModelRef, "model_id": &r.ModelID, "purpose": &r.Purpose, "inclusive_prompt": &r.Inclusive},
			map[string]any{"budget": &r.Budget, "followup": &r.Followup, "price": &r.Price})
		return r, err
	case modelMeasured:
		var r modelMeasureRecord
		err := decodeRecordFields(row.Payload, map[string]any{"call_seq": &r.CallSeq, "usage": &r.Usage},
			map[string]any{"followup_sha256": &r.FollowupSHA256})
		return r, err
	case notebookUpdated:
		var r notebookRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &r.RunID, "task_id": &r.TaskID, "start_seq": &r.StartSeq, "binding_seq": &r.BindingSeq,
			"call_seq": &r.CallSeq, "section": &r.Section, "version": &r.Version, "input": &r.Input,
		}, nil)
		return r, err
	case contextRecall:
		var record recallRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "start_seq": &record.StartSeq,
			"backend_ref": &record.BackendRef, "refs": &record.Refs,
		}, nil)
		return record, err
	case contextReceived:
		var record receivedRecord
		err := decodeRecordFields(row.Payload, map[string]any{"recall_seq": &record.RecallSeq}, nil)
		return record, err
	case handoffCompacted:
		var record compactedRecord
		err := json.Unmarshal(row.Payload, &record)
		return record, err
	case backendProgress:
		var record progressRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "start_seq": &record.StartSeq,
			"backend_ref": &record.BackendRef, "point": &record.Point,
		}, nil)
		return record, err
	case contextChanged:
		var record contextChange
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "admission_seq": &record.AdmissionSeq,
			"ref": &record.Ref, "op": &record.Op,
		}, map[string]any{"input": &record.Input, "scope": &record.Scope})
		return record, err
	case steerQueued:
		var r steerQueuedRecord
		err := decodeRecordFields(row.Payload, map[string]any{"run_id": &r.RunID, "steer_id": &r.SteerID, "start_seq": &r.StartSeq, "binding_seq": &r.BindingSeq, "input": &r.Input}, nil)
		return r, err
	case steerState:
		var r steerStateRecord
		err := decodeRecordFields(row.Payload, map[string]any{"run_id": &r.RunID, "steer_id": &r.SteerID, "state": &r.State}, nil)
		return r, err
	case rootArchived, rootUnarchived, rootPinned, rootUnpinned:
		return rootStateRecord{kind: row.Type, at: row.At}, decodeRecordFields(row.Payload, nil, nil)
	case rootRenamed:
		return decodeRename(row.Payload)
	case runStarted:
		var record startRecord
		var version, worktrees, interactions, inputs, graphVersion, count *int
		var digest, seedPortID, outputModality, codexTools *string
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "instance_id": &record.InstanceID,
			"workspace": &record.Workspace, "workspace_id": &record.WorkspaceID,
		}, map[string]any{"routing": &record.Route, "selection": &record.Selection, "profile": &record.Profile, "rules": &record.Rules, "tree_limits": &record.Limits,
			"budget": &record.Budget, "scheduler_version": &version, "worktree_version": &worktrees,
			"interaction_version": &interactions, "handoff": &record.Handoff, "steered_from": &record.SteeredFrom, "acp_profile": &record.ACPProfile,
			"official_scope":     &record.OfficialScope,
			"session_binding":    &record.Binding,
			"codex_tools_sha256": &codexTools,
			"prompt_language":    &record.PromptLanguage,
			"candidate_count":    &count,
			"workflow_version":   &graphVersion, "workflow_ref": &record.WorkflowRef, "workflow_digest": &digest,
			"workflow_graph": &record.WorkflowGraph, "workflow_attempt": &record.WorkflowAttempt,
			"workflow_models": &record.WorkflowModels, "workflow_control": &record.WorkflowControl,
			"workflow_permissions": &record.WorkflowGrants,
			"strict_acceptance":    &record.StrictAcceptance,
			"workflow_amendment":   &record.WorkflowAmendment,
			"media":                &record.Media, "attachments": &record.Attachments, "seed_port_id": &seedPortID, "output_modality": &outputModality,
			"input_version": &inputs, "input": &record.Input})
		if err == nil && codexTools != nil {
			if !ruleHashPattern.MatchString(*codexTools) {
				return nil, errors.New("invalid committed Codex registration digest")
			}
			record.CodexToolsSHA256 = *codexTools
		}
		if err == nil && count != nil {
			if *count < 2 {
				return nil, driver.BindingMismatch
			}
			record.CandidateCount = *count
		}
		if err == nil && outputModality != nil {
			if *outputModality != agentprofile.Image {
				return nil, errors.New("invalid committed output modality")
			}
			record.OutputModality = *outputModality
		}
		if err == nil && seedPortID != nil {
			if !driver.ValidProfileID(*seedPortID) {
				return nil, errors.New("invalid committed seed port")
			}
			record.SeedPortID = *seedPortID
		}
		if err == nil && graphVersion != nil {
			if *graphVersion != workflowVersion {
				return nil, errors.New("unsupported committed workflow version")
			}
			record.WorkflowVersion = *graphVersion
		}
		if err == nil && digest != nil {
			if !driver.ValidProfileRevision(*digest) {
				return nil, errors.New("invalid committed workflow digest")
			}
			record.WorkflowDigest = *digest
		}
		if err == nil && version != nil {
			record.SchedulerVersion = *version
			if *version != schedulerVersion {
				return nil, errors.New("unsupported committed scheduler version")
			}
		}
		if err == nil && worktrees != nil {
			record.WorktreeVersion = *worktrees
			if *worktrees != worktreeVersion {
				return nil, errors.New("unsupported committed worktree version")
			}
		}
		if err == nil && interactions != nil {
			record.InteractionVersion = *interactions
			if *interactions != interactionVersion {
				return nil, errors.New("unsupported committed interaction version")
			}
		}
		if err == nil && inputs != nil {
			record.InputVersion = *inputs
			if *inputs != inputVersion {
				return nil, errors.New("unsupported committed input version")
			}
		}
		return record, err
	case taskAdmitted:
		var record taskAdmissionRecord
		err := json.Unmarshal(row.Payload, &record)
		return record, err
	case candidateSwitched:
		var record candidateSwitchRecord
		var registration *string
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "admission_seq": &record.AdmissionSeq,
			"selection": &record.Selection, "session_binding": &record.Binding, "rules": &record.Rules,
		}, map[string]any{"official_scope": &record.OfficialScope, "acp_profile": &record.ACPProfile, "codex_tools_sha256": &registration})
		if registration != nil {
			if !ruleHashPattern.MatchString(*registration) {
				return nil, driver.BindingMismatch
			}
			record.CodexToolsSHA256 = *registration
		}
		return record, err
	case workflowSeeded:
		var record workflowSeedRecord
		err := decodeRecordFields(row.Payload, map[string]any{"root": &record.Root, "outputs": &record.Outputs},
			map[string]any{"task_summary_source": &record.TaskSummarySource})
		return record, err
	case workflowReworked:
		var record workflowReworkRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"root": &record.Root, "edge_id": &record.EdgeID, "review_seq": &record.ReviewSeq,
		}, nil)
		return record, err
	case workflowEffectStarted:
		var r workflowEffectRecord
		err := decodeRecordFields(row.Payload, map[string]any{"child": &r.Child, "tool_start_seq": &r.ToolStartSeq}, nil)
		return r, err
	case workflowDecisionRequested:
		var r workflowDecisionRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"root": &r.Root, "expected_state_seq": &r.ExpectedStateSeq, "input": &r.Input,
		}, nil)
		return r, err
	case workflowSupplemented:
		var r workflowSupplementRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"root": &r.Root, "expected_state_seq": &r.ExpectedStateSeq, "input": &r.Input,
		}, nil)
		return r, err
	case workflowFollowupSaved:
		var r workflowFollowupRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"root": &r.Root, "expected_state_seq": &r.ExpectedStateSeq, "call_seq": &r.CallSeq, "input": &r.Input,
		}, nil)
		return r, err
	case workflowArtifactRead:
		var r workflowArtifactReadRecord
		if !driver.ValidJSONUnicode(row.Payload) {
			return nil, driver.NotebookFailed
		}
		err := decodeRecordFields(row.Payload, map[string]any{
			"root": &r.Root, "binding_seq": &r.BindingSeq, "call_seq": &r.CallSeq, "result_seq": &r.ResultSeq,
			"node_id": &r.NodeID, "attempt_no": &r.AttemptNo, "port_id": &r.PortID, "sha256": &r.SHA256,
			"offset": &r.Offset, "end": &r.End,
		}, nil)
		return r, err
	case workflowRequirementsRead, workflowRequirementsAck:
		var r workflowAckRecord
		fields := map[string]any{"root": &r.Root, "binding_seq": &r.BindingSeq, "call_seq": &r.CallSeq, "through_seq": &r.ThroughSeq}
		if row.Type == workflowRequirementsRead {
			err := decodeRecordFields(row.Payload, fields, nil)
			return r.workflowReadRecord, err
		}
		fields["receipt_seq"] = &r.ReceiptSeq
		err := decodeRecordFields(row.Payload, fields, nil)
		return r, err
	case workflowCompleteRequested:
		var record workflowCompleteRecord
		if !driver.ValidJSONUnicode(row.Payload) {
			return nil, errors.New("invalid Unicode in workflow acceptance")
		}
		err := decodeRecordFields(row.Payload, map[string]any{"root": &record.Root}, map[string]any{
			"expected_state_seq": &record.ExpectedStateSeq, "checks": &record.Checks,
			"input": &record.Input, "approval_id": &record.ApprovalID,
		})
		return record, err
	case workflowResumeRejected:
		var record workflowResumeRejectedRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"instance_id": &record.InstanceID, "run_id": &record.RunID, "reason": &record.Reason,
		}, nil)
		return record, err
	case workflowTerminated:
		var record workflowTerminatedRecord
		err := decodeRecordFields(row.Payload, map[string]any{"control": &record.Control}, nil)
		return record, err
	case worktreeAllocated:
		var record worktreeAllocationRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "admission_seq": &record.AdmissionSeq,
			"key": &record.Key, "oid": &record.OID, "directory_id": &record.DirectoryID, "registration_id": &record.RegistrationID,
		}, nil)
		return record, err
	case driverOutput:
		var record outputRecord
		var review *string
		event := any(&record.Event)
		if interactions != 0 {
			event = (*strictDriverEvent)(&record.Event)
		}
		err := decodeRecordFields(row.Payload, map[string]any{"run_id": &record.RunID, "event": event},
			map[string]any{"selection": &record.Selection, "rules": &record.Rules, "admission_seq": &record.AdmissionSeq,
				"binding_seq":         &record.ContextBinding,
				"shared":              &record.Shared,
				"candidate_exhausted": &record.CandidateExhausted, "failure": &record.Failure,
				"planet_failure": &record.PlanetFailure,
				"finding_failed": &record.FindingFailed,
				"outputs":        &record.Outputs, "review": &review, "media": &record.Media, "workflow_result": &record.WorkflowResult,
				"reclaim_scope": &record.ReclaimScope, "reclaim_error": &record.ReclaimError, "backend_interrupted": &record.BackendInterrupted})
		if f := record.Failure; f != nil && (record.Event.Type != "task_end" || record.Event.State != driver.TaskFailed ||
			f.Check != "" || f.RuntimeReason == "workflow_supervision") {
			return nil, errors.New("failure requires failed child")
		}
		if record.PlanetFailure != nil && !record.validPlanetEnd(row.Seq) {
			return nil, errors.New("invalid planet failure")
		}
		if err == nil && review != nil {
			if *review == "" {
				return nil, errors.New("empty workflow review")
			}
			record.Review = *review
		}
		return record, err
	case taskState:
		var record taskStateRecord
		var reason *string
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "admission_seq": &record.Seq, "state": &record.State,
		}, map[string]any{"children": &record.Children, "reason": &reason, "failure": &record.Failure})
		if f := record.Failure; f != nil && (record.State != failed || f.Check != "" || f.RuntimeReason != "") {
			return nil, errors.New("failure requires failed task")
		}
		if err == nil && reason != nil {
			if record.State != failed || !driver.ValidTaskStartReason(*reason) {
				return nil, errors.New("invalid task startup failure reason")
			}
			record.Reason = *reason
		}
		return record, err
	case taskCancel:
		var record taskCancelRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "admission_seq": &record.Seq, "reason": &record.Reason,
		}, nil)
		return record, err
	case interactionRequested:
		var record interactionRequestRecord
		var acceptance *string
		err := decodeRecordFields(row.Payload, record.fields(), map[string]any{
			"effects": &record.Effects, "option_count": &record.OptionCount, "multiple": &record.Multiple, "workflow_gate": &record.Gate,
			"acceptance_sha256": &acceptance, "followup": &record.Followup,
		})
		if record.Followup != nil && (acceptance != nil || record.Gate != nil) {
			return nil, driver.BindingMismatch
		}
		if acceptance != nil {
			record.AcceptanceSHA256 = *acceptance
		}
		return record, err
	case interactionAnswered:
		var record interactionAnswerRecord
		err := decodeRecordFields(row.Payload, record.fields(), map[string]any{"decision": &record.Decision})
		return record, err
	case rulesApplied:
		var record rulesReceiptRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "start_seq": &record.StartSeq, "sha256": &record.SHA256,
		}, nil)
		return record, err
	case handoffApplied:
		var record handoffReceiptRecord
		var ref json.RawMessage
		var conversation *string
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "start_seq": &record.StartSeq,
			"backend_ref": &ref, "sha256": &record.SHA256,
		}, map[string]any{"agy_conversation_id": &conversation})
		if err != nil {
			return nil, err
		}
		if json.Unmarshal(ref, &record.BackendRef) != nil || !losslessBackendRef(ref, record.BackendRef) {
			return nil, errors.New("invalid committed handoff backend reference")
		}
		if conversation != nil {
			if !v2OfficialRef.MatchString(*conversation) {
				return nil, errors.New("invalid Antigravity conversation ID")
			}
			record.AgyConversationID = *conversation
		}
		return record, nil
	case runFinished:
		var record finishRecord
		var usage *strictUsage
		var conversation *string
		err := decodeRecordFields(row.Payload, map[string]any{"run_id": &record.RunID, "state": &record.State}, map[string]any{
			"error": &record.Error, "reclaim_scope": &record.ReclaimScope,
			"agy_conversation_id": &conversation,
			"candidate_exhausted": &record.CandidateExhausted, "failure": &record.Failure,
			"run_resolution": &record.RunResolution,
			"needs_decision": &record.NeedsDecision, "workflow_resolution": &record.WorkflowResolution, "media": &record.Media,
			"reclaim_error": &record.ReclaimError, "backend_interrupted": &record.BackendInterrupted, "usage": &usage,
		})
		if err == nil && conversation != nil {
			if !v2OfficialRef.MatchString(*conversation) {
				return nil, errors.New("invalid Antigravity conversation ID")
			}
			record.AgyConversationID = *conversation
		}
		if record.Failure != nil && (record.State != failed || record.Failure.Check != "") {
			return nil, errors.New("failure requires failed run")
		}
		record.Usage = (*providerapi.Usage)(usage)
		return record, err
	default:
		return nil, fmt.Errorf("unexpected Core event type %q", row.Type)
	}
}

// commit serializes projection, durable append and publication under t.mu.
func (c *Core) commit(ctx context.Context, t *turnTree, typ string, record any) error {
	return c.commitWithConfirmation(ctx, c.cutoff, t, typ, record)
}

// A known uncommitted append can be handed off to a live ancestor.
var errAppendDeadline = fmt.Errorf("tree append reached its deadline before committing: %w", context.DeadlineExceeded)

func treeAppendContextError(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		if cause == context.DeadlineExceeded {
			return errAppendDeadline
		}
		return cause
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return errAppendDeadline
	}
	return nil
}

func callAppendCanceled(ctx context.Context, err error) bool {
	return !errors.Is(err, errStorage) && (errors.Is(err, context.Cause(ctx)) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
}

func (c *Core) commitWithConfirmation(ctx, confirmation context.Context, t *turnTree, typ string, record any) error {
	_, err := c.commitTreeRecord(ctx, t, typ, record, func(event session.TreeEvent) (session.TreeEvent, error) {
		return c.confirmTreeEvent(confirmation, t, event)
	})
	return err
}

func (c *Core) confirmTreeEvent(ctx context.Context, t *turnTree, event session.TreeEvent) (session.TreeEvent, error) {
	return c.confirmStoredEvent(ctx, t.id, event)
}

func (c *Core) confirmStoredEvent(ctx context.Context, treeID string, event session.TreeEvent) (session.TreeEvent, error) {
	if err := ctx.Err(); err != nil {
		return session.TreeEvent{}, err
	}
	confirmed, err := c.log.ConfirmEvent(ctx, treeID, event)
	if err != nil {
		return session.TreeEvent{}, err
	}
	// The cleanup cutoff can tighten while the read is in flight. A store
	// can still return a matching row before it observes cancellation.
	if err := ctx.Err(); err != nil {
		return session.TreeEvent{}, err
	}
	if confirmed.Seq != event.Seq || confirmed.At != event.At || confirmed.Type != event.Type ||
		!bytes.Equal(confirmed.Payload, event.Payload) {
		return session.TreeEvent{}, session.ErrTreeCommitUnknown
	}
	return confirmed, nil
}

// preserve is true when the row is committed or its ownership is uncertain.
// An external allocation must survive either outcome, even if publishing fails.
func (c *Core) commitTreeRecord(ctx context.Context, t *turnTree, typ string, record any, confirm func(session.TreeEvent) (session.TreeEvent, error)) (preserve bool, err error) {
	defer func() {
		c.recordTurnDiagnostic(diagnostics.TreeCommit, t.lease.Load(), turnDiagnosticResult(err))
	}()
	stop := func(err error, preserve bool) error {
		if allocation, ok := record.(worktreeAllocationRecord); ok {
			if preserve {
				err = worktreeProblem{key: allocation.Key, status: "checkout preserved, allocation confirmation or publication incomplete", cause: err}
			} else {
				err = fmt.Errorf("worktree %s: %w", allocation.Key, err)
			}
		}
		return c.stopTree(t, err)
	}
	if err := treeAppendContextError(ctx); err != nil {
		return false, err
	}
	state := t.state
	if state.archivedAt != "" && typ != rootUnarchived {
		return false, errSessionArchived
	}
	if row, ok := record.(finishRecord); ok && (t.lease.Load() != nil || state.instance == c.instance) {
		if row.WorkflowResolution != nil {
			return false, errWorkflowDecisionConflict
		}
		if row.RunResolution != "" {
			return false, errHeadConflict
		}
	}
	seq := state.view.Seq + 1
	view, record, err := state.projectRow(seq, record, c.history, true)
	if err != nil {
		return false, commandError(errStorage, err)
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return false, err
	}
	public, input, err := checkedTreePayload(view, typ, record, payload)
	if err != nil {
		return false, err
	}
	appendCtx, err := input.appendContext(ctx)
	if err != nil {
		return false, commandError(errStorage, err)
	}
	if err := treeAppendContextError(ctx); err != nil {
		return false, err
	}
	delta, err := state.treeDelta(appendCtx, c.log.Database(), view, typ, record, payload)
	if err != nil {
		return false, commandError(errStorage, err)
	}
	if r := t.lease.Load(); typ == runStarted && r != nil && r.checkpoint != nil {
		delta.Run.CheckpointMeta = &r.checkpoint.meta
	}
	var reply any = localipc.Empty{}
	switch r := record.(type) {
	case startRecord:
		reply = localipc.StartTurnResult{TreeID: t.id, RunID: r.RunID}
	case steerQueuedRecord:
		reply = localipc.SteerTurnResult{SteerID: r.SteerID, QueuedSeq: seq}
	}
	delta.Receipt = localipc.CommitReceipt(ctx, reply)
	event, err := c.log.Append(appendCtx, delta)
	if errors.Is(err, session.ErrTreeCommitUnknown) {
		localipc.UncertainCommand(ctx)
		if event.Seq != seq || event.Type != typ || !bytes.Equal(event.Payload, payload) {
			return true, stop(errors.Join(err, errors.New("append candidate does not match the pending payload")), true)
		}
		event, err = confirm(event)
		if err != nil {
			return true, stop(errors.Join(session.ErrTreeCommitUnknown, err), true)
		}
	}
	if err != nil {
		if errors.Is(err, session.ErrInvalidTreeInput) {
			return false, err
		}
		if event.Seq == 0 {
			_, stateChange := record.(rootStateRecord)
			finish, _ := record.(finishRecord)
			if (typ == rootRenamed || typ == contextChanged || stateChange || finish.RunResolution != "") && errors.Is(err, session.ErrTreeSeqConflict) {
				return false, errHeadConflict
			}
			if stopped := treeAppendContextError(ctx); stopped != nil && (errors.Is(err, stopped) || errors.Is(err, ctx.Err()) ||
				errors.Is(stopped, context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded)) {
				return false, stopped
			}
			if typ == handoffApplied || typ == handoffCompacted {
				return false, err
			}
		}
		return false, stop(err, false)
	}
	if event.Seq != seq || event.Type != typ || !bytes.Equal(event.Payload, payload) {
		return true, stop(errors.New("committed event does not match the pending projection"), true)
	}
	if !t.seeded {
		if err := c.server.Seed(t.id, 0, state.view); err != nil {
			return true, stop(err, true)
		}
		t.seeded = true
		c.retainTree(t)
	}
	raw := event
	event.Payload = public
	if r := t.lease.Load(); typ == runFinished && r != nil {
		// A peer can submit the next turn as soon as it sees this event.
		// Let admission wait for the locked final snapshot and lease release.
		r.finishing.Store(true)
	}
	if err := c.server.Publish(t.id, ipcEvent(t.id, event, record), view.TreeView); err != nil {
		return true, stop(err, true)
	}
	if change, ok := record.(rootStateRecord); ok {
		change.at = event.At
		record = change
	}
	state.applyCommitted(view, record, c.history, event.At)
	if c.treeCache != nil {
		state.history.add(raw)
	}
	c.publishWorkflow(t)
	return true, nil
}

func ipcEvent(treeID string, row session.TreeEvent, record any) localipc.TreeEvent {
	// Keep the private scope and run binding out of the change notice.
	if change, ok := record.(contextChange); ok && change.Op == turnRewound {
		row.Type = turnRewound
	}
	if row.Type == notebookUpdated || row.Type == workflowSupplemented || row.Type == workflowRequirementsRead || row.Type == workflowRequirementsAck ||
		row.Type == workflowArtifactRead || row.Type == workflowFollowupSaved || row.Type == workflowDecisionRequested || row.Type == workflowEffectStarted {
		row.Type = contextChanged
	}
	return localipc.TreeEvent{
		TreeID: treeID, Seq: row.Seq, At: row.At, Type: row.Type, Payload: row.Payload,
		Candidate: candidateNotice(treeID, row.Seq, record),
	}
}

func checkFrames(view localipc.TreeView, typ string, payload json.RawMessage, record any) error {
	// Use the longest timestamp and subscription ID the committed event can have.
	event := session.TreeEvent{Seq: view.Seq, At: "2000-01-01T00:00:00.123456789Z", Type: typ, Payload: payload}
	if _, err := localipc.EncodeFrame(localipc.Event{SubscriptionID: longestSubscription, Event: ipcEvent(view.TreeID, event, record)}); err != nil {
		return err
	}
	if _, idle := record.(rootStateRecord); !idle && typ != runFinished && typ != rootRenamed && typ != contextChanged && typ != workflowResumeRejected && typ != workflowTerminated {
		if view.Seq == math.MaxInt64 {
			return errors.New("tree cannot reserve a terminal sequence")
		}
		// The next sequence and the longest terminal state can only make
		// this snapshot larger. The terminal event itself has fixed size.
		view.Seq++
		view.TreeState = finishLiveTasks(view.TreeState, cancelled)
	}
	_, err := localipc.EncodeFrame(localipc.Snapshot{SubscriptionID: longestSubscription, View: view})
	return err
}

type treeProjection struct {
	localipc.TreeView
	workflow *workflow.Runtime
}

func (s *treeState) project(seq int64, record any, history v2DriverRules) (treeProjection, error) {
	p, _, err := s.projectRow(seq, record, history, false)
	return p, err
}

func (s *treeState) projectRow(seq int64, record any, history v2DriverRules, writing bool) (treeProjection, any, error) {
	if row, ok := record.(outputRecord); ok && s.workflow != nil {
		if row.Review == workflow.ChangesRequested && row.WorkflowResult == nil && (writing || s.requiresModelFeedback()) {
			return treeProjection{}, nil, errors.New("missing workflow review result")
		}
		safe := s.workflowEvent(row.Event)
		if !writing && safe != row.Event {
			return treeProjection{}, nil, errors.New("private workflow output in committed event")
		}
		row.Event = safe
		record = row
	}
	view, err := s.projectView(seq, record, history)
	if err != nil {
		return treeProjection{}, nil, err
	}
	next, err := s.projectWorkflow(seq, record)
	if err != nil {
		return treeProjection{}, nil, err
	}
	if row, ok := record.(finishRecord); ok && next != nil {
		// A writer takes the result of this single transition. A replay
		// must already contain exactly that result on the terminal row.
		if writing && row.NeedsDecision == nil {
			row.NeedsDecision = next.NeedsDecision
			record = row
		}
		if !sameWorkflowDecision(row.NeedsDecision, next.NeedsDecision) {
			return treeProjection{}, nil, errors.New("workflow decision does not match run settlement")
		}
	}
	return treeProjection{view, next}, record, nil
}

func (s *treeState) projectView(seq int64, record any, history v2DriverRules) (localipc.TreeView, error) {
	var bad localipc.TreeView
	if seq <= 0 || seq != s.view.Seq+1 {
		return bad, errors.New("nonconsecutive Core event sequence")
	}
	if change, ok := record.(rootStateRecord); ok {
		if err := s.checkRootState(change.kind); err != nil {
			return bad, err
		}
	} else if s.archivedAt != "" {
		return bad, errSessionArchived
	}
	view := s.view
	view.Seq = seq
	switch row := record.(type) {
	case usageBaselineRecord:
		if !s.validUsageBaseline(row, history[s.calls[row.TaskID].selection.Driver]) {
			return bad, driver.BindingMismatch
		}
	case modelCallRecord:
		if !s.validModelCall(row) {
			return bad, driver.BindingMismatch
		}
	case modelMeasureRecord:
		if _, ok := addBackendUsage(providerapi.Usage{}, (*providerapi.Usage)(&row.Usage)); !ok || !s.validModelMeasure(row) {
			return bad, driver.BindingMismatch
		}
	case workflowFollowupRecord:
		if !s.validFollowup(seq, row) {
			return bad, driver.BindingMismatch
		}
	case notebookRecord:
		if err := s.checkNotebook(seq, row); err != nil {
			return bad, err
		}
	case recallRecord:
		if err := s.checkRecall(row); err != nil {
			return bad, err
		}
	case receivedRecord:
		if !s.canReceive(row.RecallSeq) {
			return bad, errInvalidShared
		}
	case compactedRecord:
		if plan := s.pendingImport(row); plan == nil || !plan.permits(row.HandoffImportResult) {
			return bad, driver.InvalidHandoff
		}
	case progressRecord:
		if err := s.checkProgress(row, history[s.selection.Driver]); err != nil {
			return bad, err
		}
	case contextChange:
		if err := s.checkContextChange(seq, row); err != nil {
			return bad, err
		}
		if row.Op == turnRewound && row.Scope != "code" {
			view.PartialText = nil
			view.TreeState = slices.Clone(view.TreeState[:1])
		}
	case steerQueuedRecord:
		if err := s.checkSteerQueued(seq, row); err != nil {
			return bad, err
		}
	case steerStateRecord:
		if err := s.checkSteerState(row); err != nil {
			return bad, err
		}
	case renameRecord:
		if s.lastRun == "" || s.active != "" || !localipc.ValidSessionTitle(row.Title) {
			return bad, errors.New("invalid idle root rename")
		}
	case startRecord:
		if r := row.Route; r != nil && (seq != 1 || r.TreeID != view.TreeID || r.WorkspaceKey != workspaceKey(row.WorkspaceID) || !validRoute(*r)) {
			return bad, driver.BindingMismatch
		}
		if s.active != "" || s.runs[row.RunID] != "" || !row.validIdentity() ||
			(s.workspace != "" && (row.Workspace != s.workspace || row.WorkspaceID != s.workspaceID)) {
			return bad, errors.New("invalid run start")
		}
		if err := s.checkSteerSource(row); err != nil {
			return bad, err
		}
		if err := s.checkRootSelection(row, history); err != nil {
			return bad, err
		}
		bound, known := s.rootBackends[identityOf(driver.Selection(row.Selection))]
		registration := row
		if s.workflow != nil {
			// Continuations cannot choose another generation of supervisor tools.
			registration.StrictAcceptance = s.strictAcceptance
		}
		if err := history[row.Selection.Driver].checkRegistration(registration, bound, known); err != nil {
			return bad, err
		}
		if err := s.checkRootRules(row, history); err != nil {
			return bad, err
		}
		rule := history[row.Selection.Driver]
		if err := rule.checkOfficialStart(row, bound, known); err != nil {
			return bad, err
		}
		if err := rule.checkACPProfile(row, bound, known); err != nil {
			return bad, err
		}
		if rule.official && (row.SchedulerVersion != schedulerVersion || row.Budget == nil || row.Budget.LimitedSteps ||
			(rule.requireInteraction || row.Selection.Permission&driver.Task != 0) &&
				row.InteractionVersion != interactionVersion) {
			return bad, errors.New("invalid committed official root scheduler, interaction version or step budget")
		}
		if err := s.checkRootBudget(row); err != nil {
			return bad, err
		}
		rootState := running
		if row.SchedulerVersion != 0 {
			if row.SchedulerVersion != schedulerVersion || row.Limits == nil {
				return bad, errors.New("invalid scheduler version or missing tree limits")
			}
			rootState = queued
		} else if s.schedulerVersion != 0 {
			return bad, errors.New("committed scheduler version disappeared")
		}
		if row.WorktreeVersion == 0 && s.worktreeVersion != 0 ||
			row.WorktreeVersion != 0 && (row.WorktreeVersion != worktreeVersion || row.SchedulerVersion == 0) {
			return bad, errors.New("invalid committed worktree version")
		}
		if row.InteractionVersion == 0 && s.interactionVersion != 0 ||
			row.InteractionVersion != 0 && (row.InteractionVersion != interactionVersion || row.WorktreeVersion != worktreeVersion) {
			return bad, errors.New("invalid committed interaction version")
		}
		if s.inputVersion != 0 && row.InputVersion == 0 {
			return bad, errors.New("committed input version disappeared")
		}
		if err := row.checkRootInput(view.TreeID, seq); err != nil {
			return bad, err
		}
		if err := s.checkStartMedia(row, rule); err != nil {
			return bad, err
		}
		view.TreeState = []localipc.TreeNode{{TaskID: view.TreeID, State: rootState}}
		view.PartialText = nil
		view.Pending = nil
	case taskAdmissionRecord:
		if row.Op == "resume" && s.conversation.retiredTasks[row.TaskID] {
			return bad, errContextWithdrawn
		}
		if err := row.Input.check(s.inputVersion, inputDelegation, ParentRef{
			TreeID: view.TreeID, RunID: row.RunID, TaskID: row.TaskID, Seq: seq,
		}); err != nil {
			return bad, err
		}
		if err := s.checkAdmission(row, history); err != nil {
			return bad, err
		}
		view.TreeState = setNode(view.TreeState, localipc.TreeNode{
			TaskID: row.TaskID, ParentTaskID: row.ParentID, State: admitted,
		})
	case taskStateRecord:
		if f := row.Failure; f != nil && (row.State != failed || !f.Valid() || f.Check != "" || f.RuntimeReason != "") {
			return bad, errors.New("invalid task failure")
		}
		return s.projectTaskState(view, row, history)
	case candidateSwitchRecord:
		if err := s.checkCandidateSwitch(row, history); err != nil {
			return bad, err
		}
	case taskCancelRecord:
		if err := s.checkTaskCancel(row, history); err != nil {
			return bad, err
		}
		view.Pending = removePending(view.Pending, func(p localipc.Pending) bool {
			return s.inTaskScope(p.TaskID, row.TaskID)
		})
	case interactionRequestRecord:
		return s.projectInteractionRequest(view, row, history)
	case interactionAnswerRecord:
		return s.projectInteractionAnswer(view, row, history)
	case worktreeAllocationRecord:
		if err := s.checkWorktreeAllocation(row); err != nil {
			return bad, err
		}
	case outputRecord:
		e := row.Event
		if row.Failure != nil && (e.Type != "task_end" || e.State != driver.TaskFailed || !s.validTurnFailure(e.TaskID, row.Failure)) {
			return bad, errors.New("invalid driver event failure")
		}
		if s.active == "" || s.active != row.RunID || e.Type == "" || !utf8.ValidString(e.Type) ||
			!utf8.ValidString(e.TaskID) || !utf8.ValidString(e.Purpose) ||
			!utf8.ValidString(e.Text) || !utf8.ValidString(e.Tool) {
			return bad, errors.New("invalid driver event")
		}
		if err := s.checkTaskOutput(row, history); err != nil {
			return bad, err
		}
		if err := s.checkTaskRules(row, history); err != nil {
			return bad, err
		}
		id := s.outputTaskID(e)
		if exhausted := row.CandidateExhausted; exhausted != nil {
			if id == view.TreeID || e.Type != "task_end" || e.State != driver.TaskFailed ||
				e.Text != string(errCandidatesExhausted) || e.Tool != "" || e.Purpose != "" || e.Usage != nil {
				return bad, driver.BindingMismatch
			}
			if err := s.checkCandidateExhaustion(row.RunID, id, exhausted); err != nil {
				return bad, err
			}
		}
		rule := history[s.calls[id].selection.Driver]
		if e.ContextUsage != nil {
			if id != view.TreeID || e.TaskID != "" || s.selection.Driver == driver.NativeID ||
				s.calls[id].selection != s.selection || !s.handoffReady() || s.calls[id].mainCall == 0 ||
				row.ContextBinding != strconv.FormatInt(s.selectionSeq, 10) {
				return bad, driver.BindingMismatch
			}
		} else if row.ContextBinding != "" {
			return bad, driver.BindingMismatch
		}
		if e.IsSnapshot() && (!e.ValidSnapshot(rule.extensions) || s.schedulerVersion != schedulerVersion ||
			!s.rulesReady(id) || s.workflow != nil && e.ContextUsage == nil) {
			return bad, errors.New("invalid or unsupported driver snapshot")
		}
		if err := rule.checkOutputUsage(e, s.backendUsage(id), s.calls[id].usageRecorded); err != nil {
			return bad, err
		}
		if call := s.calls[id]; call.selection.Driver == v2Antigravity {
			if !validAntigravityOutput(e) || call.mainCall == 0 || call.usageRecorded ||
				s.rootBackends[identityOf(call.selection)].progressRun == row.RunID || e.Type == "usage" && len(s.view.PartialText) != 1 {
				return bad, errors.New("invalid Antigravity output")
			}
		}
		if e.Purpose == "image" {
			if err := s.checkImageUsage(e); err != nil {
				return bad, err
			}
		}
		if e.Type == "task_end" {
			if err := rule.checkReclaim(string(e.State), row.ReclaimScope, row.ReclaimError); err != nil {
				return bad, err
			}
		} else if row.ReclaimScope != "" || row.ReclaimError != "" {
			return bad, errors.New("unexpected child reclamation details")
		}
		if rule.official && e.Type == "task_end" {
			if len(e.Text) > maxTurnErrorBytes || e.Tool != "" || e.Purpose != "" ||
				(e.State == driver.TaskCompleted && e.Text != completed) ||
				(e.State != driver.TaskCompleted && e.Text == completed) ||
				((e.State == driver.TaskCompleted || row.BackendInterrupted) && !s.rulesReady(id)) {
				return bad, fmt.Errorf("invalid committed %s child finish details", rule.name)
			}
		} else if row.BackendInterrupted {
			return bad, errors.New("unexpected official child finish details")
		} else if rule.official && e.Type != "task_start" && e.Purpose != "image" {
			if !s.rulesReady(id) {
				return bad, errors.New("official driver output requires confirmed per-turn rules")
			}

		}
		if err := s.checkSharedEvidence(seq, row); err != nil {
			return bad, err
		}
		view = s.projectOutput(view, e)
	case rulesReceiptRecord:
		if err := s.checkRulesReceipt(row); err != nil {
			return bad, err
		}
	case handoffReceiptRecord:
		if err := s.checkHandoffReceipt(row); err != nil {
			return bad, err
		}
	case finishRecord:
		if row.Failure != nil && (row.State != failed || !s.validTurnFailure(view.TreeID, row.Failure)) {
			return bad, errors.New("invalid run failure")
		}
		if s.active == "" || s.active != row.RunID {
			return bad, errors.New("run finish does not match the active run")
		}
		if row.RunResolution != "" {
			// A human can settle a lost run, but cannot attest to driver effects.
			if s.workflow != nil || row.State != failed && row.State != cancelled ||
				row != (finishRecord{RunID: s.active, State: row.State, RunResolution: manualLostRun}) {
				return bad, errors.New("invalid manual run resolution")
			}
			view.TreeState = finishLiveTasks(view.TreeState, row.State)
			view.Pending = nil
			return view, nil
		}
		if err := s.checkFinishMedia(row); err != nil {
			return bad, err
		}
		rootSelection := s.calls[s.view.TreeID].selection
		priorConversation := s.rootBackends[identityOf(rootSelection)].agyConversationID
		if err := checkV2Conversation(rootSelection.Driver, priorConversation, len(s.view.PartialText), row); err != nil {
			return bad, err
		}
		if exhausted := row.CandidateExhausted; exhausted != nil {
			if row.State != failed || row.WorkflowResolution != nil || row.Usage != nil {
				return bad, driver.BindingMismatch
			}
			if err := s.checkCandidateExhaustion(row.RunID, view.TreeID, exhausted); err != nil {
				return bad, err
			}
		}
		if row.WorkflowResolution != nil {
			// ResolveRun validates the lost invocation and its human decision.
			// There is no driver receipt for this terminal transition.
			if row.Error != "" || row.ReclaimScope != "" || row.ReclaimError != "" || row.BackendInterrupted || row.Usage != nil {
				return bad, errors.New("unexpected driver details on workflow resolution")
			}
			view.TreeState = finishLiveTasks(view.TreeState, row.State)
			view.Pending = nil
			return view, nil
		}
		if err := s.checkRunFinishDetails(row, history); err != nil {
			return bad, err
		}
		if s.schedulerVersion != 0 {
			return s.projectRunFinish(view, row)
		}
		switch row.State {
		case completed, failed, cancelled:
			view.TreeState = finishNodes(view.TreeState, row.State)
		default:
			return bad, errors.New("invalid run terminal state")
		}
	}
	return view, nil
}

func (s *treeState) checkRunFinishDetails(row finishRecord, history v2DriverRules) error {
	if (row.State == completed || row.BackendInterrupted) && !s.handoffReady() {
		return errors.New("completed or backend-interrupted handoff run requires a delivery receipt")
	}
	attempt, handoff := s.handoffs[row.RunID]
	if row.Error == string(driver.HandoffHistoryUnverified) && (!handoff || attempt.target.Driver != "codex" ||
		attempt.record.Action != "resume" || attempt.appliedSeq == 0 || s.rootBackends[identityOf(attempt.target)].progressRun == row.RunID) {
		return errors.New("unverified history requires a delivered Codex resume without final progress")
	}
	if handoff && row.Error == string(driver.HandoffResumeUnverified) && attempt.record.Action != "resume" {
		return errors.New("unverified resume without a recovery target")
	}
	if handoff && attempt.target.Driver == v2Antigravity && attempt.appliedSeq == 0 &&
		s.calls[s.view.TreeID].mainCall != 0 && row.Error != string(driver.HandoffUnconfirmed) {
		return errors.New("dispatched Antigravity handoff requires delivery verification")
	}
	if handoff && attempt.record.Action == "replace" && attempt.appliedSeq == 0 &&
		(row.Error == string(driver.HandoffUnconfirmed)) != (attempt.product != nil && row.Error != string(driver.HandoffContextOverflow)) {
		return driver.InvalidHandoff
	}
	if handoff && !validHandoffFinishError(row.State, row.Error, s.handoffReady()) {
		return errors.New("invalid committed handoff error")
	}
	root := s.view.TreeID
	rule := history[s.calls[root].selection.Driver]
	if row.State == completed && s.calls[root].candidateCount != 0 && !s.rulesReady(root) {
		return driver.RulesError
	}
	if err := rule.checkFinishUsage(s.backendUsage(root), s.calls[root].usageRecorded, row.BackendInterrupted, row.Usage); err != nil {
		return err
	}
	if err := rule.checkReclaim(row.State, row.ReclaimScope, row.ReclaimError); err != nil {
		return err
	}
	if !rule.official {
		// A rejected Native candidate keeps its binding if the next official
		// driver refuses the requested policy before the switch is committed.
		if !handoff && row.State == failed && row.Error == string(driver.OfficialPermissionUnavailable) &&
			!row.BackendInterrupted && row.CandidateExhausted == nil {
			call := s.calls[root]
			ref := ParentRef{TreeID: root, RunID: row.RunID, TaskID: root, Seq: call.seq}
			if pick := s.rejectedCandidate(ref); pick != nil && len(pick.Steps) < call.candidateCount {
				return nil
			}
		}
		if (!handoff && row.Error != "") || row.BackendInterrupted {
			return errors.New("unexpected official driver run finish details")
		}
		return nil
	}
	if len(row.Error) > maxTurnErrorBytes || (row.State == completed && row.Error != "") ||
		((row.State == completed || row.BackendInterrupted) && !s.rulesReady(root)) {
		return errors.New("invalid official driver run finish details")
	}
	return nil
}

func (s *treeState) apply(view treeProjection, record any, history v2DriverRules) {
	previous := s.workflow
	s.view, s.workflow = view.TreeView, view.workflow
	s.noteWorkflowDelivery(record)
	if s.strictAcceptance != nil {
		s.applyAcceptance(view.Seq, record)
	}
	switch row := record.(type) {
	case rootStateRecord:
		switch row.kind {
		case rootArchived:
			s.archivedAt, s.pinnedAt = row.at, ""
		case rootUnarchived:
			s.archivedAt = ""
		case rootPinned:
			s.pinnedAt = row.at
		case rootUnpinned:
			s.pinnedAt = ""
		}
	case usageBaselineRecord:
		s.setBackendUsage(row.TaskID, providerapi.Usage(row.Total))
	case modelCallRecord:
		s.applyModelCall(view.Seq, row)
	case modelMeasureRecord:
		s.applyModelMeasure(row)
	case workflowFollowupRecord:
		f, _ := s.followupCall(row.CallSeq)
		f.input = *row.Input.Ref
		s.notebook.followups[f.key()] = f
	case notebookRecord:
		s.applyNotebook(row)
	case workflowReworkRecord:
		s.workflowReworkSeq = view.Seq
	case workflowDecisionRecord:
		run := s.notebook.runs[row.Root.RunID]
		run.decision = notebookEntry{ref: *row.Input.Ref, author: s.selection,
			approval: s.rootEvidence().PermissionMode == "approval", results: s.notebookResults(run.owner)}
		s.notebook.runs[row.Root.RunID] = run
	case workflowEffectRecord:
		call := s.calls[row.Child.TaskID]
		call.workflowEffect = true
		s.calls[row.Child.TaskID] = call
	case workflowSupplementRecord:
		s.notebookInput(view.Seq, "supplement", row.Input)
	case workflowReadRecord:
		run := s.notebook.runs[row.Root.RunID]
		run.readThrough, run.readSeq = row.ThroughSeq, view.Seq
		s.notebook.runs[row.Root.RunID] = run
	case workflowArtifactReadRecord:
		if s.notebook.artifacts == nil {
			s.notebook.artifacts = make(map[workflowArtifactKey]int)
		}
		s.notebook.artifacts[workflowArtifactKey{row.ResultSeq, row.PortID}] = row.End
	case recallRecord:
		s.applyRecall(view.Seq, row)
	case receivedRecord:
		s.notebookReceived(s.shared.pendingRecalls[row.RecallSeq].Refs)
		s.applyReceived(row.RecallSeq)
	case compactedRecord:
		a := s.handoffs[row.RunID]
		a.product = new(row.HandoffImportResult)
		s.handoffs[row.RunID] = a
	case progressRecord:
		key := identityOf(s.selection)
		bound := s.rootBackends[key]
		bound.point, bound.progressRun = row.Point, row.RunID
		s.rootBackends[key] = bound
		if row.Point.TurnID != "" {
			if s.codexTurns == nil {
				s.codexTurns = make(map[codexTurn]bool)
			}
			s.codexTurns[codexTurn{key, row.Point.TurnID}] = true
		}
	case contextChange:
		s.applyContextChange(view.Seq, row)
	case steerQueuedRecord:
		row.Input = new(*row.Input)
		row.Input.body = nil
		s.steers[row.SteerID] = steerEntry{steerQueuedRecord: row, seq: view.Seq, updated: view.Seq, state: queued}
		s.pendingSteers = append(s.pendingSteers, row.SteerID)
	case steerStateRecord:
		s.applySteerState(view.Seq, row.SteerID, row.State, "")
	case startRecord:
		s.steerMedia = row.hasMedia()
		s.startSteers(view.Seq, row)
		s.mixedSupplementOK = row.WorkflowAttempt != nil && row.WorkflowAttempt.SupplementRulesSHA256 != nil
		if row.WorkflowVersion != 0 {
			s.workflowRef, s.workflowDigest, s.workflowModels = row.WorkflowRef, row.WorkflowDigest, row.WorkflowModels
			s.workflowGrants = row.WorkflowGrants
			s.strictAcceptance = row.StrictAcceptance
		}
		if m := row.WorkflowAmendment; m != nil {
			s.replacePlanetModel(*m)
		}
		s.workspace = row.Workspace
		s.workspaceID = row.WorkspaceID
		s.active = row.RunID
		s.instance = row.InstanceID
		s.lastRun = row.RunID
		s.promptLanguage = row.PromptLanguage
		s.runs[row.RunID] = running
		selected := driver.Selection(row.Selection)
		_, resumed := s.rootBackends[identityOf(selected)]
		s.rememberRootBackend(selected, row)
		for _, ref := range row.inputMedia() {
			s.media[ref.MediaID] = ref
			if row.SeedPortID != "" {
				s.seedMedia, s.seedPortID = new(ref), row.SeedPortID
			} else if selected.Driver == driver.NativeID {
				s.rootMediaIDs[selected.BackendRef] = append(s.rootMediaIDs[selected.BackendRef], ref.MediaID)
			}
		}
		if row.Handoff != nil {
			a := handoffAttempt{record: *row.Handoff, target: selected, binding: row.Binding}
			if row.Input != nil {
				a.input = *row.Input
				a.input.body = nil
			}
			s.handoffs[row.RunID] = a
		} else {
			s.handoffHistory.start(row)
			s.setRootBinding(view.Seq, selected)
		}
		s.schedulerVersion = row.SchedulerVersion
		s.worktreeVersion = row.WorktreeVersion
		s.interactionVersion = row.InteractionVersion
		s.inputVersion = row.InputVersion
		s.recordedRules = row.Rules != nil
		s.ruleStarts[row.RunID] = []turnRuleStart{{seq: view.Seq, taskID: view.TreeID, rules: row.Rules}}
		root := taskCall{seq: view.Seq, state: view.TreeState[0].State, selection: selected, resumed: resumed, generateImage: row.OutputModality == agentprofile.Image,
			candidateCount: row.CandidateCount, requireApproval: row.Binding.PermissionMode == "approval"}
		if row.Limits != nil {
			s.limits = *row.Limits
			root.budget = *row.Budget
		}
		s.calls = map[string]taskCall{view.TreeID: root}
		if s.firstRoot.Driver == "" && row.Selection.Driver != "" {
			s.firstRoot = selected
			s.firstBinding = row.Binding
			s.rootProfile = row.Profile
		}
		if row.Handoff == nil {
			s.startSharedRun()
			s.startNotebookRun(row.Input)
		}
	case taskAdmissionRecord:
		s.shared.addDependency(row.RunID, row.Input)
		if s.workflow == nil {
			s.notebookInput(view.Seq, "", row.Input)
		}
		if row.WorkflowModel != nil {
			s.replacePlanetModel(row.planetModel())
		}
		s.noteCandidateEffect(row.ParentID)
		node := s.nodes[row.TaskID]
		node.planetFailure = nil
		if node.budget.Duration == 0 {
			first := row.Budget
			first.Deadline = time.Time{}
			if node.selection.Driver == "" {
				node.selection = driver.Selection(row.Selection)
			}
			node.parent, node.depth, node.budget = row.ParentID, row.Depth, first
			if node.source == "" {
				node.source = row.Source
			}
		}
		if node.budget.Deadline.IsZero() && !row.FirstDeadline.IsZero() {
			node.budget.Deadline = time.Time(row.FirstDeadline)
		}
		if row.Op == "create" {
			node.scope = row.OfficialScope
			node.binding = row.Binding
			node.profile = row.Profile
			node.worktreeOwner = s.nodes[row.ParentID].worktreeOwner
			if row.Worktree != nil {
				node.worktreeOwner = row.TaskID
				node.worktree = *row.Worktree
			}
		}
		s.nodes[row.TaskID] = node
		s.calls[row.TaskID] = taskCall{seq: view.Seq, parentSeq: row.ParentSeq, state: admitted, resumed: row.Op == "resume",
			selection: driver.Selection(row.Selection), budget: row.Budget, candidateCount: row.CandidateCount,
			oneTimeInput:    row.WorkflowAttempt != nil && hasOneTimePlanetInput(previous, row.WorkflowAttempt.NodeID),
			requireApproval: row.Binding.PermissionMode == "approval"}
	case candidateSwitchRecord:
		s.applyCandidateSwitch(view.Seq, row)
		if run, ok := s.notebook.runs[row.RunID]; ok && row.TaskID == view.TreeID {
			run.owner = s.notebookTarget()
			s.notebook.runs[row.RunID] = run
		}
	case worktreeAllocationRecord:
		node := s.nodes[row.TaskID]
		node.retained = row
		s.nodes[row.TaskID] = node
	case taskStateRecord:
		call := s.calls[row.TaskID]
		if row.State == failed || row.State == cancelled {
			s.addChildSource(view.Seq, row.TaskID, row.State, nil)
		}
		if row.State == running {
			call.started = true
			call.interaction = localipc.Pending{}
		}
		call.children = row.Children
		s.calls[row.TaskID] = call
		s.applyTaskStates(view.TreeState)
	case taskCancelRecord:
		call := s.calls[row.TaskID]
		call.cancelReason = row.Reason
		s.calls[row.TaskID] = call
		for id, call := range s.calls {
			if call.interaction.ID != "" && s.inTaskScope(id, row.TaskID) {
				call.interaction = localipc.Pending{}
				s.calls[id] = call
			}
		}
	case interactionRequestRecord:
		if row.Followup != nil {
			s.beginFollowup(*row.Followup)
		}
		s.noteCandidateEffect(row.TaskID)
		call := s.calls[row.TaskID]
		call.interaction, call.state = row.pending(), waiting
		s.calls[row.TaskID] = call
	case interactionAnswerRecord:
		s.answerFollowup(row)
		call := s.calls[row.TaskID]
		call.state = queued
		s.calls[row.TaskID] = call
	case workflowSeedRecord:
		s.bindTaskSummary(view.Seq, row)
		if s.seedMedia != nil {
			s.bindWorkflowMedia(s.workflow.Graph.StarID(), *s.seedMedia)
		}
	case outputRecord:
		s.applyToolCall(row.Event)
		if previous != nil && row.Event.TaskID != "" {
			s.applyPlanetEvidence(view.Seq, row)
		}
		if row.FindingFailed {
			node := s.nodes[row.Event.TaskID]
			node.findingFailedSeq = view.Seq
			s.nodes[row.Event.TaskID] = node
		}
		s.addSharedEvidence(view.Seq, row)
		if result := row.WorkflowResult; result != nil {
			if s.workflowResults == nil {
				s.workflowResults = make(map[int64]workflowResultRef)
			}
			s.workflowResults[view.Seq] = workflowResultRef{
				nodeID: result.NodeID, attempt: result.AttemptNo, input: *result.Input.Ref, inline: result.Inline,
				producer: s.calls[row.Event.TaskID].planetModel,
				author:   s.selection, approval: s.rootEvidence().PermissionMode == "approval",
			}
		}
		if row.Media != nil {
			s.bindWorkflowMedia(previous.InFlight, *row.Media)
		}
		id := s.outputTaskID(row.Event)
		if row.Event.Type != "task_start" {
			s.noteCandidateEffect(id)
		}
		call := s.calls[id]
		rule := history[call.selection.Driver]
		if row.Event.Type == "usage" {
			if _, measured := call.nativeSlot(row.Event.Purpose); measured != nil {
				*measured = true
				s.calls[id] = call
			}
		}
		if call.selection.Driver == v2Antigravity && row.Event.Tool != "" {
			s.agyToolRun = row.RunID
		}
		if row.Event.Purpose == "image" {
			call.imageGenerated = true
			s.calls[id] = call
		} else if id == view.TreeID && call.selection.Driver == driver.NativeID && row.Event.Type == "usage" && row.Event.Purpose == "" && s.allowsShared() {
			key := identityOf(call.selection)
			bound := s.rootBackends[key]
			bound.nativeTokens = 0
			if u := row.Event.Usage; u != nil && u.PromptTokens() > 0 {
				bound.nativeTokens = int64(max(u.TotalTokens, u.PromptTokens()))
			}
			s.rootBackends[key] = bound
		} else if rule.official && row.Event.Purpose == "" && (row.Event.Type == "usage" || row.Event.Type == "task_end" && row.Event.Usage != nil) {
			s.recordBackendUsage(id, row.Event.Usage)
			if rule.usage == v2InterruptedUsage || rule.usage == v2TurnUsage {
				call.usageRecorded = true
				s.calls[id] = call
			}
		}
		if event := row.Event; event.Type == "task_start" && s.schedulerVersion != 0 || s.nativeTaskStart(event) {
			call := s.calls[event.TaskID]
			call.state = running
			call.started = true
			node := s.nodes[event.TaskID]
			if s.limits == (treeLimits{}) && node.selection.Driver == "" {
				node = taskNode{parent: view.TreeID, depth: 1, source: nativeTask, selection: driver.Selection(row.Selection)}
			}
			if history[call.selection.Driver].official {
				call.selection.BackendRef = row.Selection.BackendRef
				node.selection.BackendRef = row.Selection.BackendRef
			}
			s.calls[event.TaskID] = call
			node.started = true
			if call.selection.Driver == driver.NativeID {
				node.nativeStarted = true
				node.previousCandidateModel = ""
			}
			s.nodes[event.TaskID] = node
			s.ruleStarts[row.RunID] = append(s.ruleStarts[row.RunID], turnRuleStart{seq: view.Seq, taskID: event.TaskID, rules: row.Rules})
		} else if event.Type == "task_end" && event.TaskID != "" && event.TaskID != view.TreeID {
			if call, ok := s.calls[event.TaskID]; ok {
				call.state = taskEndState(event)
				s.calls[event.TaskID] = call
			}
			if s.schedulerVersion != 0 {
				s.applyTaskStates(view.TreeState)
			}
			s.endRuleStart(row.RunID, event.TaskID)
		}
	case rulesReceiptRecord:
		starts := s.ruleStarts[row.RunID]
		i := nextRuleStart(starts, row.StartSeq-1)
		starts[i].applied = true
	case handoffReceiptRecord:
		attempt := s.handoffs[row.RunID]
		attempt.appliedSeq = view.Seq
		s.handoffHistory.start(startRecord{Input: &attempt.input})
		attempt.input = inputRecord{}
		s.handoffs[row.RunID] = attempt
		if row.AgyConversationID != "" {
			s.bindConversation(attempt.target, row.AgyConversationID)
		}
		key := identityOf(attempt.target)
		bound := s.rootBackends[key]
		bound.binding = attempt.binding
		s.rootBackends[key] = bound
		s.setRootBinding(view.Seq, attempt.target)
		if s.allowsShared() {
			s.applySharedDelivery(attempt.target, attempt.record.Delivery)
			if d := attempt.record.Delivery; d != nil && d.Import == nil {
				s.notebookReceived(d.Sent)
			}
		}
		s.startSharedRun()
		s.startNotebookRun(&s.handoffHistory.recent[0].input)
	case finishRecord:
		s.finishHandoff(row)
		s.finishSteers(view.Seq, row)
		if s.handoffReady() {
			s.handoffHistory.finish(s.view, row)
		}
		s.finishSharedRun(row)
		if row.AgyConversationID != "" {
			s.bindConversation(s.calls[view.TreeID].selection, row.AgyConversationID)
		}
		if row.Media != nil {
			s.bindGeneratedImage(*row.Media)
		}
		if row.Usage != nil {
			s.recordBackendUsage(view.TreeID, row.Usage)
		}
		s.active = ""
		s.openTools = nil
		s.runs[row.RunID] = row.State
		s.runEnds[row.RunID] = view.Seq
		if s.schedulerVersion != 0 {
			s.applyTaskStates(view.TreeState)
		} else {
			s.calls = nil
		}
	}
}

func finishNodes(nodes []localipc.TreeNode, state string) []localipc.TreeNode {
	nodes = slices.Clone(nodes)
	for i := range nodes {
		if nodes[i].State == running {
			nodes[i].State = state
		}
	}
	return nodes
}

func setNode(nodes []localipc.TreeNode, next localipc.TreeNode) []localipc.TreeNode {
	index := slices.IndexFunc(nodes, func(node localipc.TreeNode) bool { return node.TaskID == next.TaskID })
	nodes = slices.Clone(nodes)
	if index < 0 {
		return append(nodes, next)
	}
	nodes[index] = next
	return nodes
}

func taskEndState(event driver.Event) string {
	if event.State.Valid() {
		return string(event.State)
	}
	if event.Text == completed {
		return completed
	}
	return failed
}

func (s *treeState) projectOutput(view localipc.TreeView, event driver.Event) localipc.TreeView {
	taskID := s.outputTaskID(event)
	if taskID != view.TreeID {
		index := slices.IndexFunc(view.TreeState, func(node localipc.TreeNode) bool { return node.TaskID == taskID })
		if index < 0 {
			if !s.nativeTaskStart(event) {
				return view
			}
			// Only old Native start events establish a node by starting it.
			view.TreeState = setNode(view.TreeState, localipc.TreeNode{TaskID: taskID, ParentTaskID: view.TreeID, State: running})
		} else if event.Type == "task_start" || event.Type == "task_end" {
			node := view.TreeState[index]
			node.State = running
			if event.Type == "task_end" {
				node.State = taskEndState(event)
			}
			view.TreeState = setNode(view.TreeState, node)
			if event.Type == "task_end" && s.schedulerVersion != 0 {
				view.TreeState = s.wakeParent(view.TreeState, taskID)
			}
		}
	}
	if event.Type == "delta" && event.Text != "" {
		escapedLimit := 0
		if s.limits.MaxTreeNodes > 1 && taskID != view.TreeID {
			// The 128 KiB reserve covers 8 KiB of root text at 6x escape
			// expansion, and up to 256 nodes, text headers and pending
			// entries (286 bytes per node at their longest), plus framing.
			escapedLimit = (localipc.MaxPayloadBytes - 128*1024) / (s.limits.MaxTreeNodes - 1)
		}
		view.PartialText = appendPartial(view.PartialText, taskID, event.Text, escapedLimit)
	}
	return view
}

func (s *treeState) outputTaskID(event driver.Event) string {
	if event.TaskID == "" {
		return s.view.TreeID
	}
	return event.TaskID
}

func appendPartial(texts []localipc.PartialText, taskID, delta string, escapedLimit int) []localipc.PartialText {
	i := slices.IndexFunc(texts, func(text localipc.PartialText) bool { return text.TaskID == taskID })
	if i >= 0 && texts[i].Truncated {
		return texts
	}
	texts = slices.Clone(texts)
	if i < 0 {
		i = len(texts)
		texts = append(texts, localipc.PartialText{TaskID: taskID})
	}
	item := &texts[i]
	end := partialTextLimit - len(item.Text)
	if len(delta) > end {
		for end > 0 && !utf8.RuneStart(delta[end]) {
			end--
		}
		delta = delta[:end]
		item.Truncated = true
	}
	if escapedLimit != 0 {
		remaining := escapedLimit - escapedTextSize(item.Text)
		for offset, char := range delta {
			remaining -= escapedRuneSize(char)
			if remaining < 0 {
				delta, item.Truncated = delta[:offset], true
				break
			}
		}
	}
	item.Text += delta
	return texts
}

func escapedTextSize(text string) int {
	size := 0
	for _, char := range text {
		size += escapedRuneSize(char)
	}
	return size
}

func escapedRuneSize(char rune) int {
	switch char {
	case '"', '\\', '\b', '\f', '\n', '\r', '\t':
		return 2
	case '<', '>', '&', '\u2028', '\u2029':
		return 6
	default:
		if char < ' ' {
			return 6
		}
		return utf8.RuneLen(char)
	}
}
