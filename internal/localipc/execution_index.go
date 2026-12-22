package localipc

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type profileUsageHost interface {
	ProfileUsage(context.Context, ProfileUsageParams) (UsagePage, error)
}

type workflowRunsHost interface {
	ListWorkflowRuns(context.Context, ListWorkflowRunsParams) (WorkflowRunsPage, error)
	ListWorkflowSessions(context.Context, ListWorkflowSessionsParams) (WorkflowSessionsPage, error)
}

func decodeListWorkflowRunsParams(o object) (ListWorkflowRunsParams, error) {
	p := ListWorkflowRunsParams{Limit: WorkspaceIndexLimit}
	if o.decode(map[string]any{"workspace": (*unicodeText)(&p.Workspace)}, map[string]any{
		"after_id": &p.AfterID, "limit": &p.Limit,
	}) != nil || p.Workspace == "" || p.Limit < 1 || p.Limit > WorkspaceIndexLimit ||
		o["after_id"] != nil && !hexIDPattern.MatchString(p.AfterID) {
		return ListWorkflowRunsParams{}, errIndexParams
	}
	return p, nil
}

func executionIndexMethod(method string) bool {
	return method == ModelUsage || method == ProfileUsage || method == ListWorkflowRuns || method == ListWorkflowSessions
}

// SafeIndexError strips peer diagnostics and unrecognized codes from index replies.
func SafeIndexError(problem Error) Error {
	switch problem.Code {
	case "unsupported_command", "instance_changed", "protocol_error", "invalid_workspace",
		"core_closing", "storage_error", "invalid_result", "receipt_too_large":
	default:
		problem.Code = "command_failed"
	}
	return Error{RequestID: problem.RequestID, Code: problem.Code}
}

func decodeProfileUsageParams(o object) (ProfileUsageParams, error) {
	p := ProfileUsageParams{Limit: WorkspaceIndexLimit}
	if o.decode(nil, map[string]any{"after_id": &p.AfterID, "limit": &p.Limit}) != nil ||
		p.Limit < 1 || p.Limit > WorkspaceIndexLimit || o["after_id"] != nil && !hexIDPattern.MatchString(p.AfterID) {
		return ProfileUsageParams{}, errIndexParams
	}
	return p, nil
}

func (u *ProfileUsageSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"kind": &u.Kind, "scope": &u.Scope, "profile_id": (*unicodeText)(&u.ProfileID),
		"calls": (*wireSequence)(&u.Calls), "reported_calls": (*wireSequence)(&u.ReportedCalls),
	}, map[string]any{"workspace_key": &u.WorkspaceKey, "total_tokens": (*wireSequence)(&u.TotalTokens)}) != nil ||
		u.Kind != agentprofile.Star && u.Kind != agentprofile.Planet || !u.Scope.Valid() || !driver.ValidProfileID(u.ProfileID) ||
		(u.Scope != driver.GlobalScope) != (o["workspace_key"] != nil) || o["workspace_key"] != nil && !workspaceKeyPattern.MatchString(u.WorkspaceKey) ||
		u.Calls == 0 || u.ReportedCalls > u.Calls || (u.ReportedCalls > 0) != (o["total_tokens"] != nil) || u.TotalTokens < u.ReportedCalls {
		return errIndexPage
	}
	return nil
}

func (n *WorkflowCurrent) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"node_id": (*unicodeText)(&n.NodeID), "status": &n.Status, "attempt_no": &n.AttemptNo,
		"task_id": &n.TaskID, "run_id": &n.RunID, "admission_seq": (*wireSequence)(&n.AdmissionSeq),
	}, nil) != nil || !driver.ValidProfileID(n.NodeID) || !hexIDPattern.MatchString(n.TaskID) || n.AdmissionSeq == 0 ||
		!(n.Status == workflow.NodeRunning && n.AttemptNo > 0 && n.AttemptNo <= 1024 ||
			n.Status == workflow.NodeWaiting && n.AttemptNo == 0) {
		return errIndexPage
	}
	return nil
}

func (r *WorkflowRun) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"tree_id": &r.TreeID, "head_seq": (*wireSequence)(&r.HeadSeq), "state_seq": (*wireSequence)(&r.StateSeq),
		"updated_at": &r.UpdatedAt, "workflow_ref": &r.WorkflowRef, "last_run_id": &r.LastRunID, "state": &r.State,
		"interaction_pending": &r.InteractionPending,
	}, map[string]any{"pending": &r.Pending, "current": &r.Current}) != nil ||
		!hexIDPattern.MatchString(r.TreeID) || !hexIDPattern.MatchString(r.LastRunID) || !validTimestamp(r.UpdatedAt) ||
		r.StateSeq == 0 || r.StateSeq > r.HeadSeq || r.State.TotalAttempts == 0 {
		return errIndexPage
	}
	active := r.State.RunID != ""
	if active && r.State.RunID != r.LastRunID || active != (r.Current != nil) ||
		r.InteractionPending && (!active || r.Pending != nil) ||
		!active && r.State.InFlight != "" || (r.State.Completed || r.State.Terminated) && (active || r.Pending != nil) {
		return errIndexPage
	}
	if p := r.Pending; p != nil && (p.RunID != r.LastRunID || p.ReviewSeq > r.StateSeq || (p.Kind == "lost_run") != active) {
		return errIndexPage
	}
	if n := r.Current; n != nil && (n.RunID != r.LastRunID || n.AdmissionSeq > r.StateSeq || n.AttemptNo > r.State.TotalAttempts-r.State.FollowupAttempts ||
		r.State.InFlight != "" && n.NodeID != r.State.InFlight || r.State.InFlight == "" && n.Status == workflow.NodeWaiting ||
		(r.State.InFlight == "" || n.Status == workflow.NodeWaiting) != (n.TaskID == r.TreeID)) {
		return errIndexPage
	}
	return nil
}

func decodeExecutionIndexResult(o object) (any, error) {
	var next string
	var partial bool
	if o.take("partial", &partial) != nil {
		return nil, errIndexPage
	}
	if o["next_after_id"] != nil && (o.take("next_after_id", &next) != nil || (o["model_usage"] == nil && !hexIDPattern.MatchString(next) || o["model_usage"] != nil && !modelCursor.MatchString(next))) {
		return nil, errIndexPage
	}
	if o["model_usage"] != nil {
		return decodeModelPage(o, partial, next)
	}
	if o["workflow_sessions"] != nil {
		page := WorkflowSessionsPage{Partial: partial, NextAfterID: next}
		if o.decode(map[string]any{"workflow_sessions": &page.WorkflowSessions}, nil) != nil {
			return nil, errIndexPage
		}
		return page, page.validate()
	}
	if o["usage"] != nil {
		usage := UsagePage{Partial: partial, NextAfterID: next}
		if o.decode(map[string]any{"usage": &usage.Usage}, nil) != nil {
			return nil, errIndexPage
		}
		seen := make(map[ProfileUsageKey]bool)
		for _, row := range usage.Usage {
			if seen[row.ProfileUsageKey] {
				return nil, errIndexPage
			}
			seen[row.ProfileUsageKey] = true
		}
		return usage, nil
	}
	runs := WorkflowRunsPage{Partial: partial, NextAfterID: next}
	if o.decode(map[string]any{"runs": &runs.Runs}, nil) != nil {
		return nil, errIndexPage
	}
	var last string
	for _, r := range runs.Runs {
		if r.TreeID <= last {
			return nil, errIndexPage
		}
		last = r.TreeID
	}
	if len(runs.Runs) > WorkspaceIndexLimit || next != "" && next < last {
		return nil, errIndexPage
	}
	return runs, nil
}

// Keep the requested window for reply matching, never the workspace path.
type executionIndexReply struct {
	filter              ModelUsageParams
	method, after, view string
	limit               int
	includeModel        bool
}

func (p ProfileUsageParams) indexReply() executionIndexReply {
	return executionIndexReply{method: ProfileUsage, after: p.AfterID, limit: cmp.Or(p.Limit, WorkspaceIndexLimit)}
}

func (p ListWorkflowRunsParams) indexReply() executionIndexReply {
	return executionIndexReply{method: ListWorkflowRuns, after: p.AfterID, limit: cmp.Or(p.Limit, WorkspaceIndexLimit)}
}

func (want executionIndexReply) matches(value any) bool {
	switch v := value.(type) {
	case ModelUsagePage:
		return want.method == ModelUsage && (v.NextAfterID == "" || v.NextAfterID > want.after) &&
			!slices.ContainsFunc(v.ModelUsage, func(r ModelUsageSummary) bool { return !want.filter.Matches(r.ModelUsageKey) }) &&
			!slices.ContainsFunc(v.WorkspaceKeys, func(key string) bool { return want.filter.WorkspaceID != "" && key != want.filter.WorkspaceID })
	case UsagePage:
		return want.method == ProfileUsage && len(v.Usage) <= want.limit*providerconfig.MaxTaskTreeNodes &&
			(v.NextAfterID == "" || v.NextAfterID > want.after)
	case WorkflowRunsPage:
		return want.method == ListWorkflowRuns && len(v.Runs) <= want.limit && (len(v.Runs) == 0 || v.Runs[0].TreeID > want.after) &&
			(v.NextAfterID == "" || v.NextAfterID > want.after)
	case WorkflowSessionsPage:
		rows := v.WorkflowSessions
		return want.method == ListWorkflowSessions && len(rows) <= want.limit &&
			(want.includeModel || !slices.ContainsFunc(rows, func(r WorkflowSessionSummary) bool { return r.ModelRef != "" })) &&
			(len(rows) == 0 || rows[0].TreeID > want.after && rows[0].View() == want.view)
	}
	return false
}

func (c *serverConn) dispatchExecutionIndex(ctx context.Context, req Request) error {
	if req.Params == ErrFrameSize {
		return ErrFrameSize
	}
	o, err := parseObject(req.Params.(json.RawMessage))
	if err != nil {
		return errIndexParams
	}
	params, err := decodeParams(req.Method, o, nil)
	if err != nil {
		return err
	}
	c.readCommand(req.RequestID, func() (any, error) {
		var value any
		var err error
		switch p := params.(type) {
		case ModelUsageParams:
			value, err = c.server.host.(modelUsageHost).ModelUsage(ctx, p)
		case ProfileUsageParams:
			value, err = c.server.host.(profileUsageHost).ProfileUsage(ctx, p)
		case ListWorkflowRunsParams:
			value, err = c.server.host.(workflowRunsHost).ListWorkflowRuns(ctx, p)
		case ListWorkflowSessionsParams:
			page, e := c.server.host.(workflowRunsHost).ListWorkflowSessions(ctx, p)
			if e == CommandError(CodeReceiptTooLarge) {
				return nil, e
			}
			if e == nil && !page.matchesConnection(c.ack) {
				return nil, CommandError("invalid_result")
			}
			value, err = page, e
		}
		if err == nil && !params.(interface{ indexReply() executionIndexReply }).indexReply().matches(value) {
			return nil, CommandError("invalid_result")
		}
		return value, workspaceIndexError(err)
	})
	return nil
}
