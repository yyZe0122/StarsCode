package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Both transport retries and overflow retries would repeat a paid generation
// or resend video, including video supplied by a previous user turn.
func canRetryRequest(request providerapi.CompletionRequest) bool {
	return !request.SingleAttempt && replayableMedia(request)
}

func replayableMedia(request providerapi.CompletionRequest) bool {
	if request.WriteImage != nil {
		return false
	}
	for _, message := range request.Messages {
		if ref, ok := message.MediaRef(); ok && ref.IsVideo() {
			return false
		}
	}
	return true
}

func (b binding) metered(ctx context.Context, opts RunOptions, purpose string) (context.Context, func()) {
	var settle func(providerapi.Usage) error
	ctx = providers.WithModelDispatch(ctx, func() error {
		inclusive := b.config.Protocol != providerconfig.ProtocolAnthropicMessages
		if opts.NativeCall == nil {
			return opts.ModelCall.Start(b.config.SelectionRef, b.config.ModelID, purpose, inclusive)
		}
		var err error
		settle, err = opts.NativeCall(b.config.SelectionRef, b.config.ModelID, purpose, inclusive)
		return err
	})
	return ctx, func() {
		if settle != nil {
			// The normal event may have lost a race with cancellation.
			// Core only accepts the receipt if its exact call is still open.
			_ = settle(providers.ReportedUsage(ctx))
		}
	}
}

func (e *Engine) stream(ctx context.Context, b binding, request providerapi.CompletionRequest, options RunOptions, acceptInput func() error, pages map[string]*driver.NotebookResult, budget *runBudget) (providerapi.CompletionResponse, providerapi.CompletionResponse, error) {
	ctx = providers.WithStreamRetries(ctx)
	for attempt := 0; ; attempt++ {
		if err := runExpiry(ctx); err != nil {
			return providerapi.CompletionResponse{}, providerapi.CompletionResponse{}, err
		}
		var acc providerapi.StreamAccumulator
		emitted := false
		purpose := ""
		if request.WriteImage != nil && !options.WorkflowPlanet {
			purpose = "drawing"
		}
		requestCtx, settle := b.metered(ctx, options, purpose)
		err := b.provider.Stream(requestCtx, request, func(event providerapi.StreamEvent) error {
			if acceptInput != nil {
				// Consume the first-request gate before publishing any event,
				// including a tool call or a completion with zero usage.
				commit := acceptInput
				acceptInput = nil
				if err := commit(); err != nil {
					return err
				}
			}
			if err := acc.Add(event); err != nil {
				return err
			}
			emitted = true
			// A page receipt is never an uncommitted first candidate input.
			if len(pages) != 0 {
				if err := runExpiry(ctx); err != nil {
					return err
				}
				if err := notebookReceipt(request.Messages, pages); err != nil {
					return err
				}
				pages = nil
			}
			switch event.Type {
			case providerapi.StreamDelta:
				options.emit(Event{Type: "delta", Text: event.ContentDelta})
			case providerapi.StreamThinking:
				options.emit(Event{Type: "thinking", Text: event.ThinkingDelta})
			case providerapi.StreamComplete:
				options.emit(Event{Type: "usage", Usage: event.Usage})
			}
			return ctx.Err()
		})
		settle()
		if err == nil {
			if err := runExpiry(ctx); err != nil {
				if result, completeErr := acc.Response(); completeErr == nil {
					return result, acc.Partial(), nil
				}
				return providerapi.CompletionResponse{}, acc.Partial(), err
			}
			result, err := acc.Response()
			return result, acc.Partial(), err
		}
		if ctxErr := ctx.Err(); ctxErr != nil && (errors.Is(err, ctxErr) || errors.Is(err, context.Cause(ctx))) {
			if result, completeErr := acc.Response(); completeErr == nil {
				return result, acc.Partial(), nil
			}
		}
		// A receipt without displayable text is still evidence of execution.
		// Keep it out of the partial message and prevent every retry path.
		if usage := providers.ReportedUsage(requestCtx); usage != (providerapi.Usage{}) {
			return providerapi.CompletionResponse{Usage: usage}, acc.Partial(), err
		}
		if request.SingleAttempt {
			// Only the first inference can have an uncommitted input. A
			// wrapped or joined error cannot prove a clean refusal.
			if failure, ok := err.(*providerapi.ProviderError); ok && acceptInput != nil && !emitted &&
				failure.StatusCode == http.StatusTooManyRequests && failure.Kind == providerapi.ErrorRateLimited &&
				!runExpired(ctx) && replayableMedia(request) {
				switch failure.Rejection {
				case providerapi.RejectedRateLimit:
					err = driver.CandidateRateLimited.WithFailure(failure.Failure)
				case providerapi.RejectedQuota:
					err = driver.CandidateInsufficientQuota.WithFailure(failure.Failure)
				}
			}
			return providerapi.CompletionResponse{}, acc.Partial(), err
		}
		var remote *providerapi.ProviderError
		retryable := errors.As(err, &remote) && remote.Retryable || errors.Is(err, io.ErrUnexpectedEOF)
		if emitted || attempt >= 2 || !retryable || runExpired(ctx) || !canRetryRequest(request) {
			return providerapi.CompletionResponse{}, acc.Partial(), err
		}
		delay := time.Duration(1<<attempt) * time.Second
		if remote != nil && remote.RetryAfter > delay {
			delay = remote.RetryAfter
			if delay > time.Minute || !budget.canWait(ctx, delay) {
				return providerapi.CompletionResponse{}, acc.Partial(), err
			}
		}
		options.emit(Event{Type: "info", Text: "Temporary provider failure; retrying before any output was received"})
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return providerapi.CompletionResponse{}, acc.Partial(), ctx.Err()
		case <-timer.C:
		}
	}
}
func (e *Engine) executeTools(ctx context.Context, id, token string, registry *tools.Registry, env tools.Env, calls []providerapi.ToolCall, options RunOptions) ([]tools.Result, error) {
	results := make([]tools.Result, len(calls))
	dispatched := make([]bool, len(calls))
	markers := make([]driver.ToolCallMarker, len(calls))
	emitTool := func(index int, kind, text string, proof *driver.ToolEvidence) {
		name := calls[index].Name
		if privateTool(name) || options.privatePlanet() || options.Tasks.WorkflowStar && name == "task" || name == "generate_image" && kind == "tool_start" {
			text = ""
		}
		options.emit(Event{Type: kind, Tool: name, Text: text, ToolCall: &markers[index], ToolEvidence: proof})
	}
	run := func(index int, plan *hostedTaskPlan) {
		call := calls[index]
		if runExpired(ctx) {
			return
		}
		emitTool(index, "tool_start", call.Arguments, nil)
		if runExpired(ctx) {
			return
		}
		dispatched[index] = true
		callEnv := env
		if record := options.Tasks.BeforeWorkflowEffect; options.WorkflowPlanet && record != nil {
			callEnv.BeforeEffect = func() error { return record(markers[index].StartSeq.Load()) }
		}
		if privateTool(call.Name) {
			callEnv.Evidence = nil
		} else if !env.Child && !options.Tasks.WorkflowStar && !options.WorkflowPlanet && strings.TrimSpace(call.ID) != "" {
			callEnv.Evidence = new(driver.ToolEvidence)
		}
		callEnv.Progress = func(text string) { emitTool(index, "tool_progress", text, nil) }
		toolCtx := ctx
		if plan != nil {
			toolCtx = context.WithValue(ctx, hostedTaskKey{}, plan)
		}
		result, err := registry.Execute(toolCtx, callEnv, call.Name, json.RawMessage(call.Arguments))
		if err != nil {
			// The registry can reject missing, null or extra keys before
			// reaching a handler. Diagnose only those argument failures.
			issue := err
			_, preflight := err.(tools.ArgumentError)
			if call.Name == "task" && options.Tasks.WorkflowStar && (preflight || err == driver.InvalidSelection) {
				_, issue = driver.ParseHostedTaskFor(json.RawMessage(call.Arguments), true, options.Tasks.RetainedWorkflowTools)
			} else if call.Name == "task_notebook" && err == driver.InvalidSelection {
				_, issue = driver.ParseNotebookCall(json.RawMessage(call.Arguments), options.Tasks.WorkflowStar)
			}
			// Registry errors may quote untrusted field names. A directory
			// reply exposes only selection codes, never the raw error.
			if privateTool(call.Name) {
				if err != driver.InvalidSelection {
					err = privateToolFailure(call.Name)
				}
			} else if call.Name == "list_models" || call.Name == "generate_image" {
				code, ok := errors.AsType[driver.SelectionError](err)
				if !ok {
					code = driver.InvalidSelection
				}
				err = code
			}
			result = failedToolResult(err)
			if hint := driver.ActionHint(issue, options.PromptLanguage); hint != "" {
				raw, _ := json.Marshal(map[string]string{"error": toolFailureCode(err), "result": hint})
				result = tools.Result{Text: string(raw), Failed: true, Digest: sha256.Sum256(raw)}
			}
		}
		if plan != nil && plan.ready() {
			return
		}
		results[index] = result
		if proof := callEnv.Evidence; proof != nil && proof.Kind != "" {
			proof.State = "completed"
			if result.Failed {
				proof.State = "failed"
				switch {
				case errors.Is(err, os.ErrNotExist):
					proof.Reason = "not_found"
				case errors.Is(err, os.ErrPermission):
					proof.Reason = "permission_denied"
				case errors.Is(err, context.DeadlineExceeded):
					proof.Reason = "timeout"
				case errors.Is(err, context.Canceled):
					proof.Reason = "cancelled"
				}
			}
			emitTool(index, "tool_end", result.Text, proof)
		} else {
			emitTool(index, "tool_end", result.Text, nil)
		}
	}
	var saveErr error
	stopSaving := false
	save := func(index int) bool {
		if stopSaving {
			return false
		}
		if !dispatched[index] {
			detail := options.PromptLanguage.Text("本轮结束时尚未派发此工具。", "the turn ended before this tool was dispatched")
			if saveErr != nil {
				detail = options.PromptLanguage.Text("之前的工具结果未能保存，因此未执行此工具。", "not executed because a previous tool result could not be saved")
			}
			results[index] = tools.Result{Text: `{"error":"not_executed","status":"not_executed","detail":"` + detail + `"}`}
		}
		call := calls[index]
		message := providerapi.Message{Role: providerapi.RoleTool, ToolCallID: call.ID, Content: results[index].Text}
		stored := message
		private := call.Name == "task_notebook" && options.Notebook != nil || options.Tasks.WorkflowStar && call.Name == "task" || options.privatePlanet()
		if private {
			stored.Content = `{"private":true}`
		}
		seq, err := e.saveResultID(ctx, id, token, stored, results[index].Usage)
		if err != nil {
			if privateTool(call.Name) {
				saveErr = errors.Join(saveErr, privateToolFailure(call.Name))
			} else {
				saveErr = errors.Join(saveErr, fmt.Errorf("save tool result %q: %w", call.ID, err))
			}
			stopSaving = errors.Is(err, session.ErrBusy) || errors.Is(err, context.DeadlineExceeded)
		} else if private {
			options.notebookView[seq] = message
		} else if page := results[index].Recall; page != nil && page.Received != nil && !runExpired(ctx) {
			// Stream accumulation rejects blank IDs and Run rejects duplicate
			// IDs before saving the assistant batch. Preserve that exact pairing.
			results[index].Recall = nil
			if call.Name != "recall_context" || results[index].Failed || page.JSON != message.Content || page.Received() != nil {
				saveErr = errors.Join(saveErr, driver.RecallFailed)
			}
		}
		return saveErr == nil
	}
	saveDispatched := func(index int) bool {
		return !dispatched[index] || save(index)
	}
	for i := 0; i < len(calls); {
		end := i + 1
		if saveErr == nil && !runExpired(ctx) {
			switch {
			case options.Tasks.Dispatch != nil && calls[i].Name == "task":
				if !options.Tasks.WorkflowStar && independentTask(calls[i]) {
					for end < len(calls) && independentTask(calls[end]) {
						end++
					}
				}
				var work []driver.TaskWork
				var positions []int
				type progress struct{ ready, saved bool }
				batch := make([]progress, end-i)
				var mu sync.Mutex
				saveReady := func() {
					cancelled := runExpired(ctx)
					for index := i; index < end && !stopSaving; index++ {
						item := &batch[index-i]
						if !item.ready && !cancelled {
							break
						}
						if item.ready && !item.saved && dispatched[index] {
							save(index)
							item.saved = true
						}
					}
				}
				for index := i; index < end; index++ {
					plan := hostedTaskPlan{parent: ctx}
					run(index, &plan)
					item := &batch[index-i]
					if !plan.ready() {
						item.ready = true
						continue
					}
					if plan.work.Workflow != nil && options.workflowResultTokens != nil {
						room := *options.workflowResultTokens
						for _, earlier := range results[:index] {
							room -= contextpack.EstimateText(earlier.Text)
						}
						plan.work.WorkflowResultTokens = &room
					}
					plan.work.Settled = func(outcome driver.TaskResult) {
						mu.Lock()
						defer mu.Unlock()
						if item.ready {
							return
						}
						switch {
						case plan.work.Workflow != nil && outcome.Text != "", errors.Is(outcome.Err, driver.TaskNotResumable):
							// Workflow replies and rejected resumes have no new admission.
							if action := plan.work.Workflow; action != nil && action.Action == "rework" && outcome.Err == nil {
								// A successful return invalidates previous report and artifact pages.
								// The next pack rebuilds progress from current host versions.
								for seq, msg := range options.notebookView {
									if msg.Role == providerapi.RoleTool {
										delete(options.notebookView, seq)
									}
								}
							}
							results[index] = taskResult(options.PromptLanguage, outcome)
						case outcome.Node.TaskID == "" && outcome.Err != nil:
							results[index] = failedToolResult(outcome.Err)
						case outcome.Node.TaskID != "" && (outcome.Executed || !runExpired(ctx) ||
							outcome.Node.WorktreeKey != "" || errors.Is(outcome.Err, driver.WorktreeUnresolved)):
							results[index] = taskResult(options.PromptLanguage, outcome)
						default:
							dispatched[index] = false
						}
						item.ready = true
						saveReady()
					}
					work = append(work, plan.work)
					positions = append(positions, index)
				}
				// An out-of-order result may already be buffered when cancellation
				// arrives, with no further callback before the cleanup cutoff.
				finished := false
				stopFlush := context.AfterFunc(ctx, func() {
					mu.Lock()
					defer mu.Unlock()
					if !finished {
						saveReady()
					}
				})
				var dispatchErr error
				if len(work) > 0 {
					var outcomes []driver.TaskResult
					outcomes, dispatchErr = options.Tasks.Dispatch(ctx, work)
					for j, outcome := range outcomes {
						work[j].Settled(outcome)
					}
				}
				stopFlush()
				mu.Lock()
				finished = true
				saveReady()
				for index := i; index < end && !stopSaving; index++ {
					if !dispatched[index] {
						save(index)
					}
				}
				mu.Unlock()
				for _, index := range positions {
					if dispatched[index] {
						emitTool(index, "tool_end", results[index].Text, nil)
					}
				}
				if dispatchErr != nil {
					for index := end; index < len(calls) && !stopSaving; index++ {
						save(index)
					}
					return nil, errors.Join(saveErr, dispatchErr)
				}
				if stopSaving {
					return nil, saveErr
				}
				i = end
				continue
			case options.Tasks.Dispatch != nil:
				run(i, nil)
				saveDispatched(i)
			default:
				groupEnd := dispatchIndependentTasks(ctx, calls, i, func(index int) { run(index, nil) }, saveDispatched)
				if groupEnd == i {
					run(i, nil)
					saveDispatched(i)
				} else {
					end = groupEnd
				}
			}
		}
		// Fill gaps only after saving the results from dispatched calls.
		for index := i; index < end && !stopSaving; index++ {
			if !dispatched[index] {
				save(index)
			}
		}
		if stopSaving {
			return nil, saveErr
		}
		i = end
	}
	return results, saveErr
}

func privateTool(name string) bool {
	return name == "recall_context" || name == "mcp__starscode__recall_context" || privateNotebook(name)
}

func privateToolFailure(name string) error {
	if privateNotebook(name) {
		return driver.NotebookFailed
	}
	return driver.RecallFailed
}

// The tool result can be persisted and sent back to a model. Raw registry
// and file errors can include arguments, paths or credentials.
func toolFailureCode(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	}
	if f := providerapi.FailureOf(err); f != nil {
		return f.Code
	}
	if code, ok := errors.AsType[driver.SelectionError](err); ok {
		return string(code)
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "not_found"
	case errors.Is(err, os.ErrPermission):
		return "permission_denied"
	default:
		return "tool_failed"
	}
}

func failedToolResult(err error) tools.Result {
	raw, _ := json.Marshal(map[string]string{"error": toolFailureCode(err)})
	return tools.Result{Text: string(raw), Failed: true, Digest: sha256.Sum256(raw)}
}

// Retry only when a cancellation prevented the append from starting. The
// file Store reports a committed append as successful even if cancellation
// occurred while syncing it.
func (e *Engine) saveResult(ctx context.Context, id, token string, message providerapi.Message, usage providerapi.Usage) error {
	_, err := e.saveResultID(ctx, id, token, message, usage)
	return err
}

func (e *Engine) saveResultID(ctx context.Context, id, token string, message providerapi.Message, usage providerapi.Usage) (int64, error) {
	run := lifetimeOf(ctx)
	for {
		var seq int64
		deadline, hasDeadline := ctx.Deadline()
		err := context.Cause(ctx)
		if err == nil {
			if hasDeadline && !deadline.After(time.Now()) {
				err = context.DeadlineExceeded
			} else {
				seq, err = e.appendResult(ctx, id, token, message, usage)
			}
		}
		if err == nil || run == nil || errors.Is(err, session.ErrBusy) {
			return seq, err
		}
		if !errors.Is(err, context.Cause(ctx)) && !errors.Is(err, ctx.Err()) &&
			!(errors.Is(err, context.DeadlineExceeded) && hasDeadline && !deadline.After(time.Now())) {
			return seq, err
		}
		// The run latches its own deadline here, even before Err is published.
		next := run.resultContext()
		if next == ctx {
			return seq, err
		}
		ctx = next
	}
}
