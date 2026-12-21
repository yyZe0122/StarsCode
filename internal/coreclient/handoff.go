package coreclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// HandoffCheck freezes the origin and the confirmed scope without retaining
// any user text. A check can only read receipts, never issue a new turn.
type HandoffCheck struct {
	mu                          sync.Mutex
	requestID, runID            string
	origin                      localipc.HelloAck
	extension                   bool
	tree, driver, model, action string
	base                        int64
	size                        int
	digest, confirmation        string
}

func (c *Client) handoffCheck(p localipc.StartTurnParams) *HandoffCheck {
	h := p.Handoff
	if h == nil {
		return nil
	}
	if p.SessionID == nil || p.Driver == nil || p.Model == nil {
		return &HandoffCheck{}
	}
	return &HandoffCheck{
		origin: c.Negotiated(), extension: c.handoff,
		tree: *p.SessionID, driver: *p.Driver, model: *p.Model, action: h.Action,
		base: h.BaseSeq, size: len(h.Body), digest: fmt.Sprintf("%x", sha256.Sum256([]byte(h.Body))),
		confirmation: h.ConfirmationSHA256,
	}
}

var handoffRunID = regexp.MustCompile("^[0-9a-f]{32}$")

func uncertainHandoff(code string) bool {
	switch code {
	case "run_unresolved", "protocol_error", "instance_changed", "invalid_result",
		"request_id_conflict", "receipt_too_large", "storage_error", localipc.CodeResumeUnavailable:
		return true
	}
	return false
}

// CheckHandoffStart distinguishes acceptance from delivery. A matching pending
// handoff can be followed, but only an applied receipt changes the binding.
func (c *Client) CheckHandoffStart(ctx context.Context, want *HandoffCheck) (localipc.StartTurnResult, *localipc.TurnHandoffRecord, error) {
	var zero localipc.StartTurnResult
	id := want.requestID
	unknown := localipc.Error{RequestID: id, Code: localipc.CodeRunUnresolved}
	ack := c.Negotiated()
	if id == "" || ack.InstanceID != want.origin.InstanceID || ack.Mode != want.origin.Mode ||
		!slices.Equal(ack.Capabilities, want.origin.Capabilities) || c.handoff != want.extension || !want.mu.TryLock() {
		return zero, nil, unknown
	}
	defer want.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result, err := c.GetCommandReceipt(ctx, localipc.GetCommandReceiptParams{
		OriginInstance: want.origin.InstanceID, RequestID: id, Method: "start_turn",
	})
	r := result.CommandReceipt
	if err != nil || r.State != "done" {
		return zero, nil, unknown
	}
	// GetCommandReceipt already checked the original request ID and size.
	// Use the wire decoder again to distinguish a start result from other replies.
	header := binary.BigEndian.AppendUint32(nil, uint32(len(r.Reply)))
	frame, err := localipc.ReadFrame(bytes.NewReader(append(header, r.Reply...)))
	if err != nil {
		return zero, nil, unknown
	}
	if e, ok := frame.(localipc.Error); ok {
		if want.runID != "" || uncertainHandoff(e.Code) || e.Code == "not_found" || e.Code == "handoff_delivery_unconfirmed" ||
			!slices.Contains(localipc.Methods["start_turn"].Errors, e.Code) ||
			e.Code == "handoff_resume_unverified" && want.action != "resume" || e.Diagnostic != nil {
			return zero, nil, unknown
		}
		return zero, nil, localipc.Error{RequestID: id, Code: e.Code}
	}
	reply, ok := frame.(localipc.Result)
	started, valid := reply.Value.(localipc.StartTurnResult)
	if !ok || !valid || started.TreeID != want.tree || !handoffRunID.MatchString(started.RunID) {
		return zero, nil, unknown
	}
	// Acceptance survives a missing or conflicting detail, including a
	// mismatch with the caller's preview after this check returns.
	if want.runID == "" {
		want.runID = started.RunID
	} else if want.runID != started.RunID {
		return zero, nil, unknown
	}
	turn, err := c.GetTurnHandoff(ctx, localipc.RunParams{TreeID: want.tree, RunID: want.runID})
	h := turn.Handoff
	if err != nil || h == nil || h.BaseSeq != want.base || h.Bytes != want.size || h.SHA256 != want.digest ||
		h.ConfirmationSHA256 != want.confirmation || h.Target.Driver != want.driver || h.Target.Model != want.model ||
		h.Source.Selection.BackendRef != "" && h.Target.BackendRef == h.Source.Selection.BackendRef &&
			h.Target.Driver == h.Source.Selection.Driver && h.Target.Model == h.Source.Selection.Model ||
		h.State == localipc.HandoffUnconfirmed && (h.Reason == "handoff_delivery_unconfirmed" ||
			h.Reason == "" && (h.Import == nil || h.Import.Result != nil)) ||
		(want.action == "replace") != (h.Import != nil) ||
		(h.Reason == "handoff_resume_unverified" || h.Reason == "handoff_history_unverified") && want.action != "resume" {
		return zero, nil, unknown
	}
	return started, h, nil
}
