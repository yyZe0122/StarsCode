package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type taskInvocation struct {
	id           json.RawMessage
	work         driver.TaskWork
	batch        *driver.TaskBatch
	approveBatch bool
	models       *driver.ListModelsArguments
	image        *driver.ImageArguments
	recall       *driver.RecallArgs
	notebook     *driver.NotebookArgs
}

// The CLI's effective ask rules have been checked before Open or Resume
// returns. Only the two decisions are needed to describe a workflow turn.
func (h *Handle) WorkflowApprovals() (task, notebook bool) {
	return h.taskApprovalRequired[hostTaskTool], h.taskApprovalRequired[hostNotebookTool]
}

func (h *Handle) mcpInteraction(ctx context.Context, turn *turnProjection, state *turnInteractions, frame streamFrame) (interactionJob, error) {
	m := frame.mcp
	job := interactionJob{toolRequest: toolRequest{requestID: frame.RequestID}, bytes: frame.bytes}
	if m.Method == mcpToolsCall {
		job.mcpID = m.ID
		job.deadline = frame.receivedAt.Add(driver.HostToolTimeout(false, state.taskTimeout))
	}
	if reply := m.discoveryResponse(frame.RequestID, h); reply != nil {
		job.reply = reply
		return job, nil
	}
	var rawParams map[string]json.RawMessage
	var name, toolID string
	var meta map[string]json.RawMessage
	if json.Unmarshal(m.Params, &rawParams) != nil ||
		json.Unmarshal(rawParams["name"], &name) != nil || !h.hostTools.Allows(name) ||
		json.Unmarshal(rawParams["_meta"], &meta) != nil ||
		json.Unmarshal(meta["claudecode/toolUseId"], &toolID) != nil || !controlID.MatchString(toolID) {
		job.reply = h.taskReply(frame.RequestID, m.ID, driver.TaskResult{Err: driver.InvalidSelection})
		return job, nil
	}
	rawArgs := rawParams["arguments"]
	if name == "task_notebook" || h.workflowStar && name == "task" {
		// Reject duplicate tool IDs or argument objects in the MCP envelope
		// before authorizing a private operation against the active tool.
		var fields providerconfig.Fields
		if fields.UnmarshalJSON(m.Params) != nil {
			return job, errToolOwnership
		}
	}
	fingerprint, ok := toolFingerprint(hostMCPPrefix+name, rawArgs)
	if !ok {
		job.reply = h.taskReply(frame.RequestID, m.ID, driver.TaskResult{Err: driver.InvalidSelection})
		return job, nil
	}
	job.toolID, job.name, job.fingerprint = toolID, hostMCPPrefix+name, fingerprint
	owned, err := turn.checkOwner(job.toolRequest)
	if err != nil || !owned || turn.tools[job.toolID].taskCalled {
		return job, errToolOwnership
	}
	turn.tools[job.toolID].taskCalled = true

	// Claude can read the allow delimiter before the local Write reports success.
	if state.active != nil && state.active.taskAllowed && state.active.job.toolID == job.toolID && state.write != nil {
		phase := state.write.state.Load()
		if phase == responseDelimiter || phase == responseComplete {
			if err := state.settleWrite(ctx, errToolOwnership); err != nil {
				return job, err
			}
		}
	}
	if !frame.handoffReady || !frame.taskPolicyReady ||
		((h.taskApprovalRequired[job.name] || state.toolIDs[job.toolID]) && !state.taskApproved[job.toolID]) {
		out := driver.TaskResult{Err: driver.PermissionUnsupported}
		if frame.handoffReady && frame.taskPolicyReady && h.taskApprovalRequired[job.name] && !state.toolIDs[job.toolID] &&
			(name == "task_notebook" || h.workflowStar && name == "task") {
			out.Text = h.promptLanguage.Text("此工具须逐次审批。未获批准，未执行。", "This tool requires approval for each call. No approval was received and nothing ran.")
		}
		job.reply = h.taskReply(frame.RequestID, m.ID, out)
		return job, nil
	}
	invocation := &taskInvocation{id: m.ID}
	if name == "task_batch" {
		if h.workflowStar {
			return job, errToolOwnership
		}
		if state.taskApproved[toolID] {
			tool := turn.tools[toolID]
			if tool.approvalBatch == nil {
				return job, errToolOwnership
			}
			invocation.batch, tool.approvalBatch = tool.approvalBatch, nil
			job.deadline = invocation.batch.Deadline()
		} else {
			job.deadline = frame.receivedAt.Add(driver.HostToolTimeout(true, state.taskTimeout))
			invocation.batch, err = driver.ParseTaskBatch(rawArgs, job.deadline, nil)
			invocation.approveBatch = h.permissionMode != "bypassPermissions" || h.taskApprovalRequired[hostTaskTool]
		}
	} else if name == "task_notebook" {
		var args driver.NotebookArgs
		args, err = driver.ParseNotebookCall(rawArgs, h.workflowStar)
		invocation.notebook = &args
		// The SDK echoes both request IDs. A write must have room for its reply.
		envelope, marshalErr := encodeFrame(h.taskReply(frame.RequestID, m.ID, driver.TaskResult{}))
		if marshalErr != nil || len(envelope)+6*driver.MaxNotebookResultBytes+1 > maxProtocolLine {
			return job, errControlRequest
		}
	} else if name == "recall_context" {
		var args driver.RecallArgs
		args, err = driver.ParseRecallArgs(rawArgs)
		invocation.recall = &args
	} else if name == "generate_image" {
		var args driver.ImageArguments
		args, err = driver.ParseImageArguments(rawArgs)
		invocation.image = &args
	} else if name == "list_models" {
		var args driver.ListModelsArguments
		args, err = driver.ParseListModelsArguments(rawArgs)
		invocation.models = &args
	} else {
		job.deadline = frame.receivedAt.Add(driver.HostToolTimeout(true, state.taskTimeout))
		invocation.work, err = driver.ParseHostedTaskFor(rawArgs, h.workflowStar, h.retainedWorkflowTools)
		if h.workflowStar {
			invocation.work.TaskApprovalRequired, invocation.work.NotebookApprovalRequired = h.WorkflowApprovals()
			if u := turn.lastCall.snapshot(h.model, h.usageSnapshot.Models); u != nil {
				invocation.work.WorkflowResultTokens = new(int64(u.WindowTokens - u.UsedTokens))
			}
		}
	}
	if err != nil {
		if !errors.Is(err, driver.InvalidSelection) && err != driver.BindingMismatch && err != driver.WorktreeBindingMismatch {
			err = driver.InvalidSelection
		}
		job.reply = h.taskReply(frame.RequestID, m.ID, driver.TaskResult{Err: err})
		return job, nil
	}
	invocation.work.Deadline = job.deadline
	job.task = invocation
	return job, nil
}

func (h *Handle) taskReply(requestID string, id json.RawMessage, out driver.TaskResult) any {
	if out.Batch != nil {
		text := out.Batch.Text(h.promptLanguage, id)
		return mcpResponse(requestID, mcpReply{JSONRPC: "2.0", ID: id, Result: map[string]any{
			"content": []map[string]string{{"type": "text", "text": text}}, "isError": false,
		}})
	}
	out = out.ForToolIn(h.promptLanguage)
	data := map[string]string{"result": boundTaskText(out.Text)}
	out.Node.AddReceipt(data)
	fallback := "task_failed"
	if errors.Is(out.Err, providerconfig.ConfigError) {
		fallback = "config_error"
	}
	out.AddToolError(data, fallback)
	text, _ := json.Marshal(data)
	if out.Err == nil && out.Models != "" {
		text = []byte(out.Models)
	}
	if out.Err == nil && out.Recall != nil {
		text = []byte(out.Recall.JSON)
	}
	return mcpResponse(requestID, mcpReply{JSONRPC: "2.0", ID: id, Result: map[string]any{
		"content": []map[string]string{{"type": "text", "text": string(text)}}, "isError": out.Err != nil,
	}})
}

func boundTaskText(s string) string {
	const maxBytes = driver.MaxTaskResultBytes
	if len(s) > maxBytes {
		end := maxBytes
		for end > 0 && !utf8.RuneStart(s[end]) {
			end--
		}
		s = s[:end]
	}
	return strings.ToValidUTF8(s, "")
}
