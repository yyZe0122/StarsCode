package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Overrides are invocation-local. A queued continuation inherits the same
// values, never a change to the shared profile or the provider snapshot.
type turnOverrides struct {
	systemPrompt     *string
	subagentModel    string
	skipHistoryMedia bool
}

type turn struct {
	overrides        turnOverrides
	finishing        atomic.Bool // terminal publication and final snapshot under the tree lock
	checkpoint       *TurnCheckpoint
	id               string
	promptLanguage   promptlang.Language
	tree             *turnTree
	workspace        string
	workspaceID      string
	isWorkflow       bool // immutable from lease acquisition
	engineMu         sync.Mutex
	engine           *workspace
	snapshot         *providerconfig.Snapshot
	profileAccess    profileAccess
	rootCandidates   *profileCandidates
	rootDirectory    driver.TaskDirectory
	root             *scheduledCall // protected by Core.mu
	progress         bool
	material         *importMaterial
	calls            map[string]*scheduledCall
	cancellations    []*scheduledCall
	workflowProfiles map[driver.ProfileRef]agentprofile.ProfileV1 // immutable during this run
	steerReady       chan struct{}
	steerInputs      map[string]liveSteer // protected by the tree lock
	steered          bool
	rootInputBytes   int // escaped prompt size for candidate request limits
	rootInputMedia   []providerapi.MediaRef
	skipHistoryMedia bool
	rootMedia        []providerapi.MediaRef // authorized replay and input for this root only
}

func (c *Core) StartTurn(params localipc.StartTurnParams) (localipc.StartTurnResult, error) {
	return c.startTurn(params, nil)
}

func (c *Core) startTurn(params localipc.StartTurnParams, wf *workflowTurn) (localipc.StartTurnResult, error) {
	return c.startTurnWithSteers(c.life, params, wf, nil)
}

func (c *Core) startTurnWithSteers(command context.Context, params localipc.StartTurnParams, wf *workflowTurn, next *steerContinuation) (localipc.StartTurnResult, error) {
	var overrides turnOverrides
	if next != nil {
		overrides = next.owner.overrides
	} else {
		if params.SystemPrompt != nil {
			overrides.systemPrompt = new(*params.SystemPrompt)
		}
		if params.SubagentModel != nil {
			overrides.subagentModel = *params.SubagentModel
		}
		overrides.skipHistoryMedia = params.SkipHistoryMedia != nil && *params.SkipHistoryMedia
	}
	return c.startTurnWithOverrides(command, params, wf, next, overrides)
}

func (c *Core) startTurnWithOverrides(command context.Context, params localipc.StartTurnParams, wf *workflowTurn, next *steerContinuation, overrides turnOverrides) (_ localipc.StartTurnResult, resultErr error) {
	var noRun localipc.StartTurnResult
	if !c.beginActivity() {
		c.recordTurnDiagnostic(diagnostics.TurnStart, nil, diagnostics.Cancelled)
		return noRun, errClosing
	}
	defer c.endActivity()
	var r *turn
	defer func() {
		if resultErr != nil {
			code, _ := errors.AsType[localipc.CommandError](resultErr)
			c.recordTurnDiagnostic(diagnostics.TurnStart, r, turnDiagnosticResult(resultErr), localipc.CommandFailure(code, resultErr))
		}
	}()
	if wf != nil && overrides != (turnOverrides{}) {
		return noRun, selectionFailure(driver.InvalidSelection)
	}
	if ref := overrides.subagentModel; ref != "" {
		if _, _, valid := driver.SplitModelRef(ref); !valid || c.shouldWithholdInput(ref) {
			return noRun, selectionFailure(driver.InvalidSelection)
		}
	}
	fresh := params.SessionID == nil
	if wf != nil && !fresh {
		// Successors never archive supervisor state or private control input.
		params.Input = ""
	} else if len(params.Input) > session.MaxTreeInputBytes || !utf8.ValidString(params.Input) ||
		(!params.HasAttachments() && strings.TrimSpace(params.Input) == "") {
		return noRun, localipc.CommandError("invalid_input")
	}
	if params.ValidateAttachments() != nil || params.HasAttachments() && wf != nil {
		return noRun, localipc.CommandError("invalid_input")
	}
	if err := params.ValidateTimeout(); err != nil {
		return noRun, commandError("invalid_timeout", err)
	}
	if err := checkRootSelection(params); err != nil {
		return noRun, selectionFailure(err)
	}
	var payload *driver.Handoff
	if params.HasAttachments() && strings.TrimSpace(params.Input) == "" {
		params.Input = ""
	}
	if h := params.Handoff; h != nil {
		if params.SessionID == nil || !h.Confirmed || params.HasAttachments() {
			return noRun, selectionFailure(driver.InvalidHandoff)
		}
		if h.Context == nil && (h.Action != "" || h.ConfirmNew) || h.Context != nil &&
			(h.Context.InputBytes != len(params.Input) || h.Context.InputSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(params.Input))) ||
				h.Action == "" || (h.Action == "replace") != h.ConfirmNew) {
			return noRun, selectionFailure(driver.InvalidHandoff)
		}
		confirmed, err := driver.NewHandoffFor(params.PromptLanguage, h.Body)
		if err != nil {
			return noRun, selectionFailure(err)
		}
		payload = &confirmed
	}
	path, info, id, err := resolveWorkspace(params.Workspace)
	// A managed path must never redirect a new start to another directory,
	// even if something now occupies a removed checkout's old location.
	if (err != nil || !sameWorktreePath(params.Workspace, path)) && c.rootIDForWorkspace(params.Workspace) != "" {
		if m, lookup := c.RootWorktrees().ByDirectory(filepath.Clean(params.Workspace)); lookup == nil && m.Status == session.RootWorktreeCleaned {
			return noRun, rootWorktreeCommandError(ErrRootWorktreeCleaned)
		}
		return noRun, commandError(errInvalidWorkspace, ErrRootWorktreeIdentity)
	}
	if err != nil {
		return noRun, commandError(errInvalidWorkspace, err)
	}
	release, err := c.admitRootWorkspace(path)
	if err != nil {
		return noRun, err
	}
	if release != nil {
		defer release()
	}

	var (
		w             *workspace
		snapshot      *providerconfig.Snapshot
		binding       sessionBinding
		t             *turnTree
		treeID        string
		handle        driver.Handle
		reclaim       *proctree.CleanupError
		adapter       driverAdapter
		selection     driver.Selection
		rules         rulesRecord
		limits        treeLimits
		budget        budgetRecord
		handoff       *handoffRecord
		acpProfile    *acpProfileRecord
		scope         officialScope
		profile       profileRecord
		candidates    *profileCandidates
		rootDirectory driver.TaskDirectory
		media         rootMediaAdmission
		accepted      bool
	)
	media.skipHistory = overrides.skipHistoryMedia
	var closeCtx context.Context = c.cutoff
	var stopClose context.CancelFunc
	defer func() {
		media.finish(false)
		if stopClose != nil {
			defer stopClose()
		}
		if handle != nil {
			if err := c.closeDriverHandle(closeCtx, handle, adapter.id, nil, reclaim); err != nil {
				resultErr = errors.Join(resultErr, err)
			}
		}
		// On acceptance runScheduledRoot owns the reference through any
		// implicit successor and its possible rejection.
		if t != nil && !accepted {
			if r != nil {
				t.mu.Lock()
				if next != nil {
					t.lease.Store(next.owner)
				} else {
					t.lease.Store(nil)
				}
				t.mu.Unlock()
			}
			c.releaseTree(t)
		}
		if !accepted {
			if w != nil {
				c.releaseWorkspace(w)
			}
			if snapshot != nil {
				c.releaseSnapshot(snapshot)
			}
		}
	}()
	route := session.RoutingUsage{WorkspaceKey: workspaceKey(id)}
	defer func() {
		if route.CallID != "" {
			route.TreeID = ""
			if err := c.log.Database().SaveRoutingUsage(c.cutoff, route); err != nil {
				resultErr = commandError(errStorage, err)
			}
		}
	}()
	if fresh {
		var roots []rootChoice
		if wf != nil {
			roots, err = c.chooseWorkflowRoot(path, wf, params.PromptLanguage)
		} else {
			roots, err = c.chooseRoot(params, path, driver.Selection{}, nil, treeLimits{}, false)
		}
		if err != nil {
			return noRun, err
		}
		snapshot = roots[0].snapshot
		for i := range roots {
			if err := c.applyTurnPrompt(&roots[i], overrides.systemPrompt); err != nil {
				return noRun, err
			}
		}
		roots, err = media.prepareFresh(c, id, roots, params, wf)
		if err != nil {
			return noRun, err
		}
		choice := roots[0]
		if len(roots) > 1 {
			if !workspaceMatches(path, info, id) {
				return noRun, workspaceChanged(path)
			}
			choice, err = c.routeStar(roots, params, media.first(), &route)
			if err != nil {
				if c.life.Err() != nil || command.Err() != nil {
					return noRun, err
				}
				// The isolated router never executes the task. Retain any
				// failed routing charge and dispatch the task exactly once.
				c.recordDiagnostic(diagnostics.Warn, diagnostics.ModelRoute, diagnostics.Failed, diagnostics.Fields{Failure: knownFailure(err)})
				choice = roots[0]
			}
			if !workspaceMatches(path, info, id) {
				return noRun, workspaceChanged(path)
			}
		}
		if wf != nil {
			wf.models = choice.planets
		}
		candidates = choice.candidates
		binding = choice.evidence
		selection = choice.spec.Selection
		adapter = choice.adapter
		rules = rulesRecord(choice.spec.Rules.Summary())
		limits, budget = choice.limits, choice.budget
		acpProfile = choice.binding.profile
		scope = choice.binding.scope
		profile = choice.profile
		w, err = c.prepareRootWorkspace(adapter, path, info, id, snapshot, "", true)
		if err != nil {
			return noRun, err
		}
		if w != nil {
			path, choice.spec.Workspace = w.path, w.path
		}
		backend, err := adapter.bind(choice.binding, driverOpen{workspace: w, spec: choice.spec, evidence: binding})
		if err != nil {
			return noRun, selectionFailure(err)
		}
		c.setRootDirectory(&choice, turnProfileAccess(params), id, 1)
		rootDirectory = choice.spec.Directory
		if c.life.Err() != nil {
			return noRun, errClosing
		}
		handle, err = backend.Open(c.life, choice.spec)
		if err != nil {
			reclaim = c.driverStartCleanup(handle, adapter.id, err)
			return noRun, c.driverFailure(err)
		}
		selection.BackendRef = handle.Ref()
		if w != nil {
			treeID = selection.BackendRef
			if !adapter.validRef(treeID) {
				return noRun, c.driverFailure(errors.New("driver returned an invalid tree ID"))
			}
		} else {
			treeID = session.NewID()
		}
	} else {
		treeID = *params.SessionID
		if !idPattern.MatchString(treeID) {
			return noRun, errUnsupportedTree
		}
	}
	t = c.tree(treeID)
	var reserved *turn
	if next != nil {
		reserved = next.owner
	}
	r, err = c.claimTurn(t, fresh, path, info, id, wf, reserved, params.PromptLanguage)
	if err != nil {
		return noRun, err
	}
	var checkedBinding backendIdentity
	var checkedSeq int64
	if !fresh {
		state := t.state
		if wf != nil && wf.previousRunID != "" {
			// The automatic lease still admits supplements. Pin the head
			// and immutable graph while checking the unchanged bindings
			// outside the lock. Revalidate against the live tree below.
			t.mu.Lock()
			before := *t.state
			t.mu.Unlock()
			state = &before
		}
		checkedSeq = state.view.Seq
		if block := state.reuseBlock(state.selection); payload == nil && block != "" {
			return noRun, block
		}
		if wf != nil && wf.previousRunID != "" {
			wf.admissionOnly = true
		}
		snapshot, err = c.acquireBoundSnapshot(state, params, wf, payload != nil)
		if err != nil {
			return noRun, err
		}
		if wf != nil && wf.controlInput != "" && c.shouldWithholdInput(wf.controlInput) {
			return noRun, localipc.CommandError("invalid_input")
		}
		if payload == nil {
			previous, _ := c.drivers.lookup(state.selection.Driver) // acquireBoundSnapshot verified the registration.
			checkedBinding = identityOf(state.selection)
			w, err = c.prepareRootWorkspace(previous, r.workspace, info, id, snapshot, checkedBinding.ref, false)
			if err != nil {
				return noRun, err
			}
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !fresh {
		if t.problem != nil {
			return noRun, t.problem
		}
		state, err := c.syncTree(c.life, t, nil)
		if err != nil {
			return noRun, err
		}
		if state.active != "" {
			return noRun, errRunUnresolved
		}
		if state.workspaceID != id || !workspaceMatches(state.workspace, info, id) {
			return noRun, errWorkspaceMismatch
		}
		if state.archivedAt != "" {
			return noRun, errSessionArchived
		}
		if err := c.checkWorkflowResume(state, wf); err != nil {
			return noRun, err
		}
		if state.view.Seq != checkedSeq && payload == nil {
			if err := c.verifyRoot(snapshot, state); err != nil {
				return noRun, err
			}
		}
		limits = state.limits
		previous := state.selection
		var choice rootChoice
		var saved *rootBackend
		if payload != nil {
			if params.Handoff.BaseSeq != state.view.Seq || !strings.HasPrefix(params.Handoff.Body, state.handoffMediaNotice(params.PromptLanguage)) ||
				c.shouldWithholdInput(params.Handoff.Body) {
				return noRun, selectionFailure(driver.InvalidHandoff)
			}
			h := params.Handoff
			prepared, err := c.buildHandoff(t, snapshot, params, h.Context, &h.Body, false, overrides.systemPrompt)
			if err != nil {
				return noRun, err
			}
			choice, handoff = prepared.choice, &prepared.record
			if handoff.Action != h.Action || handoff.ConfirmationSHA256 != h.ConfirmationSHA256 || prepared.body != h.Body {
				return noRun, selectionFailure(driver.InvalidHandoff)
			}
			if prepared.material != nil {
				r.material = prepared.material
				payload = nil
			}
			if handoff.Action == "resume" {
				previous = driver.Selection(handoff.Previous.Selection)
				saved = new(state.rootBackends[identityOf(previous)])
			}
		} else {
			if t.unverified != nil && t.unverified.Reason == localipc.CodeResumeUnavailable {
				t.unverified = nil
			}
			if block := state.reuseBlock(previous); block != "" {
				return noRun, block
			}
			previousAdapter, known := c.drivers.lookup(previous.Driver)
			if !known {
				return noRun, selectionFailure(driver.UnknownDriver)
			}
			if checkedBinding != identityOf(previous) {
				return noRun, selectionFailure(driver.BindingMismatch)
			}
			bound := state.rootBackends[identityOf(previous)]
			saved = &bound
			if previousAdapter.kind == officialDriver {
				previous.Permission = bound.permission
			}
			if wf != nil {
				choice, err = c.resumeWorkflowRoot(snapshot, state, previous, wf, r.promptLanguage)
			} else {
				choice, err = c.chooseExistingRoot(snapshot, state, params, previous, limits, false)
			}
			if err != nil {
				return noRun, err
			}
			if err := c.applyTurnPrompt(&choice, overrides.systemPrompt); err != nil {
				return noRun, err
			}
		}
		if wf != nil || next != nil {
			if err := choice.spec.Selection.CheckPermissionCeiling(state.selection); err != nil {
				return noRun, selectionFailure(err)
			}
		}
		limits, budget = choice.limits, choice.budget
		acpProfile = choice.binding.profile
		scope = choice.binding.scope
		binding = choice.evidence
		// Compare queued steering against the effective drawing permission for this history.
		if wf == nil && saved != nil && binding.Drawing.Active && slices.ContainsFunc(state.rootMedia(previous), providerapi.MediaRef.IsVideo) {
			binding.Drawing.Active = false
		}
		if next != nil && (!state.sameSteerBinding(choice.spec.Selection, binding) || !state.steerCredentials(next.owner.snapshot, snapshot)) {
			return noRun, errConnectionChanged
		}
		if saved != nil && (saved.scope != scope || previous.Model == choice.spec.Selection.Model && !saved.binding.same(binding)) {
			return noRun, errConnectionChanged
		}
		profile = choice.profile
		adapter = choice.adapter
		if err := state.checkTreeFit(limits); err != nil {
			return noRun, selectionFailure(err)
		}
		if wf == nil {
			if err := media.prepareResume(c, id, state, choice, params, w); err != nil {
				return noRun, err
			}
		}
		selection = choice.spec.Selection
		c.setRootDirectory(&choice, turnProfileAccess(params), state.workspaceID, len(state.nodes))
		rootDirectory = choice.spec.Directory
		head := state.view.Seq
		var resumeUnavailable bool
		// The lease reserves this admission. Driver startup and the Native
		// workspace factory may block and must not hold the tree lock.
		t.mu.Unlock()
		err = func() error {
			defer t.mu.Lock()
			var point *driver.ResumePoint
			if handoff != nil {
				w, err = c.prepareRootWorkspace(adapter, r.workspace, info, id, snapshot, "", false)
				if err != nil {
					return err
				}
				if w != nil {
					choice.spec.Workspace = w.path
				}
				point = handoff.Point
			}
			backend, err := adapter.bind(choice.binding, driverOpen{workspace: w, spec: choice.spec, evidence: binding, saved: saved, point: point})
			if err != nil {
				return selectionFailure(err)
			}
			if c.life.Err() != nil {
				return errClosing
			}
			if saved == nil {
				handle, err = backend.Open(c.life, choice.spec)
			} else {
				handle, err = backend.Resume(c.life, previous.BackendRef, choice.spec)
				resumeUnavailable = err == acp.ErrResumeUnavailable
			}
			return err
		}()
		if t.problem != nil {
			return noRun, t.problem
		}
		if t.lease.Load() != r || c.life.Err() != nil {
			return noRun, errClosing
		}
		state, syncErr := c.syncTree(c.life, t, nil)
		if syncErr != nil {
			return noRun, syncErr
		}
		if state.archivedAt != "" {
			return noRun, errSessionArchived
		}
		// Automatic supervision constructs its input after admission. A
		// supplement received while Resume was opening is still for this
		// successor. Explicit decisions retain their original head check.
		supplemented := wf != nil && wf.previousRunID != "" && state.canResumeWorkflow(c.instance, wf.previousRunID) &&
			state.workflow.RequirementsSeq == state.view.Seq
		if state.view.Seq != head && !supplemented || state.active != "" {
			return noRun, errHeadConflict
		}
		if err != nil {
			if handoff != nil && handoff.Point != nil && errors.Is(err, driver.HandoffResumeUnverified) &&
				!errors.Is(err, driver.HandoffUnconfirmed) && !officialPermissionUnavailable(err) {
				t.unverified = handoff
			}
			reclaim = c.driverStartCleanup(handle, adapter.id, err)
			if resumeUnavailable && params.Continuity && wf == nil && next == nil && handoff == nil &&
				handle == nil && reclaim == nil && command.Err() == nil && !params.HasAttachments() && params.ProfileRef == nil &&
				state.allowsShared() && choice.binding.profile != nil && choice.binding.profile.localCommand() &&
				saved.acpProfile == *choice.binding.profile && saved.binding.ACPModeSHA256 == binding.ACPModeSHA256 &&
				selection.Role == state.selection.Role && adapter.caps.AcceptsHandoff() {
				question := handoffQuestion(len(params.Input), fmt.Sprintf("%x", sha256.Sum256([]byte(params.Input))))
				if err := state.checkHandoffAccess(selection, question); err != nil {
					return noRun, selectionFailure(err)
				}
				t.unverified = new(c.resumeRejection(state, choice, params, question))
				return noRun, localipc.CommandError(localipc.CodeResumeUnavailable)
			}
			if wf != nil && wf.admissionOnly {
				wf.admissionOnly = handle == nil && reclaim == nil && adapter.workflowLaunchRejected(err)
			}
			return noRun, c.driverFailure(err)
		}
		if wf != nil {
			wf.admissionOnly = false
		}
		selection.BackendRef = handle.Ref()
		if saved == nil {
			if !adapter.validRef(selection.BackendRef) || state.backendRefUsed("", selection, scope) {
				return noRun, selectionFailure(driver.BindingMismatch)
			}
		} else if selection.BackendRef != previous.BackendRef {
			return noRun, c.driverFailure(errors.New("driver changed the backend reference on resume"))
		}
		rules = rulesRecord(choice.spec.Rules.Summary())
	}
	var input *inputRecord
	if next != nil && next.withheld {
		input = &inputRecord{Kind: inputUser, State: inputWithheld}
	} else {
		input, err = c.admissionInput(r, treeID, params.Input)
		if err != nil {
			return noRun, err
		}
	}
	if !workspaceMatches(path, info, id) || (w != nil && !workspaceMatches(w.path, info, id)) {
		if w != nil {
			c.markWorkspaceStale(w)
		}
		if fresh {
			return noRun, workspaceChanged(path)
		}
		return noRun, errWorkspaceMismatch
	}
	if !adapter.validRef(selection.BackendRef) {
		return noRun, c.driverFailure(errors.New("driver returned an invalid backend reference"))
	}
	if wf == nil && slices.ContainsFunc(media.refs, providerapi.MediaRef.IsVideo) {
		binding.Drawing.Active = false
	}
	started := startRecord{
		RunID: r.id, InstanceID: c.instance, Workspace: r.workspace, WorkspaceID: r.workspaceID,
		PromptLanguage: r.promptLanguage,
		Selection:      selectionRecord(selection), Profile: profile, Handoff: handoff, Rules: &rules, Limits: &limits, Budget: &budget, SchedulerVersion: schedulerVersion,
		WorktreeVersion: worktreeVersion, InteractionVersion: interactionVersion, ACPProfile: acpProfile,
		InputVersion: inputVersion, Input: input, OfficialScope: scope, Binding: binding,
		CandidateCount: candidates.count(),
	}
	if route.CallID != "" {
		route.TreeID = treeID
		started.Route = new(route)
	}
	r.progress = wf == nil && profile == (profileRecord{}) && adapter.caps.ProgressProof
	if (r.progress || binding.HostTools.NotebookRegistered) && (fresh || handoff != nil && handoff.Action != "resume") {
		if opened, ok := handle.(driver.RegistrationReporter); ok {
			started.CodexToolsSHA256 = opened.RegistrationSHA256()
		}
	}
	if next != nil {
		started.SteeredFrom = &next.source
	}
	executionInput := params.Input
	if wf != nil {
		if err := wf.bindStart(r, &started, snapshot); err != nil {
			return noRun, err
		}
		if wf.control != nil && t.state.workflow.SeedRecoveryPending() {
			executionInput, err = c.seedRecoveryInput(t.state, started, snapshot.PermissionRules, handle)
			if err != nil {
				return noRun, err
			}
		} else if wf.controlInput != "" {
			a := wf.control
			ref := workflowControlInput(treeID, a.NodeID, t.state.workflow.Nodes[a.NodeID].AttemptNo+1, a.InputSHA256, a.InputBytes)
			if err := c.log.WriteTreeArtifact(c.life, ref, wf.controlInput); err != nil {
				return noRun, errStorage
			}
			if a.NodeID == started.WorkflowAttempt.NodeID {
				executionInput = wf.controlInput
			}
		}
	}
	if err := media.publish(treeID, &started); err != nil {
		return noRun, err
	}
	if !c.beginActivity() {
		return noRun, errClosing
	}
	// Capture outside the model's time budget. A failed snapshot never
	// prevents admission and cannot be mistaken for a ready checkpoint.
	r.checkpoint, _ = c.beginCheckpoint(c.life, r.workspace, session.CheckpointKey{
		TreeID: treeID, RunID: r.id, StartSeq: t.state.view.Seq + 1,
	}, true)
	at := time.Now()
	appendCtx := localipc.WithCommand(c.life, command)
	if params.TimeoutMS != nil {
		budget.Deadline = at.Add(time.Duration(*params.TimeoutMS) * time.Millisecond).UTC()
		cutoff := budget.Deadline.Add(closeGrace)
		var stopAppend context.CancelFunc
		appendCtx, stopAppend = context.WithDeadline(appendCtx, cutoff)
		defer stopAppend()
		commitCtx, stopConfirm := context.WithDeadline(c.cutoff, cutoff)
		closeCtx, stopClose = commitCtx, stopConfirm
	}
	preserve, err := c.commitTreeRecord(appendCtx, t, runStarted, started, func(event session.TreeEvent) (session.TreeEvent, error) {
		return c.confirmTreeEvent(closeCtx, t, event)
	})
	if preserve {
		route.CallID = ""
	}
	media.finish(preserve)
	if err != nil {
		if !preserve && r.checkpoint != nil {
			if cleanup := r.checkpoint.discardBefore(c.cutoff); cleanup != nil {
				err = errors.Join(err, cleanup)
			}
		}
		c.endActivity()
		if err == context.Canceled {
			return noRun, errClosing
		}
		if err == context.DeadlineExceeded || err == errAppendDeadline {
			return noRun, commandError(errTeardownDeadline, err)
		}
		return noRun, commandError(errStorage, err)
	}
	if r.checkpoint != nil {
		if err := c.pruneCheckpoints(c.life, treeID, false, ""); err != nil {
			c.cleanupWarning(treeID)
		}
	}
	r.engine, r.snapshot, r.overrides = w, snapshot, overrides
	r.rootCandidates = candidates
	r.rootDirectory = rootDirectory
	r.profileAccess = turnProfileAccess(params)
	if wf != nil {
		r.profileAccess = wf.access
	}
	if wf == nil {
		r.rootInputMedia = media.refs
		r.skipHistoryMedia = media.skipHistory
		if candidates != nil && len(media.refs) != 0 {
			r.rootInputBytes = imageInputBytes(snapshot, params.Input, true)
		}
		if w != nil {
			r.rootMedia = append(slices.Clip(media.replay), media.refs...)
		}
	}
	r.configureSteering(started, adapter)
	accepted = true
	c.recordTurnDiagnostic(diagnostics.TurnStart, r, diagnostics.OK)
	c.startScheduled(r, t.state.view.Seq, at, budget, handle, executionInput, adapter, payload)
	handle = nil
	return localipc.StartTurnResult{TreeID: treeID, RunID: r.id}, nil
}

func (c *Core) driverFailure(err error) error {
	if c.life.Err() != nil {
		var cleanup *proctree.CleanupError
		if errors.As(err, &cleanup) {
			c.recordShutdownError(cleanup)
			return commandError(errClosing, cleanup)
		}
		return errClosing
	}
	return selectionFailure(err)
}

func (c *Core) claim(t *turnTree, fresh bool, path string, info os.FileInfo, id string) (*turn, error) {
	return c.claimTurn(t, fresh, path, info, id, nil, nil, "")
}

func (c *Core) claimTurn(t *turnTree, fresh bool, path string, info os.FileInfo, id string, wf *workflowTurn, reserved *turn, lang promptlang.Language) (*turn, error) {
	if current := t.lease.Load(); !fresh && current != nil && current != reserved && !current.finishing.Load() {
		// A competing request must see the lease even when its owner is
		// still holding the tree lock to commit an event.
		if current.workspaceID != id || !workspaceMatches(current.workspace, info, id) {
			return nil, errWorkspaceMismatch
		}
		return nil, errRunBusy
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.problem != nil {
		return nil, t.problem
	}
	if fresh {
		if t.seeded || t.state != nil {
			return nil, commandError(errStorage, errors.New("new session ID already belongs to a tree"))
		}
		t.state = emptyTree(t.id)
	} else {
		state, err := c.loadTreeChecked(t, func(state *treeState) error {
			if state.workspaceID == id && workspaceMatches(state.workspace, info, id) {
				return nil
			}
			if c.rootIDForWorkspace(state.workspace) != "" {
				if m, err := c.RootWorktrees().ByDirectory(state.workspace); err == nil && m.Status == session.RootWorktreeCleaned && m.DirectoryID == state.workspaceID {
					return rootWorktreeCommandError(ErrRootWorktreeCleaned)
				}
			}
			return errWorkspaceMismatch
		})
		if err != nil {
			return nil, err
		}
		if state.archivedAt != "" {
			return nil, errSessionArchived
		}
		if t.lease.Load() != reserved || reserved != nil && (state.lastRun != reserved.id || state.instance != c.instance) {
			return nil, errRunBusy
		}
		if state.rootEvidence().Identity == "" {
			return nil, errBindingMissing
		}
		if state.active != "" {
			return nil, errRunUnresolved
		}
		if err := c.checkWorkflowResume(state, wf); err != nil {
			return nil, err
		}
		path = state.workspace
	}
	r := &turn{id: session.NewID(), tree: t, workspace: path, workspaceID: id, promptLanguage: lang, isWorkflow: wf != nil}
	t.lease.Store(r)
	return r, nil
}

func (c *Core) Status(params localipc.RunParams) (localipc.StatusResult, error) {
	return commandHost{c, c.life}.Status(params)
}

func (h commandHost) Status(params localipc.RunParams) (localipc.StatusResult, error) {
	state, err := h.lookupRun(h.command, params, false)
	return localipc.StatusResult{State: state}, err
}

func (c *Core) CancelRun(params localipc.RunParams) error {
	_, err := c.lookupRun(c.life, params, true)
	return err
}

func (c *Core) lookupRun(ctx context.Context, params localipc.RunParams, cancel bool) (status string, err error) {
	if !idPattern.MatchString(params.TreeID) || !idPattern.MatchString(params.RunID) {
		return "", errNotFound
	}
	if !c.beginActivity() {
		return "", errClosing
	}
	defer c.endActivity()
	t := c.tree(params.TreeID)
	defer c.releaseTree(t)
	if known, err := c.runningCommand(t, params.RunID, cancel); known {
		return running, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	defer func() {
		if !cancel && err == nil && !c.server.BindHistoryTree(ctx, t.id) {
			status, err = "", errNotFound
		}
	}()
	if t.problem != nil {
		if t.state == nil {
			return "", t.problem
		}
		switch state := t.state.runs[params.RunID]; state {
		case running:
			return "", t.problem
		case "":
			return "", errNotFound
		default:
			return state, nil
		}
	}
	state, err := c.loadTree(t)
	if err != nil {
		if errors.Is(err, errUnsupportedTree) {
			return "", errNotFound
		}
		return "", err
	}
	if cancel && state.archivedAt != "" {
		return "", errSessionArchived
	}
	current, known := state.runs[params.RunID]
	if !known {
		return "", errNotFound
	}
	if current == running {
		r := t.lease.Load()
		if r == nil || r.id != params.RunID {
			return "", errRunUnresolved
		}
		if cancel {
			_, err := c.runningCommand(t, params.RunID, true)
			return current, err
		}
	}
	return current, nil
}
