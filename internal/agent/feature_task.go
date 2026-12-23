package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func NativeCapabilities() driver.Capabilities {
	return driver.Capabilities{
		Modes: []driver.Mode{driver.Agent, driver.Plan}, Effects: driver.AllEffects,
		StrictPlan: true, PermissionRules: true, NativeResume: true, ContextRecall: true, TaskNotebook: true,
		ImageInput: true, ImageOutput: true, VideoInput: true,
		MaxImagesPerTurn: providerapi.MaxImagesPerTurn, MaxImageBytes: providerapi.MaxInputImageBytes,
		ContextUsage: true,
	}
}

type taskRequest = driver.TaskArguments

type hostedTaskPlan struct {
	parent context.Context
	work   driver.TaskWork
}

func (p *hostedTaskPlan) ready() bool {
	return p.work.Run != nil || p.work.Workflow != nil
}

type hostedTaskKey struct{}

func (e *Engine) registerTask(r *tools.Registry, s session.Session, options RunOptions, budget *runBudget) {
	if !e.Config.TaskEnabled() || options.WorkflowPlanet {
		return
	}
	if options.Tasks.Dispatch == nil {
		if !options.Tasks.WorkflowStar && options.Tasks.Parent == (driver.ParentRef{}) {
			e.registerDirectTask(r, s, options, budget)
		}
		return
	}
	lang := options.PromptLanguage
	description, schema := driver.HostToolTextFor(lang, "task", options.Tasks.WorkflowStar, options.Tasks.RetainedWorkflowTools)
	if options.Tasks.WorkflowStar {
		r.Register(tools.Tool{
			Name: "task", ReadOnly: true, RootOnly: true, WorkflowTask: true, Effects: driver.Task,
			Description: description, Schema: json.RawMessage(schema),
			Handler: func(ctx context.Context, _ tools.Env, raw json.RawMessage) (any, error) {
				plan, ok := ctx.Value(hostedTaskKey{}).(*hostedTaskPlan)
				if !ok {
					return nil, errors.New("hosted task requires a batch")
				}
				work, err := driver.ParseHostedTaskFor(raw, true, options.Tasks.RetainedWorkflowTools)
				if err != nil {
					return nil, driver.InvalidSelection
				}
				plan.work.Workflow = work.Workflow
				plan.work.Deadline, _ = ctx.Deadline()
				if work.Workflow.Action == "step" {
					plan.work.RunWorkflow = func(ctx context.Context, node driver.AdmittedNode, prompt string, create bool, turn driver.TurnOptions) (string, error) {
						req := taskRequest{Prompt: prompt}
						if !create {
							req.ID = node.TaskID
						}
						return e.runHostedTask(ctx, plan.parent, s.Workspace, node, req, nil, options, turn, budget)
					}
				}
				return tools.Result{}, nil
			},
		})
		return
	}
	if options.Tasks.ListModels != nil {
		description, schema := driver.HostToolText(lang, "list_models", false)
		r.Register(tools.Tool{
			Name: "list_models", ReadOnly: true, Effects: driver.Task,
			Description: description, Schema: json.RawMessage(schema),
			Handler: func(ctx context.Context, _ tools.Env, raw json.RawMessage) (any, error) {
				args, err := driver.ParseListModelsArguments(raw)
				if err != nil {
					return nil, err
				}
				page, err := options.Tasks.ListModels(ctx, args)
				return tools.Result{Text: page}, err
			},
		})
	}
	schema = options.Tasks.Directory.NativeTaskSchemaFor(lang)
	r.Register(tools.Tool{Name: "task", ReadOnly: true, Effects: driver.Task, Description: description, Schema: json.RawMessage(schema), Handler: func(ctx context.Context, env tools.Env, raw json.RawMessage) (any, error) {
		a, err := driver.ParseTaskArgumentsFor(lang, raw)
		if err != nil {
			return nil, err
		}
		if a.Worktree != nil && *a.Worktree && e.ephemeral {
			return nil, driver.WorktreeRequiresHost
		}
		plan, ok := ctx.Value(hostedTaskKey{}).(*hostedTaskPlan)
		if !ok {
			return nil, errors.New("hosted task requires a batch")
		}
		spec := a.Spec()
		var rules *driver.RuleBundle
		switch {
		case a.ProfileRef != nil:
			// Only the host can resolve a profile and check a resumed binding.
		case a.ID != "" && options.Tasks.Lookup != nil:
			if saved, owned := options.Tasks.Lookup(a.ID); owned && saved.Driver == "" {
				spec.Selection, err = e.selectTask(ctx, s, env, options.Tasks, a)
				if err != nil {
					return nil, err
				}
			}
		case a.ID == "" && a.Model == nil && a.Effort == nil && options.worktree == nil && (a.Worktree == nil || !*a.Worktree):
			// Only preflight inherited defaults. Explicit choices must pass
			// Core's catalog check before resolving a client or project rules.
			if selected, err := e.selectTask(ctx, s, env, driver.TaskHooks{}, a); err == nil {
				resolved, err := e.resolveRules(lang, s.Workspace, selected)
				if err != nil {
					return nil, err
				}
				rules = &resolved
			}
		}
		deadline, _ := ctx.Deadline()
		plan.work = driver.TaskWork{
			Spec: spec, Prompt: a.Prompt, Deadline: deadline,
			Run: func(ctx context.Context, node driver.AdmittedNode, turn driver.TurnOptions) (string, error) {
				return e.runHostedTask(ctx, plan.parent, s.Workspace, node, a, rules, options, turn, budget)
			},
		}
		return tools.Result{}, nil
	}})
}

// Direct Native runs have a fixed local target and no host admission. Keep
// this path separate so a rejected host request can never run locally.
func (e *Engine) registerDirectTask(r *tools.Registry, s session.Session, options RunOptions, budget *runBudget) {
	roles := []string{driver.RoleGeneral, driver.RoleExplore}
	if e.Config.WebEnabled() {
		roles = append(roles, driver.RoleWeb)
	}
	kinds, _ := json.Marshal(append(roles, e.taskRoles...))
	lang := options.PromptLanguage
	r.Register(tools.Tool{
		Name: "task", ReadOnly: true, RootOnly: true, Effects: driver.Task,
		Description: lang.Text("执行本地叶子任务。explore 始终只读，子任务继承 plan 限制。最多同时执行两个独立任务。续接自己的子任务时只传 task_id 和 prompt。",
			"Run a local leaf child. Explore is always read-only and children inherit plan restrictions. At most two independent tasks run together. Resume your own child with its task_id and prompt only."),
		Schema: tools.Schema(`{"prompt":{"type":"string","minLength":1},"kind":{"type":"string","enum":`+string(kinds)+`},
			"task_id":{"type":"string","minLength":1},"independent":{"type":"boolean"},
			"worktree":{"type":"boolean","enum":[false],"description":"`+lang.Text("只能使用共享工作区。", "Only a shared workspace is available.")+`"}}`, "prompt"),
		Handler: func(ctx context.Context, env tools.Env, raw json.RawMessage) (any, error) {
			a, err := driver.ParseTaskArgumentsFor(lang, raw)
			if err != nil {
				return nil, err
			}
			if a.Worktree != nil && *a.Worktree {
				return nil, driver.WorktreeRequiresHost
			}
			selection, err := e.selectTask(ctx, s, env, options.Tasks, a)
			if err != nil {
				return nil, err
			}
			rules, err := e.resolveRules(lang, s.Workspace, selection)
			if err != nil {
				return nil, err
			}
			if a.ID == "" {
				child, err := e.store.Create(ctx, session.Session{
					ParentID: s.ID, Kind: selection.Role, Workspace: s.Workspace, Mode: session.Mode(selection.Mode), Model: selection.Model,
				})
				if err != nil {
					return nil, err
				}
				selection.BackendRef = child.ID
			}
			id := selection.BackendRef
			childOptions := RunOptions{
				PromptLanguage: lang,
				Approve:        options.Approve,
				Selection:      &selection, Rules: &rules,
				Emit: func(event Event) { event.TaskID = id; options.emit(event) },
				taskStart: func() (driver.RuleReceipt, error) {
					options.emit(Event{Type: "task_start", TaskID: id, Text: selection.Role})
					return nil, nil
				},
				taskEnd: func(err error) {
					status := "completed"
					if err != nil {
						status = "failed"
					}
					options.emit(Event{Type: "task_end", TaskID: id, Text: status})
				},
			}
			if options.Ask != nil {
				childOptions.Ask = func(ctx context.Context, q Question) (string, error) { q.TaskID = id; return options.Ask(ctx, q) }
			}
			var text string
			runErr := runExpiry(ctx)
			if runErr == nil {
				text, runErr = e.run(ctx, id, a.Prompt, childOptions, budget)
			}
			return taskResult(lang, driver.TaskResult{
				Node: driver.AdmittedNode{ParentRef: driver.ParentRef{TaskID: id}},
				Text: text, Err: runContextError(ctx, runErr),
			}), nil
		},
	})
}

func taskResult(lang promptlang.Language, out driver.TaskResult) tools.Result {
	out = out.ForToolIn(lang)
	node, text, err := out.Node, out.Text, out.Err
	result := map[string]string{"result": text}
	out.AddToolError(result, "turn_unknown")
	digestInput, _ := json.Marshal(result)
	node.AddReceipt(result)
	result["result"] = tools.BoundTextFor(lang, text, driver.MaxTaskResultBytes)
	encoded, _ := json.Marshal(result)
	return tools.Result{Text: string(encoded), Failed: err != nil, Digest: sha256.Sum256(digestInput), Recall: out.Recall}
}

func (e *Engine) runHostedTask(ctx, parentCtx context.Context, workspace string, node driver.AdmittedNode, req taskRequest, rules *driver.RuleBundle, parentOptions RunOptions, turn driver.TurnOptions, budget *runBudget) (text string, err error) {
	ceiling := driver.Selection{Permission: parentOptions.permission, PermissionTier: parentOptions.PermissionTier, PermissionRules: e.permissionRules.Summary()}
	if err := node.Selection.CheckPermissionCeiling(ceiling); err != nil {
		return "", err
	}
	ctx, cancel := budget.taskContext(ctx, parentCtx, node.ParentRef, node.Budget)
	defer cancel()
	ctx, finish, err := e.beginRun(ctx)
	if err != nil {
		return "", err
	}
	defer finish()
	defer observeTaskCancellation(ctx, turn.Tasks)()
	defer func() { err = runContextError(ctx, err) }()
	if !turn.Candidate {
		budget.bindTaskHooks(turn.Tasks, false)
	}
	if node.Workspace == "" {
		node.Workspace = workspace
	}
	return e.runTaskSession(ctx, node, req.Prompt, req.ID == "", rules, parentOptions.Ask, turn, budget)
}

// RunHostedTask starts a Native budget segment under a non-Native parent.
// The private session is bound to the host's admitted parent and node IDs.
func (e *Engine) RunHostedTask(ctx context.Context, node driver.AdmittedNode, prompt string, create bool, turn driver.TurnOptions) (_ string, err error) {
	ctx, finish, err := e.beginRun(ctx)
	if err != nil {
		return "", err
	}
	defer finish()
	ctx, budget := newRunBudget(ctx, providerconfig.ChatConfig{MaxIterations: node.Budget.Steps, MaxDuration: node.Budget.Duration})
	defer func() { err = budget.finish(ctx, err) }()
	defer observeTaskCancellation(ctx, turn.Tasks)()
	if !turn.Candidate {
		budget.bindTaskHooks(turn.Tasks, true)
	}
	return e.runTaskSession(ctx, node, prompt, create, nil, nil, turn, budget)
}

func (e *Engine) runTaskSession(ctx context.Context, node driver.AdmittedNode, prompt string, create bool, rules *driver.RuleBundle, fallbackAsk func(context.Context, Question) (string, error), turn driver.TurnOptions, budget *runBudget) (_ string, err error) {
	if err := runExpiry(ctx); err != nil {
		return "", err
	}
	if turn.ResolveImport != nil {
		return "", driver.InvalidHandoff
	}
	if turn.Candidate && (!create || node.CreateMissingSession || turn.WorkflowPlanet || turn.Tasks.WorkflowStar) {
		return "", driver.InvalidSelection
	}
	if turn.Candidate && (node.Budget.Duration <= 0 || node.Budget.LimitedSteps && node.Budget.Steps <= 0) {
		return "", driver.TaskBudgetExceeded
	}
	selected := node.Selection
	if err := e.checkPermissionSelection(selected); err != nil {
		return "", err
	}
	workspace := node.Workspace
	var root *os.Root
	if node.WorktreeKey != "" {
		root, err = os.OpenRoot(workspace)
		if err != nil {
			return "", err
		}
		defer func() {
			if closeErr := root.Close(); closeErr != nil && turn.Candidate {
				err = errors.Join(err, closeErr)
			}
		}()
	}
	if turn.TaskRules != nil {
		rules = turn.TaskRules
	} else if rules == nil {
		resolved, err := e.resolveRules(turn.PromptLanguage, workspace, selected)
		if err != nil {
			return "", err
		}
		rules = &resolved
	}
	if node.CreateMissingSession {
		if _, err := e.store.Get(ctx, node.TaskID); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			create = true
		}
	}
	if node.PreviousCandidateModel != "" {
		// The tree switch is durable before the private shell is updated.
		// A resume can land on either side of that update.
		previous, err := e.store.Get(ctx, node.TaskID)
		if err != nil {
			return "", err
		}
		if turn.Candidate || previous.Model != selected.Model {
			if err := e.reuseCandidateTask(ctx, node, previous); err != nil {
				return "", err
			}
		}
		create = false
	}
	if create {
		if _, err := e.store.CreateChild(ctx, node.TaskID, session.Session{
			ParentID: node.ParentTaskID, Kind: selected.Role, Workspace: workspace, Mode: session.Mode(selected.Mode), Model: selected.Model,
		}); err != nil && !(node.CreateMissingSession && errors.Is(err, os.ErrExist)) {
			return "", err
		}
	}
	options := RunOptions{
		PromptLanguage: turn.PromptLanguage,
		Approve:        turn.Approve,
		ModelCall:      turn.ModelCall,
		NativeCall:     turn.NativeCall,
		Selection:      &selected, Rules: rules, Emit: turn.Emit, Tasks: turn.Tasks, taskParentID: node.ParentTaskID, ChildFinal: turn.ChildFinal,
		CompactModel: node.CompactModel, CheckCompact: turn.CheckCompact, Effort: node.Effort, Candidate: turn.Candidate,
		Attachments: turn.Attachments, Media: turn.Media, ReadMedia: turn.ReadMedia, WriteImage: turn.WriteImage, WorkflowPlanet: turn.WorkflowPlanet,
		taskWorkspace: workspace, worktree: root,
		taskStart: func() (driver.RuleReceipt, error) { return turn.TaskStarted(rules.Summary()) },
	}
	if turn.Ask != nil {
		options.Ask = func(ctx context.Context, q Question) (string, error) {
			return turn.Ask(ctx, driver.Question{Question: q.Question, Options: q.Options, Multiple: q.Multiple})
		}
	} else if fallbackAsk != nil {
		options.Ask = func(ctx context.Context, q Question) (string, error) {
			if q.TaskID == "" {
				q.TaskID = node.TaskID
			}
			return fallbackAsk(ctx, q)
		}
	}
	text, err := e.run(ctx, node.TaskID, prompt, options, budget)
	// A hosted planet may exhaust the shared Native iteration limit before
	// its own quota. Keep the original limit error and its billing semantics.
	if turn.WorkflowPlanet && errors.Is(err, errMaxIterations) && !errors.Is(err, driver.TaskBudgetExceeded) {
		err = errors.Join(driver.TaskBudgetExceeded, err)
	}
	return text, err
}

// The host serializes attempts under its tree lease. Only an empty session
// belonging to this child can follow a newly committed model selection.
func (e *Engine) reuseCandidateTask(ctx context.Context, node driver.AdmittedNode, previous session.Session) error {
	if previous.ParentID != node.ParentTaskID || previous.Workspace != node.Workspace ||
		previous.Kind != node.Selection.Role || previous.Model != node.PreviousCandidateModel || previous.SummaryThrough != 0 ||
		previous.Mode == session.Plan && node.Selection.Mode != driver.Plan {
		return driver.BindingMismatch
	}
	records, err := e.store.Records(ctx, node.TaskID, 0)
	if err != nil {
		return err
	}
	if len(records) != 0 {
		return driver.BindingMismatch
	}
	if previous.Model != node.Selection.Model {
		return e.store.Configure(ctx, node.TaskID, previous.Mode, node.Selection.Model)
	}
	return nil
}

func (e *Engine) selectTask(ctx context.Context, parent session.Session, env tools.Env, hooks driver.TaskHooks, req taskRequest) (driver.Selection, error) {
	if req.Kind != nil && !driver.ValidRole(*req.Kind) {
		return driver.Selection{}, driver.InvalidSelection
	}
	if req.Model != nil {
		if _, _, ok := driver.SplitModelRef(*req.Model); !ok {
			return driver.Selection{}, driver.InvalidSelection
		}
	}
	selection := driver.Selection{Driver: driver.NativeID, Role: driver.RoleGeneral, RequestedMode: driver.Mode(parent.Mode),
		PermissionTier: env.PermissionTier, PermissionRules: e.permissionRules.Summary()}
	features := providerconfig.EffectPermissions(e.Config, e.mcp)
	a := driver.Admission{Ancestor: features, Requested: features &^ driver.Task, Resume: req.ID != ""}
	if env.Permission != nil {
		a.Ancestor &= *env.Permission
	}
	if env.ReadOnly || parent.Mode == session.Plan {
		a.Ancestor &^= driver.MutatingEffects
	}
	ref := e.role(providerconfig.RoleSubagent, parent.Model)
	var saved driver.Selection
	if req.ID == "" {
		if req.Kind != nil {
			selection.Role = *req.Kind
		}
		if selection.Role == driver.RoleWeb {
			ref = e.role(providerconfig.RoleWeb, ref)
		}
		if req.Model != nil {
			ref = *req.Model
		}
	} else if hooks.Dispatch != nil {
		if hooks.Lookup == nil {
			return driver.Selection{}, driver.TaskParentMismatch
		}
		var ok bool
		saved, ok = hooks.Lookup(req.ID)
		if !ok {
			return driver.Selection{}, driver.TaskParentMismatch
		}
	}
	if saved.Driver != "" {
		selection.Role, selection.BackendRef, ref = saved.Role, req.ID, saved.Model
		a.Ceiling = &saved
	} else if req.ID != "" {
		child, err := e.store.Get(ctx, req.ID)
		if err != nil {
			return driver.Selection{}, err
		}
		if hooks.Dispatch != nil && (child.ParentID != parent.ID || child.Workspace != parent.Workspace) {
			return driver.Selection{}, driver.TaskParentMismatch
		}
		if child.ParentID != parent.ID {
			return driver.Selection{}, errors.New("task_id does not belong to this parent session")
		}
		if !driver.Mode(child.Mode).Valid() || !driver.ValidRole(child.Kind) {
			return driver.Selection{}, driver.InvalidSelection
		}
		selection.Role, selection.BackendRef, ref = child.Kind, child.ID, child.Model
		limit := driver.MutatingEffects
		if child.Mode == session.Plan || child.Kind == driver.RoleExplore {
			limit = 0
		}
		a.NodeLimit = &limit
	}
	if req.ID != "" && req.Kind != nil && *req.Kind != selection.Role {
		return driver.Selection{}, driver.BindingMismatch
	}
	if !driver.ValidRole(selection.Role) {
		return driver.Selection{}, driver.InvalidSelection
	}
	if !driver.BuiltinRole(selection.Role) && !slices.Contains(e.taskRoles, selection.Role) {
		return driver.Selection{}, driver.UnknownRole
	}
	if selection.Role == driver.RoleWeb && !e.Config.WebEnabled() {
		return driver.Selection{}, errors.New("web tasks are disabled")
	}
	selected, err := selection.Admit(NativeCapabilities(), a)
	if err != nil {
		return driver.Selection{}, err
	}
	b, err := e.resolve(ref)
	if err != nil {
		return driver.Selection{}, err
	}
	if req.ID != "" && req.Model != nil && *req.Model != b.config.SelectionRef {
		return driver.Selection{}, driver.BindingMismatch
	}
	selected.Provider, selected.Model = b.config.ProviderID, b.config.SelectionRef
	return selected, nil
}

func independentTask(call providerapi.ToolCall) bool {
	if call.Name != "task" {
		return false
	}
	var args struct {
		Independent bool `json:"independent"`
	}
	return json.Unmarshal([]byte(call.Arguments), &args) == nil && args.Independent
}

// Save completed calls in order while running. On cancellation, save ready
// results across gaps and wait for every dispatched task before returning.
func dispatchIndependentTasks(ctx context.Context, calls []providerapi.ToolCall, start int, run func(int), save func(int) bool) int {
	end := start
	for end < len(calls) && independentTask(calls[end]) {
		end++
	}
	if end == start {
		return start
	}

	var group sync.WaitGroup
	var done [2]<-chan int
	ready := make([]bool, end-start)
	nextStart, nextSave := start, start
	cancelSignal := ctx.Done()
	canStart := true
	for {
		for slot := range done {
			if !canStart || nextStart == end || runExpired(ctx) {
				break
			}
			if done[slot] != nil {
				continue
			}
			index := nextStart
			nextStart++
			completed := make(chan int, 1)
			done[slot] = completed
			group.Go(func() {
				run(index)
				completed <- index
			})
		}
		if done[0] == nil && done[1] == nil {
			break
		}

		select {
		case index := <-done[0]:
			done[0] = nil
			ready[index-start] = true
		case index := <-done[1]:
			done[1] = nil
			ready[index-start] = true
		case <-cancelSignal:
			cancelSignal = nil
		}
		for index := nextSave; index < nextStart; index++ {
			if !ready[index-start] {
				if !runExpired(ctx) {
					break
				}
				continue
			}
			ready[index-start] = false
			if index == nextSave {
				nextSave++
			}
			if !save(index) {
				canStart = false
			}
		}
	}
	group.Wait()
	return end
}
