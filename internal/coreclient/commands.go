package coreclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Status returns the status and the position of its reply in the stream.
// The position is also available for command errors.
func (c *Client) Status(ctx context.Context, params localipc.RunParams) (localipc.StatusResult, Receipt, error) {
	return query[localipc.StatusResult](ctx, c, "status", params)
}

func (c *Client) GetCommandReceipt(ctx context.Context, p localipc.GetCommandReceiptParams) (localipc.GetCommandReceiptResult, error) {
	v, _, err := query[localipc.GetCommandReceiptResult](ctx, c, localipc.GetCommandReceipt, p)
	if err == nil {
		err = v.CommandReceipt.ValidateFor(p.RequestID)
	}
	return v, err
}

// GetCommandReceipt checks the original request ID and size. Only pass a
// complete base frame to the method-specific result check.
func (c *Client) receiptFrame(ctx context.Context, p localipc.GetCommandReceiptParams) localipc.Frame {
	result, err := c.GetCommandReceipt(ctx, p)
	r := result.CommandReceipt
	if err != nil || r.State != "done" {
		return nil
	}
	header := binary.BigEndian.AppendUint32(nil, uint32(len(r.Reply)))
	frame, err := localipc.ReadFrame(bytes.NewReader(append(header, r.Reply...)))
	if err != nil {
		return nil
	}
	return frame
}

func (c *Client) LatestRoot(ctx context.Context, params localipc.LatestRootParams) (localipc.LatestRootResult, error) {
	value, _, err := query[localipc.LatestRootResult](ctx, c, localipc.LatestRoot, params)
	return value, err
}

func (c *Client) RootView(ctx context.Context, params localipc.RootViewParams) (localipc.RootViewResult, error) {
	value, _, err := query[localipc.RootViewResult](ctx, c, localipc.RootView, params)
	return value, err
}

func (c *Client) ListRoots(ctx context.Context, params localipc.ListRootsParams) (localipc.ListRootsResult, error) {
	value, _, err := query[localipc.ListRootsResult](ctx, c, localipc.ListRoots, params)
	return value, err
}

func (c *Client) RootHistory(ctx context.Context, params localipc.RootHistoryParams) (localipc.RootHistoryResult, error) {
	params.Steering = c.Negotiated().Supports(localipc.GroupCore)
	params.ModelFallbackNotice = c.Negotiated().Supports(localipc.GroupCore)
	params.ProfileModelCandidates = c.Negotiated().Supports(localipc.GroupProfiles)
	params.ToolCalls = c.ToolCallsNegotiated()
	value, _, err := query[localipc.RootHistoryResult](ctx, c, localipc.RootHistory, params)
	if err == nil && !value.Matches(params) {
		return localipc.RootHistoryResult{}, localipc.Error{Code: "protocol_error"}
	}
	if params.IncludeInput || params.IncludeMedia || params.ProfileModelCandidates || params.Steering {
		return value, historyError(err)
	}
	return value, err
}

func (c *Client) TurnRules(ctx context.Context, params localipc.TurnRulesParams) (localipc.TurnRulesResult, error) {
	value, _, err := query[localipc.TurnRulesResult](ctx, c, localipc.TurnRules, params)
	return value, err
}

func (c *Client) GetInteraction(ctx context.Context, params localipc.InteractionParams) (localipc.InteractionResult, error) {
	value, _, err := query[localipc.InteractionResult](ctx, c, localipc.GetInteraction, params)
	if err != nil && (params.Kind == localipc.QuestionKind || slices.Contains(c.Negotiated().Capabilities, localipc.GroupMedia)) {
		err = profileUseError(err)
	}
	return value, err
}

func (c *Client) PrepareHandoff(ctx context.Context, params localipc.PrepareHandoffParams) (localipc.PrepareHandoffResult, error) {
	value, _, err := query[localipc.PrepareHandoffResult](ctx, c, localipc.PrepareHandoff, params)
	if params.Context != nil {
		err = sharedContextError(err)
	}
	return value, err
}

func (c *Client) GetTurnHandoff(ctx context.Context, params localipc.RunParams) (localipc.TurnHandoffResult, error) {
	value, _, err := query[localipc.TurnHandoffResult](ctx, c, localipc.GetTurnHandoff, params)
	if c.Negotiated().Supports(localipc.GroupCore) {
		err = sharedContextError(err)
	}
	return value, err
}

func (c *Client) ReadSharedContext(ctx context.Context, p localipc.ReadSharedContextParams) (localipc.ReadSharedContextResult, error) {
	v, _, err := query[localipc.ReadSharedContextResult](ctx, c, localipc.ReadSharedContext, p)
	if err == nil && !v.Matches(p) {
		return localipc.ReadSharedContextResult{}, localipc.Error{Code: "protocol_error"}
	}
	return v, sharedContextError(err)
}

func (c *Client) UpdateSharedContext(ctx context.Context, p localipc.UpdateSharedContextParams) (*Client, error) {
	_, next, err := write[localipc.Empty](ctx, c, localipc.UpdateSharedContext, p)
	return next, sharedContextError(err)
}

func sharedContextError(err error) error {
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return err
	}
	problem, _ := err.(localipc.Error)
	return localipc.SafeSharedContextError(problem)
}

func query[T any](ctx context.Context, c *Client, method string, params any) (T, Receipt, error) {
	reply := c.exchange(ctx, newID(), method, params)
	value, err := commandResult[T](method, reply)
	return value, reply.at, err
}

func commandResult[T any](method string, reply commandReply) (T, error) {
	var zero T
	if reply.err != nil {
		return zero, reply.err
	}
	switch frame := reply.frame.(type) {
	case localipc.Error:
		return zero, frame
	case localipc.Result:
		if value, ok := frame.Value.(T); ok {
			return value, nil
		}
		return zero, localipc.Error{RequestID: frame.RequestID, Code: "protocol_error", Detail: fmt.Sprintf("%s receipt has result type %T", method, frame.Value)}
	default:
		panic("coreclient: command completed without a reply or error")
	}
}

// StartTurn returns the client carrying the receipt. After recovery the
// returned client owns the new connection and can follow the run immediately.
func (c *Client) StartTurn(ctx context.Context, params localipc.StartTurnParams) (localipc.StartTurnResult, *Client, error) {
	started, next, _, err := c.StartTurnChecked(ctx, params, nil)
	return started, next, err
}

// StartTurnChecked also compares a recovered handoff with the caller's preview.
// Keep the returned check for every subsequent lookup of an unresolved start.
func (c *Client) StartTurnChecked(ctx context.Context, params localipc.StartTurnParams, matches func(*localipc.TurnHandoffRecord) bool) (localipc.StartTurnResult, *Client, *HandoffCheck, error) {
	params.SessionID = copyOptional(params.SessionID)
	params.Driver = copyOptional(params.Driver)
	params.Provider = copyOptional(params.Provider)
	params.Model = copyOptional(params.Model)
	params.Effort = copyOptional(params.Effort)
	params.Mode = copyOptional(params.Mode)
	params.Role = copyOptional(params.Role)
	params.TimeoutMS = copyOptional(params.TimeoutMS)
	params.Handoff = copyOptional(params.Handoff)
	if h := params.Handoff; h != nil && h.Context != nil {
		h.Context = copyOptional(h.Context)
		h.Context.Include = slices.Clone(h.Context.Include)
		h.Context.Exclude = slices.Clone(h.Context.Exclude)
	}
	params.ProfileRef = copyOptional(params.ProfileRef)
	params.Attachments = copyOptional(params.Attachments)
	check := c.handoffCheck(params)
	v, next, err := writeChecked[localipc.StartTurnResult](ctx, c, "start_turn", params, check, matches)
	ack := c.Negotiated()
	if e, ok := err.(localipc.Error); ok && e.Code == localipc.CodeResumeUnavailable &&
		(!c.handoff || params.SessionID == nil || params.Handoff != nil || params.ProfileRef != nil || params.HasAttachments()) {
		return v, nil, check, localipc.Error{RequestID: e.RequestID, Code: localipc.CodeRunUnresolved}
	}
	if params.Handoff != nil && params.Handoff.Context != nil {
		err = sharedContextError(err)
	} else if params.ProfileRef != nil || params.NeedsMediaPrivacy(ack.Supports(localipc.GroupMedia), ack.Supports(localipc.GroupMedia)) {
		err = profileUseError(err)
	}
	return v, next, check, err
}

func (c *Client) SteerTurn(ctx context.Context, p localipc.SteerTurnParams) (localipc.SteerTurnResult, *Client, error) {
	result, next, err := write[localipc.SteerTurnResult](ctx, c, localipc.SteerTurn, p)
	return result, next, steeringError(err)
}

func (c *Client) WithdrawSteer(ctx context.Context, p localipc.WithdrawSteerParams) (*Client, error) {
	_, next, err := write[localipc.Empty](ctx, c, localipc.WithdrawSteer, p)
	return next, steeringError(err)
}

func (c *Client) GetTurnSteers(ctx context.Context, p localipc.GetTurnSteersParams) (localipc.TurnSteersResult, error) {
	value, _, err := query[localipc.TurnSteersResult](ctx, c, localipc.GetTurnSteers, p)
	return value, historyError(err)
}

func steeringError(err error) error {
	if e, ok := err.(localipc.Error); ok {
		switch e.Code {
		case "session_archived", "steer_stale", "steer_full", "steer_not_withdrawable", "invalid_input", "request_id_conflict", "idempotency_full":
			return localipc.Error{RequestID: e.RequestID, Code: e.Code}
		}
	}
	return historyError(err)
}

// CancelRun returns the client carrying the successful receipt.
func (c *Client) CancelRun(ctx context.Context, params localipc.RunParams) (*Client, error) {
	_, next, err := write[localipc.Empty](ctx, c, "cancel_run", params)
	return next, err
}

// CancelTask requests cancellation of one task admission. A successful receipt
// confirms acceptance. Committed events determine the final state.
func (c *Client) CancelTask(ctx context.Context, params localipc.CancelTaskParams) (*Client, error) {
	_, next, err := write[localipc.Empty](ctx, c, localipc.CancelTask, params)
	switch err {
	case nil, context.Canceled, context.DeadlineExceeded, net.ErrClosed, ErrSlowConsumer:
		return next, err
	}
	// Keep only the request ID and stable codes. Transport and peer diagnostics
	// can include the workspace or other private request data.
	problem, _ := err.(localipc.Error)
	switch problem.Code {
	case "session_archived", "not_found", "invalid_workspace", "core_closing", "storage_error",
		"protocol_error", "unsupported_command", "instance_changed", "run_unresolved",
		"request_id_conflict", "idempotency_full", "receipt_too_large", "invalid_result":
	default:
		problem.Code = "command_failed"
	}
	return nil, localipc.Error{RequestID: problem.RequestID, Code: problem.Code}
}

// AnswerApproval returns the client carrying the successful receipt.
func (c *Client) AnswerApproval(ctx context.Context, params localipc.ApprovalParams) (*Client, error) {
	_, next, err := write[localipc.Empty](ctx, c, "answer_approval", params)
	return next, err
}

// AnswerQuestion returns the client carrying the successful receipt.
func (c *Client) AnswerQuestion(ctx context.Context, params localipc.QuestionParams) (*Client, error) {
	params.Answers = slices.Clone(params.Answers)
	_, next, err := write[localipc.Empty](ctx, c, "answer_question", params)
	return next, err
}

func copyOptional[T any](p *T) *T {
	if p == nil {
		return nil
	}
	return new(*p)
}

func write[T any](ctx context.Context, c *Client, method string, params any) (T, *Client, error) {
	return writeChecked[T](ctx, c, method, params, nil, nil)
}

func writeChecked[T any](ctx context.Context, c *Client, method string, params any, check *HandoffCheck, matches func(*localipc.TurnHandoffRecord) bool) (T, *Client, error) {
	var zero T
	id := newID()
	if check != nil {
		check.requestID = id
	}
	reply := c.exchange(ctx, id, method, params)
	turn, starting := params.(localipc.StartTurnParams)
	if !reply.unknown {
		value, err := commandResult[T](method, reply)
		if turn.Handoff != nil {
			started, _ := any(value).(localipc.StartTurnResult)
			e, _ := err.(localipc.Error)
			if err == nil && (turn.SessionID == nil || started.TreeID != *turn.SessionID || !handoffRunID.MatchString(started.RunID)) ||
				uncertainHandoff(e.Code) {
				return zero, nil, localipc.Error{RequestID: id, Code: localipc.CodeRunUnresolved}
			}
		}
		if err != nil {
			return zero, nil, err
		}
		return value, c, nil
	}
	if question, ok := params.(localipc.QuestionParams); method == localipc.WorkflowSupplement || ok && question.Answers != nil {
		// Group answers and supplements are sent once. Recovery must query
		// the original receipt without sending the text again.
		return zero, nil, localipc.Error{RequestID: id, Code: "run_unresolved"}
	}
	before := c.Negotiated()
	videoUpload := method == localipc.MediaUploadBegin || method == localipc.MediaUploadChunk || method == localipc.MediaUploadCommit
	shared := method == localipc.UpdateSharedContext || turn.Handoff != nil
	privateWrite := method == localipc.RewindApply || method == localipc.WorkflowGateAnswer || shared || videoUpload || method == localipc.MediaUpload || method == localipc.MediaExport ||
		starting && (turn.ProfileRef != nil || turn.NeedsMediaPrivacy(before.Supports(localipc.GroupMedia), before.Supports(localipc.GroupMedia))) ||
		method == localipc.SteerTurn || method == localipc.WithdrawSteer || method == localipc.CancelTask || method == localipc.RenameRoot || method == localipc.DeleteRoot ||
		method == localipc.SetRootArchived || method == localipc.SetRootPinned || method == localipc.ResolveRootRun ||
		method == localipc.ProfileSave || method == localipc.ProfileArchive || method == localipc.ProfileDelete ||
		method == localipc.WorkflowSave || method == localipc.WorkflowArchive || method == localipc.WorkflowDelete || method == localipc.WorkflowStart ||
		method == localipc.WorkflowDecide || method == localipc.WorkflowResolveRun ||
		method == localipc.ConfigInit || method == localipc.ConfigApply || method == localipc.CredentialSet || method == localipc.CredentialDelete
	unresolved := func(reason string) (T, *Client, error) {
		if privateWrite {
			// A transport may include request data in its error text.
			return zero, nil, localipc.Error{RequestID: id, Code: "run_unresolved"}
		}
		return zero, nil, localipc.Error{RequestID: id, Code: "run_unresolved", Detail: method + " result is unknown: " + reason}
	}
	if c.redial == nil || !transportError(reply.err) || ctx.Err() != nil || c.ctx.Err() != nil || c.discarded.Err() != nil {
		return unresolved(reply.err.Error())
	}
	_ = c.shutdown(reply.err, false)
	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopLifetime := context.AfterFunc(c.ctx, cancel)
	defer stopLifetime()
	stopDiscard := context.AfterFunc(c.discarded, cancel)
	defer stopDiscard()
	if dialCtx.Err() != nil || c.ctx.Err() != nil || c.discarded.Err() != nil {
		return unresolved(reply.err.Error())
	}
	next, err := c.Reconnect(dialCtx, c.redial)
	if err != nil {
		return unresolved(err.Error())
	}
	after := next.Negotiated()
	if after.InstanceID != before.InstanceID {
		_ = next.Close()
		if privateWrite && !starting && !shared {
			return zero, nil, localipc.Error{RequestID: id, Code: "instance_changed"}
		}
		return unresolved("the Core instance changed")
	}
	// Even plain text can authorize drawing or replay video. Neither
	// permission may change while recovering a start receipt.
	if shared && !after.Supports(localipc.GroupCore) || (starting || method == localipc.SteerTurn) && before.Supports(localipc.GroupCore) != after.Supports(localipc.GroupCore) {
		_ = next.Close()
		return unresolved("shared context capability changed")
	}
	if starting && turn.SessionID != nil && c.handoff != next.handoff {
		_ = next.Close()
		return unresolved("continuation capabilities changed")
	}
	if method == localipc.SteerTurn && (before.Supports(localipc.GroupMedia) != after.Supports(localipc.GroupMedia) ||
		before.Supports(localipc.GroupProfiles) != after.Supports(localipc.GroupProfiles) || before.SupportsAntigravity() != after.SupportsAntigravity()) {
		_ = next.Close()
		return unresolved("steering capabilities changed")
	}
	if (starting || method == localipc.WorkflowStart) && before.Supports(localipc.GroupMedia) != after.Supports(localipc.GroupMedia) {
		_ = next.Close()
		return unresolved("media capabilities changed")
	}
	mayUseCandidates := turn.MayUseProfileCandidates() || starting && before.Supports(localipc.GroupMedia)
	profileCandidates := mayUseCandidates && before.Supports(localipc.GroupProfiles)
	if (turn.MayUseAntigravity() || profileCandidates) && before.SupportsAntigravity() != after.SupportsAntigravity() {
		_ = next.Close()
		return unresolved("official login capability changed")
	}
	decision, deciding := params.(localipc.WorkflowDecideParams)
	if (mayUseCandidates || method == localipc.WorkflowStart || deciding && decision.Action != "terminate") &&
		before.Supports(localipc.GroupProfiles) != after.Supports(localipc.GroupProfiles) {
		_ = next.Close()
		return unresolved("profile model capability changed")
	}
	// Check the old connection before replay even if its cancellation callback
	// has not run yet.
	if c.discarded.Err() != nil {
		cancel()
	}
	if turn.Handoff != nil {
		started, record, err := next.CheckHandoffStart(dialCtx, check)
		if err != nil {
			_ = next.Close()
			return zero, nil, err
		}
		if matches != nil && !matches(record) {
			_ = next.Close()
			return unresolved("handoff receipt conflicts with the preview")
		}
		reply = commandReply{frame: localipc.Result{RequestID: id, Value: started}}
	} else {
		reply = next.exchange(dialCtx, id, method, params)
	}
	value, err := commandResult[T](method, reply)
	if err == nil {
		return value, next, nil
	}
	_ = next.Close()
	if reply.frame == nil {
		return unresolved(err.Error())
	}
	return zero, nil, err
}

func newID() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
