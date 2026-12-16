package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
)

const (
	TaskHistory      = "task_history"
	HistoryInputRead = "history_input_read"
)

type taskHistoryHost interface {
	TaskHistory(context.Context, TaskHistoryParams) (TaskHistoryResult, error)
	HistoryInputRead(context.Context, HistoryInputReadParams) (HistoryInputReadResult, error)
}

type TaskHistoryParams struct {
	Workspace              string `json:"workspace"`
	TreeID                 string `json:"tree_id"`
	TaskID                 string `json:"task_id"`
	HeadSeq                int64  `json:"head_seq,string"`
	AdmissionSeq           *int64 `json:"admission_seq,string,omitempty"`
	BeforeSeq              *int64 `json:"before_seq,string,omitempty"`
	AfterSeq               *int64 `json:"after_seq,string,omitempty"`
	ModelFallbackNotice    bool   `json:"-"` // Set from the connection, never a request option.
	ProfileModelCandidates bool   `json:"-"`
	Steering               bool   `json:"-"`
}

func taskHistoryMethod(method string) bool {
	return method == TaskHistory || method == HistoryInputRead
}

func decodeTaskHistoryParams(o object) (TaskHistoryParams, error) {
	var p TaskHistoryParams
	var admission, before, after *wireSequence
	if o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "task_id": &p.TaskID,
		"head_seq": (*wireSequence)(&p.HeadSeq),
	}, map[string]any{
		"admission_seq": &admission, "before_seq": &before, "after_seq": &after,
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
	if p, ok := params.(TaskHistoryParams); ok {
		p.ModelFallbackNotice = slices.Contains(c.capabilities, ModelFallbackNotice)
		p.ProfileModelCandidates = c.profileCandidates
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
