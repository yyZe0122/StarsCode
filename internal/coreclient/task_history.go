package coreclient

import (
	"context"
	"net"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// TaskHistory returns one page of the requested node's committed history.
func (c *Client) TaskHistory(ctx context.Context, p localipc.TaskHistoryParams) (localipc.TaskHistoryResult, error) {
	p.AllowWorkflows = c.Negotiated().Supports(localipc.GroupWorkflows)
	p.Steering = c.Negotiated().Supports(localipc.GroupCore)
	p.ModelFallbackNotice = c.Negotiated().Supports(localipc.GroupCore)
	p.ProfileModelCandidates = c.Negotiated().Supports(localipc.GroupProfiles)
	p.ToolCalls = c.ToolCallsNegotiated()
	result, _, err := query[localipc.TaskHistoryResult](ctx, c, localipc.TaskHistory, p)
	if err == nil && !result.Matches(p) {
		return localipc.TaskHistoryResult{}, localipc.Error{Code: "protocol_error"}
	}
	return result, historyError(err)
}

// HistoryInputRead returns the next UTF-8 chunk at the requested byte offset.
func (c *Client) HistoryInputRead(ctx context.Context, p localipc.HistoryInputReadParams) (localipc.HistoryInputReadResult, error) {
	result, _, err := query[localipc.HistoryInputReadResult](ctx, c, localipc.HistoryInputRead, p)
	if err == nil && !result.Matches(p) {
		return localipc.HistoryInputReadResult{}, localipc.Error{Code: "protocol_error"}
	}
	return result, historyError(err)
}

// ReadTaskNotebook returns only the current root binding's visible fragments.
func (c *Client) ReadTaskNotebook(ctx context.Context, p localipc.ReadTaskNotebookParams) (localipc.ReadTaskNotebookResult, error) {
	result, _, err := query[localipc.ReadTaskNotebookResult](ctx, c, localipc.ReadTaskNotebook, p)
	if err == nil && !result.Matches(p) {
		return localipc.ReadTaskNotebookResult{}, localipc.Error{Code: "protocol_error"}
	}
	if e, ok := err.(localipc.Error); ok && e.Code == "head_conflict" {
		return localipc.ReadTaskNotebookResult{}, localipc.Error{RequestID: e.RequestID, Code: e.Code}
	}
	return result, historyError(err)
}

// A peer diagnostic or a transport error can contain the original input.
func historyError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	}
	problem, _ := err.(localipc.Error)
	switch problem.Code {
	case "unsupported_command", "instance_changed", "protocol_error", "invalid_workspace",
		"not_found", "invalid_cursor", "unsupported_session", "run_unresolved",
		"core_closing", "storage_error", "invalid_result", "receipt_too_large":
	default:
		problem.Code = "command_failed"
	}
	return localipc.Error{RequestID: problem.RequestID, Code: problem.Code}
}
