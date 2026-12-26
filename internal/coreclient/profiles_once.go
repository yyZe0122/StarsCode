package coreclient

import (
	"context"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// ProfileReceipt retains just enough information to check one original write.
// The request body (including the prompt or user input) is never replayed.
type ProfileReceipt struct {
	query   localipc.GetCommandReceiptParams
	mode    localipc.Mode
	want    localipc.ProfileWriteReceipt
	Written localipc.ProfileWriteReceipt
	Started localipc.StartTurnResult
}

func (r ProfileReceipt) Query() localipc.GetCommandReceiptParams { return r.query }

func (c *Client) ProfileSaveOnce(ctx context.Context, p localipc.ProfileSaveParams) (ProfileReceipt, error) {
	ref, err := p.Profile.Ref(p.Scope)
	if err != nil || ref.ProfileID != p.ProfileID {
		return ProfileReceipt{}, localipc.Error{Code: "profile_invalid"}
	}
	return c.submitProfile(ctx, localipc.ProfileSave, p, localipc.ProfileWriteReceipt{
		Scope: p.Scope, ProfileID: p.ProfileID, State: p.Profile.State, Revision: ref.Revision,
	})
}

// An archive receipt must identify the archived version of this exact file.
func (c *Client) ProfileArchiveOnce(ctx context.Context, p localipc.ProfileArchiveParams, current agentprofile.ProfileV1) (ProfileReceipt, error) {
	ref, err := current.Ref(p.Scope)
	if err != nil || ref.ProfileID != p.ProfileID || ref.Revision != p.ExpectedRevision {
		return ProfileReceipt{}, localipc.Error{Code: "profile_conflict"}
	}
	current.State = agentprofile.Archived
	ref, err = current.Ref(p.Scope)
	if err != nil {
		return ProfileReceipt{}, localipc.Error{Code: "profile_invalid"}
	}
	return c.submitProfile(ctx, localipc.ProfileArchive, p, localipc.ProfileWriteReceipt{
		Scope: p.Scope, ProfileID: p.ProfileID, State: current.State, Revision: ref.Revision,
	})
}

func (c *Client) ProfileDeleteOnce(ctx context.Context, p localipc.ProfileDeleteParams) (ProfileReceipt, error) {
	return c.submitProfile(ctx, localipc.ProfileDelete, p, localipc.ProfileWriteReceipt{
		Scope: p.Scope, ProfileID: p.ProfileID, Revision: localipc.ProfileAbsent,
	})
}

// StartProfileOnce is exclusively for a new, text-only conversation.
func (c *Client) StartProfileOnce(ctx context.Context, p localipc.StartTurnParams) (ProfileReceipt, error) {
	if p.ProfileRef == nil || !p.ProfileRef.Valid() || p.SessionID != nil || p.Handoff != nil || p.HasAttachments() || p.PermissionTier != nil {
		return ProfileReceipt{}, localipc.Error{Code: "invalid_selection"}
	}
	return c.submitProfile(ctx, "start_turn", p, localipc.ProfileWriteReceipt{})
}

func (c *Client) submitProfile(ctx context.Context, method string, params any, want localipc.ProfileWriteReceipt) (ProfileReceipt, error) {
	ack := c.Negotiated()
	if !ack.Allows(method) || !ack.Supports(localipc.GroupProfiles) {
		return ProfileReceipt{}, localipc.Error{Code: localipc.CodeUnsupportedCommand}
	}
	id := newID()
	r := ProfileReceipt{mode: ack.Mode, want: want, query: localipc.GetCommandReceiptParams{
		OriginInstance: ack.InstanceID, Method: method, RequestID: id,
	}}
	reply := c.exchange(ctx, id, method, params)
	if reply.err != nil && !reply.unknown {
		// Failure before entering Send has no side effect. An untyped write
		// error after entering Send may still have delivered the entire frame.
		if reply.at.client != nil || reply.err == context.Canceled || reply.err == context.DeadlineExceeded ||
			reply.err == (localipc.Error{RequestID: id, Code: localipc.CodeUnsupportedCommand}) {
			return ProfileReceipt{}, profileUseError(reply.err)
		}
		if _, err := localipc.EncodeFrame(localipc.Request{InstanceID: ack.InstanceID, RequestID: id, Method: method, Params: params}); err != nil {
			return ProfileReceipt{}, localipc.Error{Code: "invalid_input"}
		}
	}
	return r.outcome(reply.frame)
}

// CheckProfileReceipt can query a persistent replacement Core. The lookup
// always names the original instance and method, regardless of who serves it.
func (c *Client) CheckProfileReceipt(ctx context.Context, r ProfileReceipt) (ProfileReceipt, error) {
	ack := c.Negotiated()
	if r.query.RequestID == "" || ack.Mode != r.mode || !ack.Supports(localipc.GroupProfiles) ||
		!ack.Allows(localipc.GetCommandReceipt) || !ack.Allows(r.query.Method) ||
		ack.Mode == localipc.ModeEphemeral && ack.InstanceID != r.query.OriginInstance {
		return r.outcome(nil)
	}
	return r.outcome(c.receiptFrame(ctx, r.query))
}

func (r ProfileReceipt) outcome(frame localipc.Frame) (ProfileReceipt, error) {
	id, method := r.query.RequestID, r.query.Method
	switch f := frame.(type) {
	case localipc.Result:
		if f.RequestID == id {
			if method == "start_turn" {
				if v, ok := f.Value.(localipc.StartTurnResult); ok && handoffRunID.MatchString(v.TreeID) && handoffRunID.MatchString(v.RunID) &&
					(r.Started.TreeID == "" || r.Started == v) {
					r.Started = v
					return r, nil
				}
			} else if v, ok := f.Value.(localipc.ProfileWriteResult); ok && v.ProfileWrite == r.want {
				r.Written = v.ProfileWrite
				return r, nil
			}
		}
	case localipc.Error:
		if f.RequestID == id && r.Started.TreeID == "" && r.Written.ProfileID == "" && !uncertainHandoff(f.Code) && f.Diagnostic == nil &&
			slices.Contains(localipc.Methods[method].Errors, f.Code) {
			return r, localipc.Error{RequestID: id, Code: f.Code}
		}
	}
	return r, localipc.Error{RequestID: id, Code: localipc.CodeRunUnresolved}
}
