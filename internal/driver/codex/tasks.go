package codex

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	taskCall        = "item/tool/call"
	dynamicToolItem = "dynamicToolCall"
	taskToolTimeout = 10 * time.Minute // same wall-clock limit as the Native task tool
)

var taskToolDefinition = json.RawMessage(`[{"type":"function","name":"task","deferLoading":false,
"description":"` + driver.TaskDescription + `","inputSchema":` + driver.TaskSchema + `}]`)

var listModelsToolDefinition = json.RawMessage(`{"type":"function","name":"list_models","deferLoading":false,
"description":"` + driver.ListModelsDescription + `","inputSchema":` + driver.ListModelsSchema + `}`)

var generateImageToolDefinition = json.RawMessage(`{"type":"function","name":"generate_image","deferLoading":false,
"description":"` + driver.GenerateImageDescription + `","inputSchema":` + driver.GenerateImageSchema + `}`)

func (h *Handle) hostTools() driver.HostTools {
	return driver.HostTools{TaskRegistered: h.taskRegistered, ListModelsRegistered: h.listModelsRegistered,
		GenerateImageRegistered: h.generateImageRegistered}
}

var workflowTaskToolDefinition = json.RawMessage(`[{"type":"function","name":"task","deferLoading":false,
"description":"` + driver.WorkflowTaskDescription + `","inputSchema":` + driver.WorkflowTaskSchema + `}]`)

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
	if !h.hostTools().Allows(call.Tool) || h.workflowStar != tasks.WorkflowStar ||
		call.Tool != "generate_image" && (h.permission&driver.Task == 0 || tasks.Dispatch == nil) ||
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
	var work driver.TaskWork
	var err error
	if call.Tool == "generate_image" {
		var args driver.ImageArguments
		args, err = driver.ParseImageArguments(call.Arguments)
		req.image = &args
	} else if call.Tool == "list_models" {
		var args driver.ListModelsArguments
		args, err = driver.ParseListModelsArguments(call.Arguments)
		req.models = &args
	} else {
		work, err = driver.ParseHostedTask(call.Arguments, h.workflowStar)
		if err == driver.BindingMismatch || err == driver.WorktreeBindingMismatch {
			req.taskError = err
		}
	}
	if err == nil {
		timeout := taskToolTimeout
		if tasks.ToolTimeout > 0 {
			timeout = min(timeout, tasks.ToolTimeout)
		}
		work.Deadline = time.Now().Add(timeout)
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
	if r.task == nil || r.image != nil {
		return driver.TaskResult{Err: driver.InvalidSelection}, nil
	}
	if r.models != nil {
		return hooks.ModelPage(ctx, *r.models, r.task.Deadline), nil
	}
	results, err := hooks.Dispatch(ctx, []driver.TaskWork{*r.task})
	if err != nil {
		return driver.TaskResult{}, err
	}
	return results[0], nil
}

func (r serverInteraction) taskResponse(out driver.TaskResult) taskResponse {
	// The child's retirement stops its budget timer. The tool's wall-clock
	// limit still runs while its parent is queued and through event flushing.
	if r.task != nil && !r.task.Deadline.IsZero() && !time.Now().Before(r.task.Deadline) {
		out.Err = context.DeadlineExceeded
	}
	if out.Err == nil && r.models != nil {
		return taskResponse{Success: true, Content: []inputText{{Type: "inputText", Text: out.Models}}}
	}
	data := map[string]string{"result": boundTaskText(out.Text)}
	out.Node.AddReceipt(data)
	if out.Err != nil {
		// Do not include untrusted backend or transport error bodies.
		var selection driver.SelectionError
		switch {
		case errors.As(out.Err, &selection):
			data["error"] = string(selection)
		case errors.Is(out.Err, context.DeadlineExceeded):
			data["error"] = "deadline_exceeded"
		case errors.Is(out.Err, context.Canceled):
			data["error"] = "cancelled"
		default:
			data["error"] = "task_failed"
		}
	}
	text, _ := json.Marshal(data)
	return taskResponse{Success: out.Err == nil, Content: []inputText{{Type: "inputText", Text: string(text)}}}
}

func boundTaskText(s string) string {
	const maxBytes = 10000
	if len(s) <= maxBytes {
		return s
	}
	end := maxBytes
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}
