package core

import (
	"context"
	"errors"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/native"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Bind slot-scoped authority only to the actual Native attempt. A switch to
// an external candidate cannot inherit a checkpoint, import or step meter.
func (c *Core) prepareRootHandle(call *scheduledCall, handle driver.Handle, opts *driver.TurnOptions, budget *driver.TaskBudget) (driver.Handle, error) {
	var resolve driver.ResolveImport
	if call.run.material != nil {
		resolve = c.importResolver(call, handle.Ref())
	}
	if call.adapter.kind == nativeDriver {
		h, ok := handle.(native.Handle)
		if !ok {
			return nil, driver.BindingMismatch
		}
		setup := native.RootOptions{CandidateBudget: budget, ResolveImport: resolve}
		if cp := call.run.checkpoint; cp != nil && cp.meta.Kind == session.CheckpointNative {
			setup.BeforeWrite = cp.beforeWrite
		}
		return h.WithRoot(setup), nil
	}
	if resolve != nil {
		product, err := resolve(call.ctx, nil, nil)
		if err != nil {
			return nil, err
		}
		opts.Handoff = &product
	}
	return handle, nil
}

func (c *Core) nativeTaskRules(child childDispatch, node AdmittedNode) (*driver.RuleBundle, error) {
	return native.TaskRules(child.call.run.promptLanguage, c.configDir, node, child.profileRef, child.initialPrompt, c.recordScan)
}

func (c *Core) runBoundChild(child childDispatch, node *AdmittedNode, work driver.TaskWork, opts driver.TurnOptions, finish *finishRecord) (_ string, handle driver.Handle, err error) {
	call := child.call
	selected, adapter := node.Selection, call.adapter
	official := adapter.kind == officialDriver
	ruleTarget := selected
	if child.planet != nil {
		ruleTarget.Role = call.run.workflowProfiles[child.profileRef].Role
	}
	rules, err := c.resolveProfileRules(call.run.promptLanguage, node.Workspace, ruleTarget, adapter.kind, child.profileRef, child.initialPrompt)
	if err != nil {
		return "", nil, err
	}
	spec := driver.TurnSpec{Workspace: node.Workspace, Selection: selected, Rules: rules, Effort: node.Effort,
		PromptLanguage:  opts.PromptLanguage,
		RequireApproval: call.binding.permissionMode == "approval",
		Child:           true, WorkflowPlanet: opts.WorkflowPlanet, Directory: opts.Tasks.Directory}
	t := call.run.tree
	t.mu.Lock()
	binding := t.state.nodes[node.TaskID]
	t.mu.Unlock()
	spec.HostTools = binding.binding.registeredTools(selected)
	var saved *rootBackend
	if !child.create {
		saved = &rootBackend{permission: binding.selection.Permission, usage: binding.usage, scope: binding.scope}
	}
	if !c.canExecute(call) {
		return "", nil, interactionCancellation(call)
	}
	backend, err := adapter.bind(call.binding, driverOpen{spec: spec, evidence: binding.binding, saved: saved})
	if err != nil {
		return "", nil, err
	}
	if saved == nil {
		handle, err = backend.Open(call.ctx, spec)
	} else {
		handle, err = backend.Resume(call.ctx, selected.BackendRef, spec)
	}
	var reclaim *proctree.CleanupError
	if handle != nil {
		defer func() {
			cleanup, stop := proctree.TeardownContext(call.ctx, time.Now().Add(closeGrace))
			defer stop()
			if closeErr := c.closeDriverHandle(cleanup, handle, adapter.id, finish, reclaim); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}()
	}
	if err != nil {
		reclaim = c.driverStartCleanup(handle, adapter.id, err)
		if reclaim != nil {
			c.recordShutdownError(reclaim)
		}
		return "", handle, err
	}
	boundRef := selected.BackendRef
	selected.BackendRef = handle.Ref()
	if !adapter.validRef(selected.BackendRef) || boundRef != "" && selected.BackendRef != boundRef {
		return "", handle, driver.BindingMismatch
	}
	if official {
		t.mu.Lock()
		if t.state.backendRefUsed(node.TaskID, selected, call.binding.scope) {
			t.mu.Unlock()
			return "", handle, driver.BindingMismatch
		}
		opts.RulesApplied, err = c.commitChildStart(call, selected, rules.Summary())
		t.mu.Unlock()
		if err != nil {
			return "", handle, err
		}
		node.Selection = selected
	}
	if !c.canExecute(call) {
		return "", handle, interactionCancellation(call)
	}
	reply, err := handle.RunTurn(call.ctx, work.Prompt, opts)
	return reply, handle, err
}

// Without a handle, startup is the only source of reclamation evidence.
// Otherwise let Close report once, retaining this evidence as a fallback.
func (c *Core) driverStartCleanup(handle driver.Handle, id string, err error) *proctree.CleanupError {
	var cleanup *proctree.CleanupError
	if errors.As(err, &cleanup) && handle == nil {
		c.recordReclaim(id, cleanup.Result.Scope, true)
	}
	return cleanup
}

func (c *Core) closeHandle(ctx context.Context, handle driver.Handle, id string, finish *finishRecord) error {
	return c.closeDriverHandle(ctx, handle, id, finish, nil)
}

func (c *Core) closeDriverHandle(ctx context.Context, handle driver.Handle, id string, finish *finishRecord, startup *proctree.CleanupError) error {
	err := handle.Close(ctx)
	var cleanup *proctree.CleanupError
	errors.As(err, &cleanup)
	var scope string
	recorded := false
	if reporter, ok := handle.(driver.ReclaimReporter); ok {
		scope = reporter.ReclaimScope()
		rule := c.history[id]
		if finish != nil && rule.recordsReclaim() {
			finish.ReclaimScope = scope
			if cleanup != nil {
				finish.ReclaimError = boundedTurnError(cleanup)
			} else if !rule.official || scope != proctree.Tree {
				finish.ReclaimError = boundedTurnError(err)
			}
			recorded = true
		}
	}
	// Close may return an unrelated stream error even with a confirmed tree.
	switch {
	case scope != "":
		c.recordReclaim(id, scope, cleanup != nil)
	case cleanup != nil:
		c.recordReclaim(id, cleanup.Result.Scope, true)
	case startup != nil:
		c.recordReclaim(id, startup.Result.Scope, true)
	}
	if finish != nil && !recorded && err != nil {
		// A generic v2 binding has no reclamation fields. Preserve its
		// cleanup failure for the host without forging an official record.
		c.mu.Lock()
		c.shutdownErr = errors.Join(c.shutdownErr, err)
		c.mu.Unlock()
		return err
	}
	c.recordShutdownError(err)
	return err
}

func collectInterruptedUsage(handle driver.Handle, adapter driverAdapter, finish *finishRecord) {
	if finish.BackendInterrupted && adapter.interruptedUsage {
		if reporter, ok := handle.(driver.InterruptedUsageReporter); ok {
			finish.Usage = reporter.InterruptedUsage()
		}
	}
}

// Official roots borrow one Native engine lazily. Keep it until the root
// has sealed and waited for all descendants, including their cleanup.
func (c *Core) nativeWorkspace(r *turn) (*workspace, error) {
	r.engineMu.Lock()
	defer r.engineMu.Unlock()
	if r.engine != nil {
		return r.engine, nil
	}
	path, info, id, err := resolveWorkspace(r.workspace)
	if err != nil || id != r.workspaceID {
		return nil, workspaceChanged(r.workspace)
	}
	r.engine, err = c.workspace(path, info, id, r.snapshot)
	return r.engine, err
}

func (c *Core) runNativeChild(child childDispatch, node AdmittedNode, work driver.TaskWork, opts driver.TurnOptions) (string, error) {
	call := child.call
	w, err := c.nativeWorkspace(call.run)
	if err != nil {
		return "", err
	}
	if err := c.narrowChildDuration(call, &node); err != nil {
		return "", err
	}
	if child.planet != nil && call.parent.adapter.kind == nativeDriver {
		return work.RunWorkflow(call.ctx, node, work.Prompt, child.create, opts)
	}
	return w.engine.RunHostedTask(call.ctx, node, work.Prompt, child.create, opts)
}

func (c *Core) narrowChildDuration(call *scheduledCall, node *AdmittedNode) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	at := time.Now()
	if !call.held || !c.allowedAtLocked(call, at) {
		return interactionCancellation(call)
	}
	node.Budget.Duration = min(node.Budget.Duration, call.remainingDuration(at))
	return nil
}
