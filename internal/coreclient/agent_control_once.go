package coreclient

import (
	"context"
	"slices"
	"sync/atomic"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// AgentControlReceipt can check the original command without retaining its
// input, answers, attachments or a reference to its connection.
type AgentControlReceipt struct {
	key                                 localipc.GetCommandReceiptParams
	mode                                localipc.Mode
	media, profiles, continuity, resume bool
	tree, run, scope                    string
	after, head                         int64
}

func (r AgentControlReceipt) Key() localipc.GetCommandReceiptParams { return r.key }

func (r AgentControlReceipt) NeedsMedia() bool { return r.media }

type AgentControlAttempt struct {
	client  *Client
	params  any
	receipt AgentControlReceipt
	sent    atomic.Bool
}

func (a *AgentControlAttempt) Receipt() AgentControlReceipt { return a.receipt }

// PrepareAgentControl pins a regular TUI command to the confirmed transport.
// Handoffs, group answers and profile starts have their own receipt flows.
func (c *Client) PrepareAgentControl(params any) (*AgentControlAttempt, error) {
	h := c.Negotiated()
	r := AgentControlReceipt{mode: h.Mode, key: localipc.GetCommandReceiptParams{OriginInstance: h.InstanceID, RequestID: newID()}}
	switch p := params.(type) {
	case localipc.StartTurnParams:
		if p.Handoff != nil || p.ProfileRef != nil || p.HasAttachments() && !h.Supports(localipc.GroupMedia) {
			return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
		}
		if p.ValidatePermissionTier() != nil {
			return nil, localipc.Error{Code: localipc.CodeInvalidSelection}
		}
		r.key.Method = "start_turn"
		r.media = h.Supports(localipc.GroupMedia)
		r.profiles = h.Supports(localipc.GroupProfiles) && (r.media || p.MayUseProfileCandidates())
		if p.SessionID != nil {
			r.tree = *p.SessionID
			r.continuity = c.handoff
			r.resume = c.handoff && !p.HasAttachments()
		}
		p.SessionID, p.Driver, p.Provider, p.Model = copyOptional(p.SessionID), copyOptional(p.Driver), copyOptional(p.Provider), copyOptional(p.Model)
		p.Effort, p.Mode, p.Role = copyOptional(p.Effort), copyOptional(p.Mode), copyOptional(p.Role)
		p.SystemPrompt, p.SubagentModel = copyOptional(p.SystemPrompt), copyOptional(p.SubagentModel)
		p.PermissionTier, p.SkipHistoryMedia, p.TimeoutMS = copyOptional(p.PermissionTier), copyOptional(p.SkipHistoryMedia), copyOptional(p.TimeoutMS)
		p.Attachments = copyOptional(p.Attachments)
		params = p
	case localipc.SteerTurnParams:
		r.key.Method, r.after = localipc.SteerTurn, max(p.StartSeq, p.BindingSeq)
		r.media, r.profiles = h.Supports(localipc.GroupMedia), h.Supports(localipc.GroupProfiles)
	case localipc.WithdrawSteerParams:
		r.key.Method = localipc.WithdrawSteer
	case localipc.CancelTaskParams:
		r.key.Method = localipc.CancelTask
	case localipc.RunParams:
		r.key.Method = "cancel_run"
	case localipc.ResolveRootRunParams:
		r.key.Method = localipc.ResolveRootRun
	case localipc.UpdateSharedContextParams:
		r.key.Method = localipc.UpdateSharedContext
	case localipc.CheckpointParams:
		r.key.Method = localipc.RewindApply
		r.tree, r.run, r.head, r.scope = p.TreeID, p.RunID, p.HeadSeq, p.Scope
	case localipc.ApprovalParams:
		r.key.Method = "answer_approval"
	case localipc.QuestionParams:
		if p.Answers != nil {
			return nil, localipc.Error{Code: localipc.CodeInvalidInput}
		}
		r.key.Method = "answer_question"
	default:
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	if !r.CanCheck(c) {
		return nil, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	req := localipc.Request{InstanceID: h.InstanceID, RequestID: r.key.RequestID, Method: r.key.Method, Params: params}
	if _, err := localipc.EncodeFrame(req); err != nil {
		return nil, localipc.Error{Code: localipc.CodeInvalidInput}
	}
	return &AgentControlAttempt{client: c, params: params, receipt: r}, nil
}

// A persistent Core can read a predecessor's receipt. The query still names
// the original instance. An ephemeral Core has no predecessor's ledger.
func (r AgentControlReceipt) CanCheck(c *Client) bool {
	h := c.Negotiated()
	return r.key.RequestID != "" && h.Mode == r.mode && h.Allows(r.key.Method) && h.Allows(localipc.GetCommandReceipt) &&
		(h.Mode != localipc.ModeEphemeral || h.InstanceID == r.key.OriginInstance) &&
		(!r.media || h.Supports(localipc.GroupMedia)) && (!r.profiles || h.Supports(localipc.GroupProfiles)) &&
		(!r.continuity || c.handoff)
}

// Validate the same method-specific result on the wire and in a stored receipt.
type AgentControlResult struct {
	Started localipc.StartTurnResult
	Rewind  localipc.CheckpointReply
}

func (a *AgentControlAttempt) WriteOnce(ctx context.Context) (AgentControlResult, error) {
	return a.receipt.outcome(a.writeFrameOnce(ctx))
}

// Upload and export steps share the same one-shot transport, but have
// different receipt payloads. Never keep the submitted bytes for a lookup.
func (a *AgentControlAttempt) writeFrameOnce(ctx context.Context) localipc.Frame {
	r := a.receipt
	if !a.sent.CompareAndSwap(false, true) {
		return nil
	}
	params := a.params
	a.params = nil
	reply := a.client.exchange(ctx, r.key.RequestID, r.key.Method, params)
	// A writer can fail after sending a complete frame. Only a cancellation
	// before Send or a queue failure proves no send.
	if reply.err != nil && !reply.unknown && (reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded) {
		return localipc.Error{RequestID: r.key.RequestID, Code: localipc.CodeCancelled}
	}
	return reply.frame
}

func (c *Client) CheckAgentControl(ctx context.Context, r AgentControlReceipt) (AgentControlResult, error) {
	if !r.CanCheck(c) {
		return r.outcome(nil)
	}
	return r.outcome(c.receiptFrame(ctx, r.key))
}

func (r AgentControlReceipt) outcome(frame localipc.Frame) (AgentControlResult, error) {
	id, method := r.key.RequestID, r.key.Method
	var zero AgentControlResult
	switch f := frame.(type) {
	case localipc.Result:
		if f.RequestID != id {
			break
		}
		switch method {
		case "start_turn":
			if v, ok := f.Value.(localipc.StartTurnResult); ok && handoffRunID.MatchString(v.TreeID) &&
				handoffRunID.MatchString(v.RunID) && (r.tree == "" || r.tree == v.TreeID) {
				return AgentControlResult{Started: v}, nil
			}
		case localipc.RewindApply:
			v, ok := f.Value.(localipc.CheckpointResult)
			p := v.Checkpoint
			if ok && p.Method == method && p.TreeID == r.tree && p.RunID == r.run && p.HeadSeq == r.head && p.Scope == r.scope {
				// A code publication can succeed while the audit append is
				// still uncertain. Preserve that warning and the original lock.
				if p.Status == "code_applied_log_unknown" {
					return AgentControlResult{Rewind: p}, localipc.Error{RequestID: id, Code: localipc.CodeRunUnresolved}
				}
				return AgentControlResult{Rewind: p}, nil
			}
		case localipc.SteerTurn:
			if v, ok := f.Value.(localipc.SteerTurnResult); ok && v.SteerID == id && v.QueuedSeq > r.after {
				return zero, nil
			}
		default:
			if _, ok := f.Value.(localipc.Empty); ok {
				return zero, nil
			}
		}
	case localipc.Error:
		if f.RequestID == id && f.Diagnostic == nil && slices.Contains(localipc.Methods[method].Errors, f.Code) &&
			(!uncertainHandoff(f.Code) || r.resume && f.Code == localipc.CodeResumeUnavailable) &&
			f.Code != localipc.CodeCommandFailed && (f.Code != localipc.CodeHandoffDeliveryUnconfirmed || method == localipc.RewindApply) &&
			!(f.Code == localipc.CodeNotFound && (method == "answer_question" || method == "answer_approval")) {
			rejection := localipc.Error{RequestID: id, Code: f.Code}
			// The plain chat composer can explain a live rejection. Stored
			// receipts, media writes and uncertain outcomes are detail-free.
			if method == "start_turn" && !r.media {
				rejection.Detail = f.Detail
			}
			return zero, rejection
		}
	}
	return zero, localipc.Error{RequestID: id, Code: localipc.CodeRunUnresolved}
}
