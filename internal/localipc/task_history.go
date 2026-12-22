package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

type taskHistoryHost interface {
	TaskHistory(context.Context, TaskHistoryParams) (TaskHistoryResult, error)
	HistoryInputRead(context.Context, HistoryInputReadParams) (HistoryInputReadResult, error)
	ReadTaskNotebook(context.Context, ReadTaskNotebookParams) (ReadTaskNotebookResult, error)
}

func taskHistoryMethod(method string) bool {
	return method == TaskHistory || method == HistoryInputRead || method == ReadTaskNotebook
}

func decodeTaskHistoryParams(o object) (TaskHistoryParams, error) {
	var p TaskHistoryParams
	var admission, before, after *wireSequence
	if o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "task_id": &p.TaskID,
		"head_seq": (*wireSequence)(&p.HeadSeq),
	}, map[string]any{
		"admission_seq": &admission, "before_seq": &before, "after_seq": &after,
		"include_planet_failure": &p.IncludePlanetFailure,
	}) != nil || p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) || !hexIDPattern.MatchString(p.TaskID) ||
		admission != nil && *admission == 0 || before != nil && after != nil {
		return TaskHistoryParams{}, errors.New("localipc: invalid task_history parameters")
	}
	// Only Core can check the head and cursors after workspace ownership.
	p.AdmissionSeq, p.BeforeSeq, p.AfterSeq = (*int64)(admission), (*int64)(before), (*int64)(after)
	return p, nil
}

func (c *serverConn) dispatchTaskHistory(ctx context.Context, req Request) error {
	o, err := parseObject(req.Params.(json.RawMessage))
	if err != nil {
		return err
	}
	params, err := decodeParams(req.Method, o, nil)
	if err != nil {
		return err
	}
	if p, ok := params.(ReadTaskNotebookParams); ok {
		p.AllowWorkflows = c.ack.Supports(GroupWorkflows)
		c.readHistory(ctx, req.RequestID, p.TreeID, func(ctx context.Context) (any, error) {
			result, err := c.server.taskHistory.ReadTaskNotebook(ctx, p)
			if err == nil && (!result.Matches(p) || !p.AllowWorkflows && result.TaskNotebook.needsWorkflows()) {
				return nil, CommandError("invalid_result")
			}
			var code CommandError
			if errors.As(err, &code) && (code == "head_conflict" || code == "unsupported_command") {
				return nil, code
			}
			return result, historyError(err)
		})
		return nil
	}
	if p, ok := params.(TaskHistoryParams); ok {
		p.AllowWorkflows = allowsField(c.capabilities, TaskHistory, "include_planet_failure")
		if p.IncludePlanetFailure && !p.AllowWorkflows {
			c.reply(errorReply(req.RequestID, CodeUnsupportedCommand))
			return nil
		}
		p.ModelFallbackNotice = slices.Contains(c.capabilities, GroupCore)
		p.ProfileModelCandidates = c.profileCandidates
		p.ToolCalls = c.toolCalls
		p.Steering = allowsSteering(c.capabilities)
		c.readHistory(ctx, req.RequestID, p.TreeID, func(ctx context.Context) (any, error) {
			result, err := c.server.taskHistory.TaskHistory(ctx, p)
			if err == nil && !result.Matches(p) {
				return nil, CommandError("invalid_result")
			}
			return result, historyError(err)
		})
		return nil
	}
	p := params.(HistoryInputReadParams)
	c.readHistory(ctx, req.RequestID, p.TreeID, func(ctx context.Context) (any, error) {
		result, err := c.server.taskHistory.HistoryInputRead(ctx, p)
		if err == nil && !result.Matches(p) {
			return nil, CommandError("invalid_result")
		}
		return result, historyError(err)
	})
	return nil
}

// Even a peer with turn_rules must not receive private storage diagnostics.
func historyError(err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	errors.As(err, &code)
	return historyCode(code)
}

func historyCode(code CommandError) CommandError {
	switch code {
	case errInvalidWorkspace, "not_found", "invalid_cursor", "unsupported_session", "run_unresolved", "storage_error", "core_closing":
		return code
	}
	return CommandError("command_failed")
}
