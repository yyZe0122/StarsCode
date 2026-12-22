package codex

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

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

func (h *Handle) taskInteraction(turn *turnProjection, req serverInteraction, tasks driver.TaskHooks) (serverInteraction, error) {
	var call struct {
		turnRef
		CallID    string          `json:"callId"`
		Tool      string          `json:"tool"`
		Namespace json.RawMessage `json:"namespace"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(req.message.Params, &call) != nil || call.CallID == "" {
		return req, errUnsupportedRequest
	}
	if !h.hostTools().Allows(call.Tool) || h.workflowStar != tasks.WorkflowStar || h.retainedWorkflowTools != tasks.RetainedWorkflowTools ||
		call.Tool != "generate_image" && call.Tool != "recall_context" && call.Tool != "task_notebook" && (h.permission&driver.Task == 0 || tasks.Dispatch == nil) ||
		call.Tool == "list_models" && tasks.ListModels == nil ||
		call.ThreadID != h.ref || call.TurnID == "" || call.TurnID != turn.turnID ||
		!validItemID(call.CallID) || (call.Namespace != nil && string(call.Namespace) != "null") {
		return req, errors.New("Codex sent an unauthorized or misbound task request")
	}
	item := turn.items[call.CallID]
	if item == nil || item.kind != dynamicToolItem || item.mcp.Tool != call.Tool || !item.started || item.finished {
		return req, errors.New("Codex task request has no matching active dynamic tool item")
	}
	req.identity = requestIdentity{method: taskCall, item: call.CallID}
	req.verify = func() bool { return !item.finished }
	at := req.message.receivedAt
	if at.IsZero() {
		at = time.Now()
	}
	if call.Tool == "task_batch" {
		if h.workflowStar {
			return req, errUnsupportedRequest
		}
		batch, err := driver.ParseTaskBatch(call.Arguments, at.Add(driver.HostToolTimeout(true, tasks.ToolTimeout)), nil)
		if err != nil {
			return req, nil
		}
		if item.inputProof == ([sha256.Size]byte{}) || item.inputProof != dynamicInputFingerprint(call.Arguments) {
			return req, errors.New("Codex task batch does not match the active tool input")
		}
		req.taskBatch, req.approveBatch = batch, h.approveBatch
		return req, nil
	}
	// A private operation must be the exact call announced on this thread.
	checkPrivateCall := func() error {
		var fields providerconfig.Fields
		if fields.UnmarshalJSON(req.message.Params) != nil {
			return errUnsupportedRequest
		}
		delete(fields, "namespace") // already verified absent or JSON null
		if !tasks.Parent.IsRoot() || req.message.ID == nil || len(fields) != 5 ||
			fields["threadId"] != h.ref || fields["turnId"] != turn.turnID || fields["callId"] != call.CallID ||
			fields["tool"] != call.Tool || fields["arguments"] == nil ||
			item.inputProof == ([sha256.Size]byte{}) || item.inputProof != dynamicInputFingerprint(call.Arguments) {
			return errors.New("Codex private request does not match the active tool input")
		}
		return nil
	}
	var work driver.TaskWork
	var err error
	if call.Tool == "task_notebook" {
		if err := checkPrivateCall(); err != nil {
			return req, err
		}
		// Reserve room for an escaped full page before invoking the host.
		envelope, marshalErr := json.Marshal(rpcResult{req.message.ID, taskResponse{Success: true, Content: []inputText{{Type: "inputText"}}}})
		if marshalErr != nil || len(envelope)+6*driver.MaxNotebookResultBytes+1 > maxRPCLine {
			return req, errUnsupportedRequest
		}
		var args driver.NotebookArgs
		args, err = driver.ParseNotebookCall(call.Arguments, h.workflowStar)
		req.notebook = &args
	} else if call.Tool == "recall_context" {
		var args driver.RecallArgs
		args, err = driver.ParseRecallArgs(call.Arguments)
		req.recall = &args
	} else if call.Tool == "generate_image" {
		var args driver.ImageArguments
		args, err = driver.ParseImageArguments(call.Arguments)
		req.image = &args
	} else if call.Tool == "list_models" {
		var args driver.ListModelsArguments
		args, err = driver.ParseListModelsArguments(call.Arguments)
		req.models = &args
	} else {
		work, err = driver.ParseHostedTaskFor(call.Arguments, h.workflowStar, h.retainedWorkflowTools)
		if err == nil && work.Workflow != nil {
			if work.Workflow.Action == "step" || work.Workflow.Action == "ask" {
				work.WorkflowResultTokens = turn.contextRoom
			}
			if work.Workflow.RequiresSupervision() || h.notebookRegistered && work.Workflow.Action == "step" {
				if err := checkPrivateCall(); err != nil {
					return req, err
				}
			}
		}
	}
	if err == driver.BindingMismatch || err == driver.WorktreeBindingMismatch || call.Tool == "task_notebook" || call.Tool == "task" && h.workflowStar {
		req.taskError = err
	}
	if err == nil {
		timeout := driver.HostToolTimeout(call.Tool == "task", tasks.ToolTimeout)
		work.Deadline = at.Add(timeout)
		req.task = &work
	}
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
	if out.Err == nil && (r.recall != nil || r.notebook != nil) {
		return taskResponse{Success: true, Content: []inputText{{Type: "inputText", Text: out.Recall.JSON}}}
	}
	if out.Err == nil && r.models != nil {
		return taskResponse{Success: true, Content: []inputText{{Type: "inputText", Text: out.Models}}}
	}
	out = out.ForToolIn(lang)
	data := map[string]string{"result": boundTaskText(out.Text)}
	out.Node.AddReceipt(data)
	out.AddToolError(data, "task_failed")
	text, _ := json.Marshal(data)
	return taskResponse{Success: out.Err == nil, Content: []inputText{{Type: "inputText", Text: string(text)}}}
}

func boundTaskText(s string) string {
	const maxBytes = driver.MaxTaskResultBytes
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
