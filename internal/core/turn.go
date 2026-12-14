package core

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type turn struct {
	id               string
	tree             *turnTree
	workspace        string
	workspaceID      string
	engineMu         sync.Mutex
	engine           *workspace
	snapshot         *providerconfig.Snapshot
	profileAccess    profileAccess
	rootCandidates   *profileCandidates
	root             *scheduledCall // protected by Core.mu
	calls            map[string]*scheduledCall
	cancellations    []*scheduledCall
	workflowProfiles map[driver.ProfileRef]agentprofile.ProfileV1 // immutable during this run
	rootInputMedia   *providerapi.MediaRef
	rootMedia        []providerapi.MediaRef // authorized replay and input for this root only
}

func (c *Core) StartTurn(params localipc.StartTurnParams) (localipc.StartTurnResult, error) {
	return c.startTurn(params, nil)
}

func (c *Core) startTurn(params localipc.StartTurnParams, wf *workflowTurn) (_ localipc.StartTurnResult, resultErr error) {
	var noRun localipc.StartTurnResult
	if !c.beginActivity() {
		c.recordTurnDiagnostic(diagnostics.TurnStart, nil, diagnostics.Cancelled)
		return noRun, errClosing
	}
	defer c.endActivity()
	var r *turn
	defer func() {
		if resultErr != nil {
			c.recordTurnDiagnostic(diagnostics.TurnStart, r, turnDiagnosticResult(resultErr))
		}
	}()
	fresh := params.SessionID == nil
	if wf != nil && !fresh {
		// Successors never archive supervisor state or private control input.
		params.Input = ""
	} else if len(params.Input) > session.MaxTreeInputBytes || !utf8.ValidString(params.Input) ||
		(params.Attachments == nil && strings.TrimSpace(params.Input) == "") {
		return noRun, localipc.CommandError("invalid_input")
	}
	if err := params.ValidateTimeout(); err != nil {
		return noRun, commandError("invalid_timeout", err)
	}
	if err := checkRootSelection(params); err != nil {
		return noRun, selectionFailure(err)
	}
	var payload *driver.Handoff
	if h := params.Handoff; h != nil {
		if params.SessionID == nil || !h.Confirmed || params.Attachments != nil {
			return noRun, selectionFailure(driver.InvalidHandoff)
		}
		confirmed, err := driver.NewHandoff(h.Body)
		if err != nil {
			return noRun, selectionFailure(err)
		}
		payload = &confirmed
	}
	path, info, id, err := resolveWorkspace(params.Workspace)
	if err != nil {
		return noRun, commandError(errInvalidWorkspace, err)
	}

	var (
		w          *workspace
		snapshot   *providerconfig.Snapshot
		binding    sessionBinding
		t          *turnTree
		treeID     string
		handle     driver.Handle
		reclaim    *proctree.CleanupError
		adapter    driverAdapter
		selection  driver.Selection
		rules      rulesRecord
		limits     treeLimits
		budget     budgetRecord
		handoff    *handoffRecord
		acpProfile *acpProfileRecord
		scope      officialScope
		profile    profileRecord
		candidates *profileCandidates
		media      rootMediaAdmission
		accepted   bool
	)
	var closeCtx context.Context = c.cutoff
	var stopClose context.CancelFunc
	defer func() {
		if media.claim != nil {
			media.claim.Release()
		}
		if stopClose != nil {
			defer stopClose()
		}
		if handle != nil {
			if err := c.closeDriverHandle(closeCtx, handle, adapter.id, nil, reclaim); err != nil {
				resultErr = errors.Join(resultErr, err)
			}
		}
		if t != nil {
			if r != nil && !accepted {
				t.mu.Lock()
				t.lease.Store(nil)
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
	if fresh {
		var choice rootChoice
		if wf != nil {
			choice, err = c.chooseWorkflowRoot(path, wf)
		} else {
			choice, err = c.chooseRoot(params, path, driver.Selection{}, nil, treeLimits{}, false)
		}
		if err != nil {
			return noRun, err
		}
		snapshot = choice.snapshot
		candidates = choice.candidates
		binding = choice.evidence
		if err := media.prepare(c, id, nil, choice, params, wf); err != nil {
			return noRun, err
		}
		selection = choice.spec.Selection
		adapter = choice.adapter
		rules = rulesRecord(choice.spec.Rules.Summary())
		limits, budget = choice.limits, choice.budget
		acpProfile = choice.binding.profile
		scope = choice.binding.scope
		profile = choice.profile
		if adapter.kind == nativeDriver {
			w, err = c.workspace(path, info, id, snapshot)
			if err != nil {
				return noRun, err
			}
			path = w.path
			choice.spec.Workspace = path
		}
		backend, err := choice.binding.bind(w, "", nil)
		if err != nil {
			return noRun, selectionFailure(err)
		}
		c.setRootDirectory(&choice, turnProfileAccess(params), id, 1)
		if c.life.Err() != nil {
			return noRun, errClosing
		}
		handle, err = backend.Open(c.life, choice.spec)
		if err != nil {
			reclaim = c.driverStartCleanup(handle, adapter.id, err)
			return noRun, c.driverFailure(err)
		}
		selection.BackendRef = handle.Ref()
		if adapter.kind == nativeDriver {
			treeID = selection.BackendRef
			if !adapter.validRef(treeID) {
				return noRun, c.driverFailure(errors.New("native driver returned an invalid session ID"))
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
	r, err = c.claimTurn(t, fresh, path, info, id, wf)
	if err != nil {
		return noRun, err
	}
	var root session.Session
	var checkedSeq int64
	if !fresh {
		state := t.state
		checkedSeq = state.view.Seq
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
		if payload == nil && state.selection.Driver == driver.NativeID {
			w, err = c.workspace(r.workspace, info, id, snapshot)
			if errors.Is(err, errInvalidWorkspace) {
				return noRun, errWorkspaceMismatch
			}
			if err != nil {
				return noRun, err
			}
			root, err = c.readNativeRoot(w, state.selection.BackendRef, info, id)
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
		if err := c.checkWorkflowResume(state, wf); err != nil {
			return noRun, err
		}
		if state.view.Seq != checkedSeq {
			if err := c.verifyRoot(snapshot, state); err != nil {
				return noRun, err
			}
		}
		limits = state.limits
		previous := state.selection
		var choice rootChoice
		var saved *rootBackend
		if payload != nil {
			if params.Handoff.BaseSeq != state.view.Seq || !strings.HasPrefix(params.Handoff.Body, state.handoffMediaNotice()) ||
				c.shouldWithholdInput(params.Handoff.Body) {
				return noRun, selectionFailure(driver.InvalidHandoff)
			}
			choice, err = c.chooseHandoff(snapshot, state, params)
			if err != nil {
				return noRun, err
			}
			record := c.prepareHandoffRecord(state, choice.spec.Selection, *payload).forBinding(choice.binding.scope, choice.evidence)
			if record.ConfirmationSHA256 != params.Handoff.ConfirmationSHA256 {
				return noRun, selectionFailure(driver.InvalidHandoff)
			}
			handoff = &record
		} else {
			previousAdapter, known := c.drivers.lookup(previous.Driver)
			if !known {
				return noRun, selectionFailure(driver.UnknownDriver)
			}
			if previousAdapter.kind == nativeDriver && root.ID != previous.BackendRef {
				return noRun, selectionFailure(driver.BindingMismatch)
			}
			bound := state.rootBackends[identityOf(previous)]
			saved = &bound
			if previousAdapter.kind == officialDriver {
				previous.Permission = bound.permission
			}
			if wf != nil {
				choice, err = c.resumeWorkflowRoot(snapshot, state, previous, wf)
			} else {
				choice, err = c.chooseExistingRoot(snapshot, state, params, previous, limits, false)
			}
			if err != nil {
				return noRun, err
			}
		}
		limits, budget = choice.limits, choice.budget
		acpProfile = choice.binding.profile
		scope = choice.binding.scope
		binding = choice.evidence
		if saved != nil && (saved.scope != scope || previous.Model == choice.spec.Selection.Model && !saved.binding.same(binding)) {
			return noRun, errConnectionChanged
		}
		profile = choice.profile
		adapter = choice.adapter
		if err := state.checkTreeFit(limits); err != nil {
			return noRun, selectionFailure(err)
		}
		if err := media.prepare(c, id, state, choice, params, wf); err != nil {
			return noRun, err
		}
		selection = choice.spec.Selection
		if handoff != nil && adapter.kind == nativeDriver {
			w, err = c.workspace(state.workspace, info, id, snapshot)
			if errors.Is(err, errInvalidWorkspace) {
				return noRun, errWorkspaceMismatch
			}
			if err != nil {
				return noRun, err
			}
			choice.spec.Workspace = w.path
		}
		backend, err := choice.binding.bind(w, selection.BackendRef, saved)
		if err != nil {
			return noRun, selectionFailure(err)
		}
		if acpProfile != nil && saved != nil && !saved.ruleFree {
			return noRun, selectionFailure(driver.RulesError)
		}
		c.setRootDirectory(&choice, turnProfileAccess(params), state.workspaceID, len(state.nodes))
		if c.life.Err() != nil {
			return noRun, errClosing
		}
		if handoff != nil {
			handle, err = backend.Open(c.life, choice.spec)
		} else {
			choice.spec.PriorUsage = saved.usage
			handle, err = backend.Resume(c.life, previous.BackendRef, choice.spec)
		}
		if err != nil {
			reclaim = c.driverStartCleanup(handle, adapter.id, err)
			if wf != nil && wf.admissionOnly {
				wf.admissionOnly = handle == nil && reclaim == nil && workflowLaunchRejected(adapter.id, err)
			}
			return noRun, c.driverFailure(err)
		}
		if wf != nil {
			wf.admissionOnly = false
		}
		selection.BackendRef = handle.Ref()
		if handoff != nil {
			if !adapter.validRef(selection.BackendRef) || state.backendRefUsed("", selection, scope) {
				return noRun, selectionFailure(driver.BindingMismatch)
			}
		} else if selection.BackendRef != previous.BackendRef {
			return noRun, c.driverFailure(errors.New("driver changed the backend reference on resume"))
		}
		rules = rulesRecord(choice.spec.Rules.Summary())
	}
	input, err := c.admissionInput(r, treeID, params.Input)
	if err != nil {
		return noRun, err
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
	started := startRecord{
		RunID: r.id, InstanceID: c.instance, Workspace: r.workspace, WorkspaceID: r.workspaceID,
		Selection: selectionRecord(selection), Profile: profile, Handoff: handoff, Rules: &rules, Limits: &limits, Budget: &budget, SchedulerVersion: schedulerVersion,
		WorktreeVersion: worktreeVersion, InteractionVersion: interactionVersion, ACPProfile: acpProfile,
		InputVersion: inputVersion, Input: input, Media: media.ref, OfficialScope: scope, Binding: binding,
		CandidateCount: candidates.count(),
	}
	if wf == nil && binding.Drawing.Active && (media.ref != nil && media.ref.IsVideo() ||
		slices.ContainsFunc(t.state.rootMedia(selection), providerapi.MediaRef.IsVideo)) {
		started.Binding.Drawing.Active = false
	}
	executionInput := params.Input
	if wf != nil {
		if err := wf.bindStart(r, &started); err != nil {
			return noRun, err
		}
		if wf.controlInput != "" {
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
	if media.claim != nil {
		ref, err := media.claim.Publish(treeID)
		if err != nil {
			return noRun, mediaError(err)
		}
		started.Media = &ref
	}
	if !c.beginActivity() {
		return noRun, errClosing
	}
	at := time.Now()
	appendCtx := c.life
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
	if preserve && media.claim != nil {
		media.claim.Seal()
		media.claim = nil
	}
	if err != nil {
		c.endActivity()
		if err == context.Canceled {
			return noRun, errClosing
		}
		if err == context.DeadlineExceeded || err == errAppendDeadline {
			return noRun, commandError(errTeardownDeadline, err)
		}
		return noRun, commandError(errStorage, err)
	}
	r.engine, r.snapshot = w, snapshot
	r.rootCandidates = candidates
	r.profileAccess = turnProfileAccess(params)
	if wf != nil {
		r.profileAccess = wf.access
	}
	if wf == nil {
		r.rootInputMedia = started.Media
		r.rootMedia = t.state.rootMedia(selection)
	}
	accepted = true
	c.recordTurnDiagnostic(diagnostics.TurnStart, r, diagnostics.OK)
	c.startScheduled(r, t.state.view.Seq, at, budget, handle, executionInput, adapter, payload)
	handle = nil
	return localipc.StartTurnResult{TreeID: treeID, RunID: r.id}, nil
}

func (c *Core) readNativeRoot(w *workspace, ref string, info os.FileInfo, workspaceID string) (session.Session, error) {
	root, err := w.engine.GetSession(c.life, ref)
	if errors.Is(err, fs.ErrNotExist) {
		return session.Session{}, errNotFound
	}
	if err != nil {
		return session.Session{}, commandError(errStorage, err)
	}
	if root.ID != ref || root.ParentID != "" {
		return session.Session{}, errUnsupportedTree
	}
	if !workspaceMatches(root.Workspace, info, workspaceID) {
		return session.Session{}, errWorkspaceMismatch
	}
	return root, nil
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
	return c.claimTurn(t, fresh, path, info, id, nil)
}

func (c *Core) claimTurn(t *turnTree, fresh bool, path string, info os.FileInfo, id string, wf *workflowTurn) (*turn, error) {
	if current := t.lease.Load(); !fresh && current != nil {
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
		if t.state != nil {
			return nil, commandError(errStorage, errors.New("new session ID already belongs to a tree"))
		}
		t.state = emptyTree(t.id)
	} else {
		state, err := c.loadTree(t)
		if err != nil {
			return nil, err
		}
		if state.workspaceID != id || !workspaceMatches(state.workspace, info, id) {
			return nil, errWorkspaceMismatch
		}
		if t.lease.Load() != nil {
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
	r := &turn{id: session.NewID(), tree: t, workspace: path, workspaceID: id}
	t.lease.Store(r)
	return r, nil
}

func (c *Core) Status(params localipc.RunParams) (localipc.StatusResult, error) {
	state, err := c.lookupRun(params, false)
	return localipc.StatusResult{State: state}, err
}

func (c *Core) CancelRun(params localipc.RunParams) error {
	_, err := c.lookupRun(params, true)
	return err
}

func (c *Core) lookupRun(params localipc.RunParams, cancel bool) (string, error) {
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
