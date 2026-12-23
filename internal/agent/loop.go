package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errMessageRequired = errors.New("message is required")

func (e *Engine) Run(ctx context.Context, id, input string, options RunOptions) (_ string, err error) {
	emit := options.Emit
	var emitMu sync.Mutex
	if emit != nil {
		options.Emit = func(event Event) { emitMu.Lock(); defer emitMu.Unlock(); emit(event) }
	}
	if len(options.Attachments) == 0 && options.Media == nil && strings.TrimSpace(input) == "" {
		return "", errMessageRequired
	}
	ctx, finish, err := e.beginRun(ctx)
	if err != nil {
		return "", err
	}
	defer finish()
	config := e.Config
	if remaining := options.CandidateRootBudget; options.Candidate && remaining != nil {
		if remaining.Duration <= 0 || remaining.LimitedSteps && remaining.Steps <= 0 {
			return "", driver.TaskBudgetExceeded
		}
		if remaining.LimitedSteps && (config.MaxIterations == 0 || remaining.Steps < config.MaxIterations) {
			config.MaxIterations = remaining.Steps
		}
		config.MaxDuration = min(cmp.Or(config.MaxDuration, providerconfig.DefaultMaxDuration), remaining.Duration)
	}
	ctx, budget := newRunBudget(ctx, config)
	defer func() { err = budget.finish(ctx, err) }()
	defer observeTaskCancellation(ctx, options.Tasks)()
	if !options.Candidate {
		budget.bindTaskHooks(options.Tasks, true)
	}
	text, err := e.run(ctx, id, input, options, budget)
	if options.Tasks.Cancel != nil {
		budget.expire()
		if cause := context.Cause(ctx); cause != nil {
			options.Tasks.Cancel(driver.Cancellation{At: cancellationTime(ctx), Cause: cause})
		}
	}
	return text, err
}

func (e *Engine) run(ctx context.Context, id, input string, options RunOptions, budget *runBudget) (_ string, err error) {
	refs := options.Attachments
	if len(refs) == 0 && options.Media != nil {
		refs = []providerapi.MediaRef{*options.Media}
	}
	if options.WorkflowPlanet && len(refs) > 1 {
		return "", driver.ModalityUnsupported
	}
	firstHandoff := options.Handoff != nil || options.ResolveImport != nil
	if firstHandoff && (len(refs) != 0 || !driver.ValidHandoffInput(input)) {
		return "", driver.InvalidHandoff
	}
	if options.ResolveImport != nil && (options.Handoff != nil || options.ResumeHandoff != nil || options.Candidate ||
		options.Steered || options.WriteImage != nil || options.taskParentID != "" || options.Tasks.Parent.TaskID != options.Tasks.Parent.TreeID ||
		options.Selection == nil || options.Selection.Driver != driver.NativeID || options.Selection.BackendRef != id) {
		return "", driver.InvalidHandoff
	}
	token, release, err := e.acquireSession(ctx, id)
	if err != nil {
		if options.ResumeHandoff != nil && ctx.Err() == nil {
			return "", driver.HandoffResumeUnverified
		}
		if options.taskParentID != "" && errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("private task session %s is missing: %w", id, err)
		}
		return "", err
	}
	var startedTask bool
	defer func() {
		if releaseErr := release(); releaseErr != nil {
			err = errors.Join(err, releaseErr)
		}
		if startedTask && options.taskEnd != nil {
			options.taskEnd(runContextError(ctx, err))
		}
	}()
	s, err := e.store.Get(ctx, id)
	if err != nil {
		if options.ResumeHandoff != nil && ctx.Err() == nil {
			return "", driver.HandoffResumeUnverified
		}
		return "", err
	}
	if want := options.ResumeHandoff; want != nil {
		if options.Handoff == nil || options.taskParentID != "" || options.Selection == nil || options.Selection.BackendRef != id {
			return "", driver.InvalidHandoff
		}
		point, err := e.rootProgress(ctx, id, token, s)
		if err != nil || point != *want {
			return "", driver.HandoffResumeUnverified
		}
	}
	if options.taskParentID != "" {
		if s.ParentID != options.taskParentID || s.Workspace != options.taskWorkspace {
			return "", driver.TaskParentMismatch
		}
		selected := options.Selection
		if s.Kind != selected.Role || (s.Mode == session.Plan && selected.Mode != driver.Plan) {
			return "", driver.BindingMismatch
		}
		if s.Model != selected.Model {
			b, err := e.resolve(s.Model)
			if err != nil || b.config.SelectionRef != selected.Model {
				return "", driver.BindingMismatch
			}
		}
	}
	permission := providerconfig.EffectPermissions(e.Config, e.mcp)
	if selected := options.Selection; selected != nil {
		if err := e.checkPermissionSelection(*selected); err != nil {
			return "", err
		}
		options.PermissionTier = selected.EffectiveTier()
		// The tree event is the binding. Apply it only to this leased run.
		s.Mode, s.Model, s.Kind = session.Mode(selected.Mode), selected.Model, selected.Role
		permission &= selected.Permission
	} else if depth, _ := e.Config.TaskLimits(); depth == 0 {
		permission &^= driver.Task
	}
	if options.PermissionTier == "" {
		options.PermissionTier = driver.TierFull
	}
	if !options.PermissionTier.Valid() {
		return "", driver.InvalidSelection
	}
	if s.Kind == driver.RoleExplore || options.PermissionTier == driver.TierPlan {
		s.Mode = session.Plan
	}
	if s.Mode == session.Plan {
		options.PermissionTier = driver.TierPlan
		permission &^= driver.MutatingEffects
	}
	if options.worktree != nil {
		permission &^= driver.WorktreeForbiddenEffects
	}
	if s.ParentID != "" && (options.Tasks.Dispatch == nil || options.taskParentID == "") {
		permission &^= driver.Task
	}
	options.permission = permission
	// runHostedTask checks an admitted planet against the original ceiling.
	// Only the supervisor's own registry and prompt use the narrower mask.
	if options.Tasks.WorkflowStar && !options.Tasks.RetainedWorkflowTools {
		permission &^= driver.MutatingEffects
	}
	b, err := e.resolve(s.Model)
	if err != nil {
		return "", err
	}
	if options.Effort != nil && *options.Effort != "" {
		if !driver.SelectionValue(*options.Effort) ||
			b.config.Protocol != providerconfig.ProtocolOpenAIChat && b.config.Protocol != providerconfig.ProtocolOpenAIResponses {
			return "", driver.InvalidSelection
		}
	}
	if options.Candidate && (options.Handoff != nil || options.Inbox != nil || options.Steering != nil || options.Steered || options.WorkflowPlanet ||
		options.Tasks.WorkflowStar || s.SummaryThrough != 0) {
		return "", driver.InvalidSelection
	}
	lang := options.PromptLanguage
	rules := options.Rules
	if rules == nil {
		role := s.Kind
		if role == "" {
			role = driver.RoleGeneral
		}
		resolved, err := e.resolveRules(lang, s.Workspace, driver.Selection{
			Driver: driver.NativeID, Provider: b.config.ProviderID, Model: b.config.SelectionRef, Role: role,
		})
		if err != nil {
			return "", err
		}
		rules = &resolved
	}
	confirmRules := options.RulesApplied
	if options.taskStart != nil {
		if err := runExpiry(ctx); err != nil {
			return "", err
		}
		confirmRules, err = options.taskStart()
		if err != nil {
			return "", err
		}
		startedTask = true
	}
	catalog, diagnostics := e.skills(s.Workspace, options.worktree)
	reportSkills := func() {
		for range diagnostics {
			options.emit(Event{Type: "info", Text: "Skill skipped"})
		}
	}
	if !options.Candidate {
		reportSkills()
	}
	if !options.Steered {
		input, err = e.expandInput(lang, input, catalog)
		if err != nil {
			return "", err
		}
	}
	if input == "" && len(refs) == 0 {
		return "", errMessageRequired
	}
	if firstHandoff {
		if s.ParentID != "" || options.HandoffApplied == nil || options.Handoff != nil && options.Handoff.Bytes() == 0 ||
			options.Inbox != nil || options.WorkflowPlanet || options.Tasks.WorkflowStar || rules.Text != "" && confirmRules == nil ||
			options.ResolveImport != nil && rules.HasProfile() {
			return "", driver.InvalidHandoff
		}
	}
	user := providerapi.Message{Role: providerapi.RoleUser, Content: input}
	if len(refs) != 0 {
		user, err = providerapi.NewMediaMessage(providerapi.RoleUser, input, refs...)
		if err != nil {
			return "", err
		}
	}
	if !options.Candidate && !firstHandoff {
		if err := e.recoverToolResultsFor(ctx, s, token, options.PromptLanguage); err != nil {
			return "", err
		}
	}
	if options.Notebook != nil || options.NotebookContext != nil {
		if !options.notebookEnabled(s) {
			return "", driver.PermissionUnsupported
		}
		if !e.permissionRules.AllowsNotebookContext() {
			options.NotebookContext = nil
		}
	}
	// For a Core admission the host owns the pinned input and terminal
	// publication. Never replay these private packets on the next attempt.
	privatePlanet := options.privatePlanet()
	if options.Notebook != nil || options.Tasks.WorkflowStar || privatePlanet {
		options.notebookView = make(notebookView)
	}
	registry := e.registry(s, options, catalog, budget)
	var inputID int64
	var acceptInput func() error
	if options.Candidate {
		// Keep the first input out of private replay until the provider
		// produces a stream event. A rejected attempt leaves no message.
		if err := user.Validate(); err != nil {
			return "", err
		}
		acceptInput = func() error {
			// A rejected attempt must not leave a stopped meter or clock
			// installed on the host's still-active admission.
			quota, shared := ctx.Value(taskBudgetKey{}).(*taskQuota)
			budget.bindTaskHooks(options.Tasks, !shared || quota.budget != budget)
			if err := e.saveResult(ctx, id, token, user, providerapi.Usage{}); err != nil {
				return err
			}
			reportSkills()
			return nil
		}
	} else if !firstHandoff {
		stored := user
		if privatePlanet {
			stored = providerapi.Message{Role: providerapi.RoleUser, Content: `{"private":true}`}
		}
		inputID, err = e.store.AppendWithLease(ctx, id, token, stored, providerapi.Usage{})
		if err != nil {
			return "", err
		}
		if privatePlanet {
			options.notebookView[inputID] = user
		}
	}
	pendingInput := inputID != 0 && options.notebookView != nil && !privatePlanet
	env := tools.Env{
		Workspace: s.Workspace, SessionID: id, Ephemeral: e.ephemeral, ReadOnly: s.Mode == session.Plan, Child: s.ParentID != "",
		Permission: &permission, Worktree: options.worktree, ObserveReclaim: e.observeReclaim,
		PermissionTier: options.PermissionTier, PermissionRules: e.permissionRules, Approve: options.Approve,
		MCPAllowed: func(server, tool string) bool { return e.mcp.Servers[server].AllowsTool(tool) },
	}
	defs := registry.Definitions(env)
	if options.WriteImage != nil {
		defs = nil // The provider forces image generation as the only tool.
	}
	toolTokens := contextpack.EstimateTools(defs)
	inputWindow := contextpack.UsableWindow(b.config.ContextWindow, b.config.MaxTokens, 0)
	system := systemMessages(lang, s, catalog, skillCatalogBudget(inputWindow, toolTokens), rules, permission)
	system[1].Content += invocationPrompt(s, options, permission, defs)
	if options.worktree != nil {
		system[1].Content += lang.Text("\n本任务使用独立工作树。请使用相对于工作区的文件路径。Shell 和 MCP 不可用。",
			"\nThis task uses an isolated worktree. Use workspace-relative file paths. Shell and MCP are unavailable.")
	}
	key := calibrationKey{b.config.ProviderID, b.config.ModelID, requestMain}
	if env.Child {
		key.kind = requestChild
	}
	var records []session.Record
	var pages map[string]*driver.NotebookResult
	after := s.SummaryThrough
	last := ""
	complete := func() error {
		if err := runExpiry(ctx); err != nil {
			return err
		}
		if options.CommitProgress != nil {
			current, err := e.store.Get(ctx, id)
			if err != nil {
				return err
			}
			point, err := e.rootProgress(ctx, id, token, current)
			if err != nil {
				return err
			}
			return options.CommitProgress(point)
		}
		if options.ChildFinal != nil && options.taskParentID != "" && !options.WorkflowPlanet && last != "" {
			options.ChildFinal(last)
		}
		return nil
	}
	overflowAttempted, retryingOverflow := false, false
	repeats := repeatWindow{limit: e.Config.RepeatLimit}
	if repeats.limit <= 0 {
		repeats.limit = providerconfig.DefaultRepeatLimit
	}
	needsSteering := false
	for {
		if err = runExpiry(ctx); err != nil {
			return last, err
		}
		for {
			select {
			case <-ctx.Done():
				return last, ctx.Err()
			case text, ok := <-options.Inbox:
				if !ok {
					options.Inbox = nil
					continue
				}
				text, err = e.expandInput(lang, text, catalog)
				if err != nil {
					return last, err
				}
				if text == "" {
					continue
				}
				if _, err = e.store.AppendWithLease(ctx, id, token, providerapi.Message{Role: providerapi.RoleUser, Content: text}, providerapi.Usage{}); err != nil {
					return last, err
				}
				needsSteering = false
				repeats.batches = repeats.batches[:0]
				options.emit(Event{Type: "steer", Text: text})
			default:
				goto collected
			}
		}
	collected:
		// Core steering has its own receipt. Never expand a command here or
		// duplicate its private input on the driver event stream.
		for !firstHandoff && options.Steering != nil {
			if err = runExpiry(ctx); err != nil {
				return last, err
			}
			steer, claimErr := options.Steering.Claim()
			if claimErr != nil {
				return last, claimErr
			}
			if steer == nil {
				break
			}
			_, err = e.store.AppendWithLease(ctx, id, token, providerapi.Message{Role: providerapi.RoleUser, Content: steer.Text}, providerapi.Usage{})
			if err != nil {
				return last, errors.Join(err, steer.Settle(driver.SteerUnknown))
			}
			if err = steer.Settle(driver.SteerApplied); err != nil {
				return last, err
			}
			needsSteering = false
			repeats.batches = repeats.batches[:0]
		}
		if needsSteering {
			return last, complete()
		}
		if repeats.repeated(1) || repeats.repeated(2) {
			return last, fmt.Errorf("turn stopped after repeated tool batches (repeat_limit=%d); send another message to continue", repeats.limit)
		}
		next, err := e.store.Records(ctx, id, after)
		if err != nil {
			return last, err
		}
		if (acceptInput != nil || firstHandoff && options.ResumeHandoff == nil) && (len(next) != 0 || s.SummaryThrough != 0) {
			return last, driver.BindingMismatch
		}
		if len(next) > 0 {
			after = next[len(next)-1].ID
			records = append(records, replayRecords(next, options.WorkflowPlanet || options.SkipHistoryMedia, inputID)...)
		}
		for len(records) > 0 && records[0].ID <= s.SummaryThrough {
			records = records[1:]
		}
		// Native compaction can return only an opaque replay. A text
		// summary keeps the last message, which may already be a steer.
		if pendingInput && user.Blocks == nil && (b.config.NativeCompaction || after > inputID) {
			options.notebookView[inputID] = user
		}
		messages, historyStart := appendHistoryFor(lang, system, s, records, b.config, options.notebookView)
		if acceptInput != nil {
			messages = append(messages, user)
		}
		window := e.messageBudget(inputWindow, key, toolTokens)
		if !firstHandoff && window.Known && window.Tokens == 0 {
			return last, errors.New("output limit and tool definitions leave no input budget in the model context window")
		}
		// Compute floor(3*B/4) without overflowing a large window.
		threshold := window.Tokens/4*3 + window.Tokens%4*3/4
		if acceptInput == nil && !firstHandoff && window.Known && !retryingOverflow && e.Config.CompactionEnabled() && contextpack.EstimateMessages(messages) > threshold {
			changed, compactErr := e.compactWithTail(ctx, &s, token, records, b, window.Tokens/3, "", options, budget)
			if runExpired(ctx) {
				return last, compactErr
			}
			if options.Candidate && compactErr != nil || errors.Is(compactErr, session.ErrBusy) || isRunLimit(compactErr) {
				return last, compactErr
			} else if compactErr != nil {
				options.emit(Event{Type: "info", Text: "Compaction failed"})
			} else if changed {
				for len(records) > 0 && records[0].ID <= s.SummaryThrough {
					records = records[1:]
				}
				messages, historyStart = appendHistoryFor(lang, system, s, records, b.config, options.notebookView)
				options.emit(Event{Type: "info", Text: "Context compacted"})
			}
		}
		retryingOverflow = false
		var packed contextpack.PackResult
		if firstHandoff {
			// Pair tool results, but preserve the entire verified history and
			// pending input. Pack would trim even a large in-budget answer.
			packed.Messages = contextpack.RepairToolMessagesFor(options.PromptLanguage, messages)
			packed.EstimateTokens = contextpack.EstimateMessages(packed.Messages)
			if options.ResolveImport != nil {
				fits := func(h driver.Handoff) bool {
					trial := providerapi.Message{Role: providerapi.RoleUser, Content: h.UserMessage(input)}
					return h.Bytes() != 0 && (!window.Known || packed.EstimateTokens+contextpack.EstimateMessage(trial) <= window.Tokens)
				}
				product, err := options.ResolveImport(ctx, fits, budget.claimImport)
				if err != nil {
					return last, err
				}
				if err := runExpiry(ctx); err != nil {
					return last, err
				}
				if product.Bytes() == 0 {
					return last, driver.InvalidHandoff
				}
				options.Handoff, options.ResolveImport = &product, nil
			}
			user.Content = options.Handoff.UserMessage(input)
			packed.Messages = append(packed.Messages, user)
			packed.EstimateTokens += contextpack.EstimateMessage(user)
			if window.Known && packed.EstimateTokens > window.Tokens {
				return last, driver.HandoffContextOverflow
			}
		} else {
			packed = contextpack.Pack(messages, contextpack.PackOptions{PromptLanguage: options.PromptLanguage, Budget: window, HistoryStart: historyStart})
			if packed.OverBudget || pendingInput && options.notebookView.droppedInput(records, packed.DroppedTurns) {
				return last, errors.New("current turn exceeds the model context window; use a model with a larger window")
			}
			if options.NotebookContext != nil {
				packCtx := driver.WithNotebookInputs(ctx, packed.Messages, s.SummaryThrough == 0 && packed.DroppedTurns == 0)
				if err := options.restoreNotebook(packCtx, &packed, window); err != nil {
					return last, err
				}
			}
		}
		if err := budget.claim(ctx); err != nil {
			return last, err
		}
		request := providerapi.CompletionRequest{
			Model: b.config.ModelID, Messages: packed.Messages, Tools: defs, MaxOutputTokens: b.config.MaxTokens,
			ReadMedia: options.ReadMedia, SingleAttempt: options.Candidate || firstHandoff,
		}
		if options.Effort != nil {
			request.ReasoningEffort, request.ReasoningEffortSet = *options.Effort, true
		}
		output := imageOutput{write: options.WriteImage}
		if options.WriteImage != nil {
			request.WriteImage = output.receive
		}
		if confirmRules != nil && rules.Text != "" {
			if err := runExpiry(ctx); err != nil {
				return last, err
			}
			if err := confirmRules(rules.SHA256()); err != nil {
				return last, err
			}
			confirmRules = nil
		}
		if firstHandoff {
			if err := runExpiry(ctx); err != nil {
				return last, err
			}
			if _, err := e.store.AppendWithLease(ctx, id, token, user, providerapi.Usage{}); err != nil {
				return last, err
			}
			if err := options.HandoffApplied(options.Handoff.SHA256()); err != nil {
				return last, err
			}
		}
		response, partial, streamErr := e.stream(ctx, b, request, options, acceptInput, pages, budget)
		acceptInput = nil
		if streamErr != nil {
			if !firstHandoff && response.Usage == (providerapi.Usage{}) && partial.Content == "" && partial.Thinking == "" && !overflowAttempted &&
				e.Config.CompactionEnabled() && providerapi.IsContextOverflow(streamErr) && !runExpired(ctx) && canRetryRequest(request) {
				overflowAttempted = true
				tailBudget := compactionTailBudget(window, records)
				changed, ce := e.compactWithTail(ctx, &s, token, records, b, tailBudget, "", options, budget)
				if runExpired(ctx) {
					return last, errors.Join(streamErr, ce)
				}
				if errors.Is(ce, session.ErrBusy) || isRunLimit(ce) {
					return last, ce
				}
				if ce != nil {
					return partial.Content, errors.Join(streamErr, ce)
				}
				if changed {
					retryingOverflow = true
					continue
				}
			}
			if partial.Content != "" || partial.Thinking != "" {
				message := providerapi.Message{Role: providerapi.RoleAssistant, Content: partial.Content, Thinking: partial.Thinking}
				if privatePlanet {
					message = providerapi.Message{Role: providerapi.RoleAssistant, Content: `{"private":true}`}
				}
				if err := e.saveResult(ctx, id, token, message, partial.Usage); err != nil {
					streamErr = errors.Join(streamErr, fmt.Errorf("save partial response: %w", err))
				}
			}
			return partial.Content, streamErr
		}
		if pendingInput {
			delete(options.notebookView, inputID)
			pendingInput = false
		}
		firstHandoff = false
		assistant := providerapi.Message{Role: providerapi.RoleAssistant, Content: response.Content, Thinking: response.Thinking}
		var terminalErr error
		switch response.Outcome {
		case providerapi.CompletionComplete:
			seen := map[string]bool{}
			for _, call := range response.ToolCalls {
				id := strings.TrimSpace(call.ID)
				if seen[id] {
					terminalErr = errors.New("provider returned duplicate tool call IDs")
					break
				}
				seen[id] = true
			}
		case providerapi.CompletionTruncated:
			if options.WorkflowPlanet {
				cut := &driver.PlanetTruncation{MaxOutputTokens: request.MaxOutputTokens}
				u := response.Usage
				if u.Has(providerapi.UsageOutput) && u.OutputTokens >= 0 {
					cut.OutputTokens = new(u.OutputTokens)
				}
				if u.Has(providerapi.UsageReasoning) && u.ReasoningTokens >= 0 {
					cut.ReasoningTokens = new(u.ReasoningTokens)
				}
				terminalErr = cut
			} else {
				terminalErr = fmt.Errorf("model reached its output limit (finish reason %q). Increase maxTokens or send a message to continue", response.FinishReason)
			}
		default:
			if response.FinishReason == "" {
				terminalErr = errors.New("model response did not report a finish reason")
			} else {
				terminalErr = fmt.Errorf("model did not complete normally (finish reason %q)", response.FinishReason)
			}
		}
		if terminalErr == nil && request.WriteImage != nil {
			assistant, terminalErr = output.message(ctx, response)
		} else if terminalErr == nil {
			assistant.ToolCalls, assistant.Replay = response.ToolCalls, response.Replay
			for i, call := range assistant.ToolCalls {
				if call.Name == "generate_image" {
					// Never retain an unsolicited media reference, path or other
					// rejected field in either copy of an assistant call.
					if _, err := driver.ParseImageArguments([]byte(call.Arguments)); err != nil {
						assistant.ToolCalls[i].Arguments = "{}"
						assistant.Replay = nil
					}
				}
			}
		}
		if terminalErr == nil {
			e.recordPromptUsage(key, packed.EstimateTokens+toolTokens, response.Usage)
		}
		if terminalErr == nil || assistant.Content != "" || assistant.Thinking != "" || response.Usage != (providerapi.Usage{}) {
			stored, private := options.notebookArchive(assistant)
			seq, saveErr := e.saveResultID(ctx, id, token, stored, response.Usage)
			if saveErr != nil {
				if terminalErr != nil {
					return response.Content, errors.Join(terminalErr, saveErr)
				}
				return last, saveErr
			}
			if private && options.notebookView != nil {
				options.notebookView[seq] = assistant
			}
			options.emit(Event{Type: "assistant_end"})
		}
		last = response.Content
		if terminalErr != nil {
			return last, terminalErr
		}
		if request.WriteImage != nil {
			// A queued steering message must not trigger a second generation.
			return last, complete()
		}
		// A committed terminal response still needs its undispatched results
		// when the deadline passed during the append.
		expiry := runExpiry(ctx)
		if options.Tasks.WorkflowStar && window.Known {
			room := window.Tokens - packed.EstimateTokens - contextpack.EstimateMessage(assistant)
			for _, call := range assistant.ToolCalls {
				room -= contextpack.PerMessageOverhead + contextpack.EstimateText(call.ID)
			}
			options.workflowResultTokens = &room
		}
		results, err := e.executeTools(ctx, id, token, registry, env, assistant.ToolCalls, options)
		if err != nil {
			return last, err
		}
		pages = notebookPages(assistant.ToolCalls, results)
		if expiry != nil {
			return last, expiry
		}
		if err := runExpiry(ctx); err != nil {
			return last, err
		}
		needsSteering = len(assistant.ToolCalls) == 0
		if !needsSteering && !readOnlyBatch(assistant.ToolCalls, results) {
			repeats.add(toolBatchSignature(assistant.ToolCalls, results))
		}
	}
}
