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
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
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
	AppendEvent(context.Context, string, int64, string, json.RawMessage) (session.TreeEvent, error)
	ConfirmEvent(context.Context, string, session.TreeEvent) (session.TreeEvent, error)
	OpenReplay(context.Context, string, int64) (*session.TreeReplay, error)
	FirstEvent(context.Context, string) (session.TreeEvent, error)
	ReadPage(context.Context, string, int64, int64, int) ([]session.TreeEvent, error)
	WalkTreePrefix(context.Context, string, int64, func(session.TreeEvent) error) error
	LatestTreeID(context.Context, func(session.TreeEvent) (bool, error)) (string, bool, error)
	ListTrees(context.Context, func(session.TreeEvent) (bool, error)) (session.TreeList, error)
	ScanTreeHeads(context.Context, func(string, session.TreeEvent) (bool, error), func(session.TreeSummary, int64)) (bool, error)
	ScanExecutionHeads(context.Context, func(string, session.TreeEvent) (bool, error), func(session.TreeSummary, int64)) (bool, error)
	ReadTreeInput(context.Context, session.TreeInputRef) (string, error)
	WriteTreeArtifact(context.Context, session.TreeArtifactRef, string) error
	ReadTreeArtifact(context.Context, session.TreeArtifactRef) (string, error)
	StageTreeDelete(context.Context, string, string, int64, []session.NativeDeleteRef, session.NativeWorkspaceCheck) (bool, error)
	FinishTreeDelete(context.Context, string, string, int64, session.NativeWorkspaceCheck) (bool, error)
	DeleteMemoryTree(context.Context, string, int64) error
}

type turnTree struct {
	mu              treeLock
	id              string
	state           *treeState
	seeded          bool
	graph           *workflowHistory
	unverified      *handoffRecord       // Resume rejected before run.started, valid at this head only.
	lease           atomic.Pointer[turn] // assigned under mu, also read by contenders
	problem         error
	problemRecorded bool

	refs   int  // protected by Core.mu
	cached bool // protected by Core.mu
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
	view               localipc.TreeView
	workspace          string
	workspaceID        string
	active             string
	instance           string
	lastRun            string
	promptLanguage     promptlang.Language // From the latest committed run.started.
	runs               map[string]string
	runEnds            map[string]int64
	selection          driver.Selection
	selectionSeq       int64
	firstRoot          driver.Selection
	firstBinding       sessionBinding
	rootProfile        profileRecord
	rootBackends       map[backendIdentity]rootBackend
	codexTurns         map[codexTurn]bool
	handoffs           map[string]handoffAttempt
	handoffHistory     handoffHistory
	shared             sharedContextState
	steers             map[string]steerEntry
	pendingSteers      []string
	steerMedia         bool
	limits             treeLimits
	nodes              map[string]taskNode        // permanent parent edges and first ceilings
	calls              map[string]taskCall        // current run only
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
	ContextBinding     string                `json:"binding_seq,omitempty"`
	Failure            *providerapi.Failure  `json:"failure,omitempty"`
	CandidateExhausted *candidateExhaustion  `json:"candidate_exhausted,omitempty"`
	RunID              string                `json:"run_id"`
	Event              driver.Event          `json:"event"`
	Shared             *sharedEvidence       `json:"shared,omitempty"`
	Selection          selectionRecord       `json:"selection,omitzero"`
	Rules              *rulesRecord          `json:"rules,omitempty"`
	AdmissionSeq       *int64                `json:"admission_seq,omitempty"`
	ReclaimScope       string                `json:"reclaim_scope,omitempty"`
	ReclaimError       string                `json:"reclaim_error,omitempty"`
	BackendInterrupted bool                  `json:"backend_interrupted,omitempty"`
	Outputs            []workflow.Output     `json:"outputs,omitempty"`
	Review             string                `json:"review,omitempty"`
	Media              *providerapi.MediaRef `json:"media,omitempty"`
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
	t.refs++
	return t
}

func (c *Core) releaseTree(t *turnTree) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t.refs--
	if t.refs == 0 && !t.cached {
		delete(c.trees, t.id)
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
	t.state, t.seeded, t.unverified = emptyTree(t.id), false, nil
	c.mu.Lock()
	t.cached = false
	c.mu.Unlock()
}

func (c *Core) stopTree(t *turnTree, err error) error {
	if t.problem == nil {
		t.problem = commandError(errStorage, err)
		t.dropWorkflowHistory()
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
		view: localipc.TreeView{TreeID: id}, runs: make(map[string]string), nodes: make(map[string]taskNode),
		ruleStarts: make(map[string][]turnRuleStart), rootBackends: make(map[backendIdentity]rootBackend),
		steers: make(map[string]steerEntry), handoffs: make(map[string]handoffAttempt), runEnds: make(map[string]int64),
		media: make(map[string]providerapi.MediaRef), rootMediaIDs: make(map[string][]string),
		generatedImages: make(map[string]bool), workflowMedia: make(map[workflowMediaVersion]string),
	}
}

// loadTree runs with t.mu held. The local lease owns the in-memory head
// until it is released. An idle tree can still advance on disk.
func (c *Core) loadTree(t *turnTree) (*treeState, error) {
	if t.lease.Load() != nil {
		return t.state, nil
	}
	return c.syncTree(c.life, t, nil)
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
	if !t.seeded {
		state = emptyTree(t.id)
	}
	replay, err := c.log.OpenReplay(ctx, t.id, state.view.Seq)
	if !t.seeded && errors.Is(err, fs.ErrNotExist) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, commandError(errStorage, err)
	}
	defer replay.Close()

	type publication struct {
		row    session.TreeEvent
		view   treeProjection
		record any
	}
	var pending []publication
	var last session.TreeEvent
	for {
		page, err := replay.Next(ctx, 64)
		if err != nil {
			return nil, commandError(errStorage, err)
		}
		if len(page) == 0 {
			break
		}
		if t.seeded && len(pending) == 0 {
			draft := *state
			draft.shared = state.shared.clone()
			draft.steers = maps.Clone(state.steers)
			draft.pendingSteers = slices.Clone(state.pendingSteers)
			draft.handoffHistory.recent[0].steers = slices.Clip(state.handoffHistory.recent[0].steers)
			draft.runs = maps.Clone(state.runs)
			draft.runEnds = maps.Clone(state.runEnds)
			draft.nodes = maps.Clone(state.nodes)
			draft.calls = maps.Clone(state.calls)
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
		for _, row := range page {
			if row.Seq == 1 && row.Type != runStarted {
				return nil, errUnsupportedTree
			}
			record, err := decodeVersionedTreeRecord(row, state.interactionVersion)
			if err != nil {
				return nil, commandError(errStorage, err)
			}
			view, err := state.project(row.Seq, record, c.history)
			if err != nil {
				return nil, commandError(errStorage, err)
			}
			if row.Seq == 1 && matchWorkspace != nil {
				start := record.(startRecord)
				if !matchWorkspace(start.Workspace, start.WorkspaceID) {
					return nil, errNotFound
				}
			}
			public, _, err := checkedTreePayload(view, row.Type, record, row.Payload)
			if err != nil {
				return nil, commandError(errStorage, err)
			}
			state.apply(view, record, c.history)
			last = row
			if t.seeded {
				row.Payload = public
				pending = append(pending, publication{row: row, view: view, record: record})
			}
		}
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
	if t.seeded {
		for _, event := range pending {
			if err := c.server.Publish(t.id, ipcEvent(t.id, event.row, event.record), event.view.TreeView); err != nil {
				return nil, c.stopTree(t, err)
			}
			t.state.apply(event.view, event.record, c.history)
			c.publishWorkflow(t)
		}
		return t.state, nil
	}
	if err := c.server.Seed(t.id, state.view.Seq, state.view); err != nil {
		return nil, c.stopTree(t, err)
	}
	t.state = state
	t.seeded = true
	c.publishWorkflow(t)
	c.retainTree(t)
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
		"tool": &e.Tool, "usage": &usage, "state": &e.State,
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
			"provider_id": &r.ProviderID, "model_ref": &r.ModelRef, "model_id": &r.ModelID, "purpose": &r.Purpose, "inclusive_prompt": &r.Inclusive}, nil)
		return r, err
	case modelMeasured:
		var r modelMeasureRecord
		err := decodeRecordFields(row.Payload, map[string]any{"call_seq": &r.CallSeq, "usage": &r.Usage}, nil)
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
		}, map[string]any{"input": &record.Input})
		return record, err
	case steerQueued:
		var r steerQueuedRecord
		err := decodeRecordFields(row.Payload, map[string]any{"run_id": &r.RunID, "steer_id": &r.SteerID, "start_seq": &r.StartSeq, "binding_seq": &r.BindingSeq, "input": &r.Input}, nil)
		return r, err
	case steerState:
		var r steerStateRecord
		err := decodeRecordFields(row.Payload, map[string]any{"run_id": &r.RunID, "steer_id": &r.SteerID, "state": &r.State}, nil)
		return r, err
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
			"workflow_amendment": &record.WorkflowAmendment,
			"media":              &record.Media, "attachments": &record.Attachments, "seed_port_id": &seedPortID, "output_modality": &outputModality,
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
		err := decodeRecordFields(row.Payload, map[string]any{
			"run_id": &record.RunID, "task_id": &record.TaskID, "admission_seq": &record.AdmissionSeq,
			"selection": &record.Selection, "session_binding": &record.Binding, "rules": &record.Rules,
		}, map[string]any{"official_scope": &record.OfficialScope, "acp_profile": &record.ACPProfile})
		return record, err
	case workflowSeeded:
		var record workflowSeedRecord
		err := decodeRecordFields(row.Payload, map[string]any{"root": &record.Root, "outputs": &record.Outputs}, nil)
		return record, err
	case workflowReworked:
		var record workflowReworkRecord
		err := decodeRecordFields(row.Payload, map[string]any{
			"root": &record.Root, "edge_id": &record.EdgeID, "review_seq": &record.ReviewSeq,
		}, nil)
		return record, err
	case workflowCompleteRequested:
		var record workflowCompleteRecord
		err := decodeRecordFields(row.Payload, map[string]any{"root": &record.Root}, nil)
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
				"outputs": &record.Outputs, "review": &review, "media": &record.Media,
				"reclaim_scope": &record.ReclaimScope, "reclaim_error": &record.ReclaimError, "backend_interrupted": &record.BackendInterrupted})
		if record.Failure != nil && (record.Event.Type != "task_end" || record.Event.State != driver.TaskFailed) {
			return nil, errors.New("failure requires failed child")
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
		if record.Failure != nil && record.State != failed {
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
		err := decodeRecordFields(row.Payload, record.fields(), map[string]any{
			"effects": &record.Effects, "option_count": &record.OptionCount, "multiple": &record.Multiple, "workflow_gate": &record.Gate,
		})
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
			"needs_decision": &record.NeedsDecision, "workflow_resolution": &record.WorkflowResolution, "media": &record.Media,
			"reclaim_error": &record.ReclaimError, "backend_interrupted": &record.BackendInterrupted, "usage": &usage,
		})
		if err == nil && conversation != nil {
			if !v2OfficialRef.MatchString(*conversation) {
				return nil, errors.New("invalid Antigravity conversation ID")
			}
			record.AgyConversationID = *conversation
		}
		if record.Failure != nil && record.State != failed {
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
	if err == nil && (confirmed.Seq != event.Seq || confirmed.At != event.At || confirmed.Type != event.Type ||
		!bytes.Equal(confirmed.Payload, event.Payload)) {
		return session.TreeEvent{}, session.ErrTreeCommitUnknown
	}
	return confirmed, err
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
	if row, ok := record.(finishRecord); ok && row.WorkflowResolution != nil &&
		(t.lease.Load() != nil || state.instance == c.instance) {
		return false, errWorkflowDecisionConflict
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
	event, err := c.log.AppendEvent(appendCtx, t.id, state.view.Seq, typ, payload)
	if errors.Is(err, session.ErrTreeCommitUnknown) {
		if !bytes.Equal(event.Payload, payload) {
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
			if (typ == rootRenamed || typ == contextChanged) && errors.Is(err, session.ErrTreeSeqConflict) {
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
	event.Payload = public
	if err := c.server.Publish(t.id, ipcEvent(t.id, event, record), view.TreeView); err != nil {
		return true, stop(err, true)
	}
	state.apply(view, record, c.history)
	c.publishWorkflow(t)
	return true, nil
}

func ipcEvent(treeID string, row session.TreeEvent, record any) localipc.TreeEvent {
	// The payload is already public. Only project the separately negotiated notice from the original record.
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
	if typ != runFinished && typ != rootRenamed && typ != contextChanged && typ != workflowResumeRejected && typ != workflowTerminated {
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
	view := s.view
	view.Seq = seq
	switch row := record.(type) {
	case usageBaselineRecord:
		if !s.validUsageBaseline(row) {
			return bad, driver.BindingMismatch
		}
	case modelCallRecord:
		if !s.validModelCall(row) {
			return bad, driver.BindingMismatch
		}
	case modelMeasureRecord:
		root := s.calls[view.TreeID]
		if _, ok := addBackendUsage(providerapi.Usage{}, (*providerapi.Usage)(&row.Usage)); !ok || row.CallSeq <= 0 || row.CallSeq != root.handoffCall || root.state != running || s.handoffReady() {
			return bad, driver.BindingMismatch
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
		if err := s.checkProgress(row); err != nil {
			return bad, err
		}
	case contextChange:
		if err := s.checkContextChange(seq, row); err != nil {
			return bad, err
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
		if r := row.Route; r != nil && (seq != 1 || r.TreeID != view.TreeID || r.Failed || r.WorkspaceKey != workspaceKey(row.WorkspaceID) || !validRoute(*r)) {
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
		if err := s.checkProgressStart(row); err != nil {
			return bad, err
		}
		if err := s.checkRootRules(row, history); err != nil {
			return bad, err
		}
		rule := history[row.Selection.Driver]
		if err := s.checkOfficialStart(row, rule); err != nil {
			return bad, err
		}
		if err := s.checkACPProfile(row, rule); err != nil {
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
		if row.Failure != nil && (row.State != failed || !row.Failure.Valid()) {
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
		if row.Failure != nil && (e.Type != "task_end" || e.State != driver.TaskFailed || !row.Failure.Valid()) {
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
		if e.Type == "usage" && e.Purpose != "" && e.Purpose != "image" && (e.Purpose != "compact" || rule.official) {
			return bad, driver.BindingMismatch
		}
		if e.Type == "usage" {
			if _, ok := addBackendUsage(providerapi.Usage{}, e.Usage); !ok || e.Tool != "" || e.Text != "" {
				return bad, errors.New("invalid usage receipt")
			}
		} else if e.Usage != nil && e.Type != "task_end" {
			return bad, errors.New("unexpected usage outside receipt")
		}
		if s.calls[id].selection.Driver == v2Antigravity && !validAntigravityOutput(e) {
			return bad, errors.New("invalid Antigravity output")
		}
		if rule.usage == v2NoUsage && (e.Type == "usage" || e.Usage != nil) {
			return bad, fmt.Errorf("%s does not record billable usage", rule.name)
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
			switch {
			case rule.usage == v2InterruptedUsage && e.Type == "usage":
				if err := s.checkClaudeUsage(id, e.Usage); err != nil {
					return bad, err
				}
			case rule.usage == v2InterruptedUsage && e.Usage != nil:
				return bad, errors.New("unexpected Claude usage on non-usage output")
			case e.Type == "usage":
				if _, ok := addBackendUsage(s.backendUsage(id), e.Usage); !ok {
					return bad, errors.New("invalid committed backend usage")
				}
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
		if row.Failure != nil && (row.State != failed || !row.Failure.Valid()) {
			return bad, errors.New("invalid run failure")
		}
		if s.active == "" || s.active != row.RunID {
			return bad, errors.New("run finish does not match the active run")
		}
		if err := s.checkFinishMedia(row); err != nil {
			return bad, err
		}
		if err := s.checkConversation(row); err != nil {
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
	if handoff && row.Error == string(driver.HandoffResumeUnverified) && attempt.record.Action != "resume" {
		return errors.New("unverified resume without a recovery target")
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
	if err := s.checkFinishUsage(root, row.BackendInterrupted, row.Usage, rule); err != nil {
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

func (s *treeState) checkFinishUsage(id string, interrupted bool, usage *providerapi.Usage, rule v2DriverRule) error {
	call := s.calls[id]
	if usage == nil {
		if interrupted && rule.usage == v2InterruptedUsage && call.usageRecorded {
			return errors.New("Claude interruption follows committed turn usage")
		}
		return nil
	}
	if rule.usage != v2InterruptedUsage || !interrupted {
		return errors.New("finish usage requires an official Claude interruption")
	}
	return s.checkClaudeUsage(id, usage)
}

func (s *treeState) checkClaudeUsage(id string, usage *providerapi.Usage) error {
	if s.calls[id].usageRecorded {
		return errors.New("repeated committed Claude turn usage")
	}
	if _, ok := addBackendUsage(s.backendUsage(id), usage); !ok ||
		usage.Cost.Currency != "" && usage.Cost.Currency != "USD" ||
		usage.PromptTokens() > math.MaxInt64-usage.OutputTokens ||
		usage.Has(providerapi.UsageTotal) && usage.TotalTokens-usage.PromptTokens() < usage.OutputTokens {
		return errors.New("invalid committed Claude usage")
	}
	if total, complete := usage.ExclusiveTotal(); complete && (!usage.Has(providerapi.UsageTotal) || usage.TotalTokens != total) {
		return errors.New("invalid committed Claude usage")
	}
	return nil
}

func (r v2DriverRule) checkReclaim(state, scope, cause string) error {
	if !r.official && scope == "" && cause == "" {
		return nil
	}
	if !r.recordsReclaim() {
		return errors.New("unexpected process reclamation details")
	}
	switch scope {
	case proctree.Tree:
	case proctree.RootOnly, proctree.Unconfirmed:
		if cause == "" {
			return errors.New("incomplete process reclamation requires a cause")
		}
	default:
		return errors.New("invalid process reclamation scope")
	}
	if len(cause) > maxTurnErrorBytes || (state == completed && cause != "") {
		return errors.New("invalid committed reclamation error")
	}
	return nil
}

func addBackendUsage(total providerapi.Usage, delta *providerapi.Usage) (providerapi.Usage, bool) {
	if delta == nil || !delta.Reported.Valid() || !delta.Cost.Valid() {
		return total, false
	}
	if delta.Cost.Currency != "" {
		if total.Cost.Currency != "" && total.Cost.Currency != delta.Cost.Currency ||
			total.Cost.Micros > math.MaxInt64-delta.Cost.Micros {
			return total, false
		}
		total.Cost.Currency = delta.Cost.Currency
		total.Cost.Micros += delta.Cost.Micros
	}
	total.Reported |= delta.Reported
	for _, count := range []struct {
		total *providerapi.TokenCount
		delta providerapi.TokenCount
	}{
		{&total.TotalTokens, delta.TotalTokens},
		{&total.InputTokens, delta.InputTokens},
		{&total.OutputTokens, delta.OutputTokens},
		{&total.ReasoningTokens, delta.ReasoningTokens},
		{&total.CacheReadTokens, delta.CacheReadTokens},
		{&total.CacheWriteTokens, delta.CacheWriteTokens},
	} {
		if count.delta < 0 || *count.total > math.MaxInt64-count.delta {
			return total, false
		}
		*count.total += count.delta
	}
	return total, total.InputTokens <= math.MaxInt64-total.CacheReadTokens &&
		total.InputTokens+total.CacheReadTokens <= math.MaxInt64-total.CacheWriteTokens
}

func (s *treeState) apply(view treeProjection, record any, history v2DriverRules) {
	previous := s.workflow
	s.view, s.workflow = view.TreeView, view.workflow
	switch row := record.(type) {
	case usageBaselineRecord:
		s.setBackendUsage(row.TaskID, providerapi.Usage(row.Total))
	case modelCallRecord:
		s.applyModelCall(view.Seq, row)
	case modelMeasureRecord:
		call := s.calls[view.TreeID]
		call.handoffCall = -row.CallSeq
		s.calls[view.TreeID] = call
	case recallRecord:
		s.applyRecall(view.Seq, row)
	case receivedRecord:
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
		if row.WorkflowVersion != 0 {
			s.workflowRef, s.workflowDigest, s.workflowModels = row.WorkflowRef, row.WorkflowDigest, row.WorkflowModels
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
		}
	case taskAdmissionRecord:
		s.shared.addDependency(row.RunID, row.Input)
		if row.WorkflowModel != nil {
			s.replacePlanetModel(row.planetModel())
		}
		s.noteCandidateEffect(row.ParentID)
		node := s.nodes[row.TaskID]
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
			requireApproval: row.Binding.PermissionMode == "approval"}
	case candidateSwitchRecord:
		s.applyCandidateSwitch(view.Seq, row)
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
		s.noteCandidateEffect(row.TaskID)
		call := s.calls[row.TaskID]
		call.interaction, call.state = row.pending(), waiting
		s.calls[row.TaskID] = call
	case interactionAnswerRecord:
		call := s.calls[row.TaskID]
		call.state = queued
		s.calls[row.TaskID] = call
	case workflowSeedRecord:
		if s.seedMedia != nil {
			s.bindWorkflowMedia(s.workflow.Graph.StarID(), *s.seedMedia)
		}
	case outputRecord:
		s.addSharedEvidence(view.Seq, row)
		if row.Media != nil {
			s.bindWorkflowMedia(previous.InFlight, *row.Media)
		}
		id := s.outputTaskID(row.Event)
		if row.Event.Type != "task_start" {
			s.noteCandidateEffect(id)
		}
		call := s.calls[id]
		rule := history[call.selection.Driver]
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
			if rule.usage == v2InterruptedUsage {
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
		}
		s.startSharedRun()
	case finishRecord:
		if attempt, ok := s.handoffs[row.RunID]; ok && attempt.appliedSeq == 0 {
			switch row.Error {
			case string(driver.HandoffResumeUnverified), string(driver.HandoffContextOverflow), string(driver.HandoffUnconfirmed):
				attempt.reason = row.Error
			}
			s.handoffs[row.RunID] = attempt
		}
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
