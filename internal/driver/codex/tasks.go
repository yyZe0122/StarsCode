package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

const (
	taskCall        = "item/tool/call"
	dynamicToolItem = "dynamicToolCall"
)

func (h *Handle) hostTools() driver.HostTools {
	return driver.HostTools{TaskRegistered: h.taskRegistered, ListModelsRegistered: h.listModelsRegistered,
		TaskBatchRegistered:     h.taskBatchRegistered,
		GenerateImageRegistered: h.generateImageRegistered, RecallRegistered: h.recallRegistered, NotebookRegistered: h.notebookRegistered}
}

func dynamicInputFingerprint(raw json.RawMessage) [sha256.Size]byte {
	var input providerconfig.Fields
	if input.UnmarshalJSON(raw) != nil {
		return [sha256.Size]byte{}
	}
	canonical, _ := json.Marshal(input)
	return sha256.Sum256(canonical)
}

func (item *projectedItem) matchesInput(raw json.RawMessage) bool {
	return item.inputProof != nil && *item.inputProof != ([sha256.Size]byte{}) && *item.inputProof == dynamicInputFingerprint(raw)
}

func (h *Handle) allowsDynamicTool(tool string, tasks driver.TaskHooks) bool {
	if !h.hostTools().Allows(tool) || h.workflowStar != tasks.WorkflowStar || h.retainedWorkflowTools != tasks.RetainedWorkflowTools {
		return false
	}
	switch tool {
	case "task_notebook":
		return tasks.Parent.IsRoot()
	case "generate_image", "recall_context":
		return !h.workflowStar
	}
	if h.permission&driver.Task == 0 || tasks.Dispatch == nil {
		return false
	}
	if h.workflowStar {
		return tool == "task" && tasks.Parent.IsRoot()
	}
	return tool != "list_models" || tasks.ListModels != nil
}

func (h *Handle) taskInteraction(turn *turnProjection, req serverInteraction, tasks driver.TaskHooks) (serverInteraction, error) {
	fields := readRPCObject(req.message.Params, "threadId", "turnId", "callId", "tool", "namespace", "agentId", "arguments", "supportedResultFormat")
	req.message.Params = nil
	callID, tool, input := fields.text("callId"), fields.text("tool"), fields["arguments"]
	if req.message.Method != taskCall || !req.message.valid() || callID == "" || input == nil {
		return req, runtimeProtocolFailure(errUnsupportedRequest, "tool_interface")
	}
	if tool == "" || !fields.absentOrNull("namespace") || fields["supportedResultFormat"] != nil && fields.text("supportedResultFormat") != "structuredContent" {
		return req, runtimeProtocolFailure(errors.New("invalid Codex dynamic tool interface"), "tool_interface")
	}
	if h.ref == "" || h.ref != turn.threadID || fields.text("threadId") != h.ref || turn.turnID == "" || fields.text("turnId") != turn.turnID ||
		!validItemID(callID) || !fields.absentOrNull("agentId") {
		return req, runtimeProtocolFailure(errors.New("invalid Codex task request owner"), "tool_identity")
	}
	if !h.allowsDynamicTool(tool, tasks) || h.workflowStar != turn.workflowStar {
		return req, runtimeProtocolFailure(errors.New("unauthorized Codex task request"), "tool_permission")
	}
	item := turn.items[callID]
	if item == nil || item.kind != dynamicToolItem || item.mcp.Tool != tool || !item.started || item.finished {
		return req, runtimeProtocolFailure(errors.New("Codex task request has no matching active dynamic tool item"), "tool_identity")
	}
	req.identity = requestIdentity{method: taskCall, item: callID}
	req.verify = func() bool { return !item.finished }
	at := req.message.receivedAt
	if at.IsZero() {
		at = time.Now()
	}
	if tool == "task_batch" {
		batch, err := driver.ParseTaskBatch(input, at.Add(driver.HostToolTimeout(true, tasks.ToolTimeout)), nil)
		if err != nil {
			return req, nil
		}
		if !item.matchesInput(input) {
			return req, runtimeProtocolFailure(errors.New("Codex task batch does not match the active tool input"), "tool_input")
		}
		item.inputBound = true
		req.taskBatch, req.approveBatch = batch, h.approveBatch
		return req, nil
	}
	var work driver.TaskWork
	var err error
	bindInput := tool == "task_notebook"
	switch tool {
	case "task_notebook":
		// Reserve room for an escaped full page before invoking the host.
		envelope, marshalErr := json.Marshal(rpcResult{req.message.ID, taskResponse{Success: true, Content: []inputText{{Type: "inputText"}}}})
		if marshalErr != nil || len(envelope)+6*driver.MaxNotebookResultBytes+1 > maxRPCLine {
			return req, runtimeProtocolFailure(errUnsupportedRequest, "tool_interface")
		}
		var args driver.NotebookArgs
		args, err = driver.ParseNotebookCall(input, h.workflowStar)
		req.notebook = &args
	case "recall_context":
		var args driver.RecallArgs
		args, err = driver.ParseRecallArgs(input)
		req.recall = &args
	case "generate_image":
		var args driver.ImageArguments
		args, err = driver.ParseImageArguments(input)
		req.image = &args
	case "list_models":
		var args driver.ListModelsArguments
		args, err = driver.ParseListModelsArguments(input)
		req.models = &args
	case "task":
		work, err = driver.ParseHostedTaskFor(input, h.workflowStar, h.retainedWorkflowTools)
		if err == nil && work.Workflow != nil {
			if work.Workflow.Action == "step" || work.Workflow.Action == "ask" {
				work.WorkflowResultTokens = turn.contextRoom
			}
			// Bind every announced workflow input. The RPC alone cannot
			// decide whether a missing field carried a private instruction.
			bindInput = item.inputProof != nil || work.Workflow.RequiresSupervision() || h.notebookRegistered && work.Workflow.Action == "step"
		}
	}
	if err != nil {
		if err == driver.BindingMismatch || err == driver.WorktreeBindingMismatch || tool == "task_notebook" || h.workflowStar {
			req.taskError = err
		}
		return req, nil
	}
	// Business argument errors above are still correctable tool errors.
	if bindInput {
		if !item.matchesInput(input) {
			return req, runtimeProtocolFailure(errors.New("Codex request does not match the active tool input"), "tool_input")
		}
		item.inputBound = true
	}
	work.Deadline = at.Add(driver.HostToolTimeout(tool == "task", tasks.ToolTimeout))
	req.task = &work
	return req, nil
}

type taskResponse struct {
	Success bool        `json:"success"`
	Content []inputText `json:"contentItems"`
}

func (r serverInteraction) answerTask(ctx context.Context, hooks driver.TaskHooks) (driver.TaskResult, error) {
	if r.taskError != nil {
		return driver.TaskResult{Err: r.taskError}, nil
	}
	if r.task == nil || r.image != nil || r.recall != nil || r.notebook != nil {
		return driver.TaskResult{Err: driver.InvalidSelection}, nil
	}
	if r.models != nil {
		return hooks.ModelPage(ctx, *r.models, r.task.Deadline), nil
	}
	if !time.Now().Before(r.task.Deadline) {
		return driver.TaskResult{Err: context.DeadlineExceeded}, nil
	}
	return hooks.DispatchTask(ctx, *r.task)
}

func (r serverInteraction) taskResponse(out driver.TaskResult, lang promptlang.Language) taskResponse {
	if out.Batch != nil {
		return taskResponse{Success: true, Content: []inputText{{Type: "inputText", Text: out.Batch.Text(lang, r.message.ID)}}}
	}
	// The child's retirement stops its budget timer. The tool's wall-clock
	// limit still runs while its parent is queued and through event flushing.
	if r.task != nil && !r.task.Deadline.IsZero() && !time.Now().Before(r.task.Deadline) {
		out.Err, out.Text, out.StartReason = context.DeadlineExceeded, "", ""
	}
	var page string
	if out.Recall != nil && (r.recall != nil || r.notebook != nil || r.task != nil && r.task.Workflow != nil) {
		page = out.Recall.JSON
	} else if r.models != nil {
		page = out.Models
	}
	task := out.ProjectTask(lang, "task_failed")
	return taskResponse{Success: task.Err == nil, Content: []inputText{{Type: "inputText", Text: task.HostedJSON(page)}}}
}
