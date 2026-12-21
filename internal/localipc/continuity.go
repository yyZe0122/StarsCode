package localipc

import (
	"errors"
	"slices"
)

const HandoffCapabilitiesVersion = 1

var errContinuity = errors.New("localipc: invalid handoff capabilities")

func checkContinuityVersion(version int) error {
	if version != HandoffCapabilitiesVersion {
		return errContinuity
	}
	return nil
}

// Only the negotiated extension requires strict three-state capabilities.
// Older catalogs can carry conditions on an allowed item.
type continuityCapability Capability

func (c *continuityCapability) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*c = continuityCapability{}
	if err != nil || o.decode(map[string]any{"state": &c.State, "reason": &c.Reason}, map[string]any{"conditions": &c.Conditions}) != nil ||
		!tokenPattern.MatchString(c.Reason) {
		return errContinuity
	}
	switch c.State {
	case "allowed", "blocked":
		if c.Conditions != nil || (c.State == "allowed") != (c.Reason == "supported") {
			return errContinuity
		}
	case "conditional":
		if len(c.Conditions) != 1 || c.Conditions[0] != c.Reason {
			return errContinuity
		}
	default:
		return errContinuity
	}
	return nil
}

func (v *HandoffContinuity) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"resume":             (*continuityCapability)(&v.Resume),
		"progress_proof":     (*continuityCapability)(&v.ProgressProof),
		"structured_history": (*continuityCapability)(&v.StructuredHistory),
		"text_context":       (*continuityCapability)(&v.TextContext),
		"context_recall":     (*continuityCapability)(&v.ContextRecall),
		"delivery_receipt":   (*continuityCapability)(&v.DeliveryReceipt),
	}, nil) != nil {
		return errContinuity
	}
	return nil
}

func (c Capability) permits(blocked, conditional string) bool {
	return c.State == "allowed" || c.State == "blocked" && c.Reason == blocked ||
		c.State == "conditional" && c.Reason == conditional
}

func (v HandoffContinuity) valid(preview bool) bool {
	proof := v.ProgressProof
	recalled := v.ContextRecall
	return v.Resume.permits(CodeResumeUnavailable, "acp_resume_required") &&
		v.StructuredHistory.permits("structured_history_unsupported", "") &&
		v.TextContext.permits("text_context_unsupported", "acp_resume_required") &&
		v.DeliveryReceipt.permits("delivery_receipt_unsupported", "acp_resume_required") &&
		(proof.permits("progress_proof_unsupported", "") || preview &&
			(proof.State == "conditional" && proof.Reason == "progress_verification_required" ||
				proof.State == "blocked" && slices.Contains([]string{"resume_point_missing", "handoff_history_unverified", "handoff_resume_unverified", "context_withdrawn"}, proof.Reason))) &&
		(recalled.State == "blocked" && recalled.Reason == "context_recall_unsupported" ||
			preview && recalled.permits("recall_registration_required", "") ||
			!preview && recalled.State == "conditional" && recalled.Reason == "recall_registration_required")
}

// HandoffCapability summarizes the two capabilities used by a text transfer.
func (v HandoffContinuity) HandoffCapability(root Capability) Capability {
	if root.State == "blocked" {
		return root
	}
	if v.TextContext.State == "blocked" || v.DeliveryReceipt.State == "blocked" {
		return Capability{State: "blocked", Reason: "handoff_unsupported"}
	}
	if v.TextContext.State == "conditional" {
		return v.TextContext
	}
	return v.DeliveryReceipt
}

func (c Capability) same(other Capability) bool {
	return c.State == other.State && c.Reason == other.Reason && slices.Equal(c.Conditions, other.Conditions)
}

func (v *CatalogCapabilities) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	*v = CatalogCapabilities{}
	fields := map[string]any{
		"root": &v.Root, "plan": &v.Plan, "explore": &v.Explore, "child": &v.Child,
		"host_tasks": &v.HostTasks, "worktree": &v.Worktree, "web": &v.Web,
		"resume": &v.Resume, "handoff": &v.Handoff,
	}
	if o["continuity"] == nil {
		return o.decode(nil, fields)
	}
	fields["continuity"] = &v.Continuity
	fields["root"] = (*continuityCapability)(&v.Root)
	fields["resume"] = (*continuityCapability)(&v.Resume)
	fields["handoff"] = (*continuityCapability)(&v.Handoff)
	if err := o.decode(fields, nil); err != nil {
		return err
	}
	detail := v.Continuity
	if !v.Resume.same(detail.Resume) || !v.Handoff.same(detail.HandoffCapability(v.Root)) {
		return errContinuity
	}
	if v.Root.State == "blocked" {
		for _, capability := range []Capability{detail.Resume, detail.ProgressProof, detail.StructuredHistory,
			detail.TextContext, detail.DeliveryReceipt, detail.ContextRecall} {
			if !capability.same(v.Root) {
				return errContinuity
			}
		}
	} else if v.Root.State != "allowed" || !detail.valid(false) {
		return errContinuity
	}
	return nil
}

type catalogReply struct{ continuity bool }

func (v ConfigCatalogResult) matchesContinuity(enabled bool) bool {
	for _, item := range v.Catalog.Items {
		if (item.Capabilities.Continuity != nil) != enabled {
			return false
		}
	}
	return true
}

func (p PrepareHandoffResult) checkContinuity() error {
	v, plan := p.Continuity, p.Plan
	if plan != nil && plan.Reason == CodeHandoffHistoryUnverified && (p.Target.Driver != "codex" || p.Target.BackendRef != "") {
		return errSharedContext
	}
	if v == nil {
		if plan != nil && plan.Reason == CodeResumeUnavailable {
			return errContinuity
		}
		return nil
	}
	resume := plan != nil && plan.Action == "resume"
	if !v.valid(true) || v.TextContext.State == "blocked" || v.DeliveryReceipt.State == "blocked" ||
		resume != (p.Target.BackendRef != "") || resume && (v.Resume.State == "blocked" || v.ProgressProof.State == "blocked") {
		return errContinuity
	}
	if plan == nil || plan.Action != "replace" {
		return nil
	}
	from := p.Source.Selection
	if from.Driver == p.Target.Driver {
		if from.Model == p.Target.Model && plan.Reason != CodeContextWithdrawn &&
			plan.Reason != CodeResumeUnavailable && plan.Reason != CodeHandoffHistoryUnverified {
			return errContinuity
		}
		if from.Driver == "native" && plan.Reason == CodeResumeUnsupported {
			return errContinuity
		}
	}
	if plan.Reason == CodeResumeUnavailable && v.Resume.State != "blocked" ||
		plan.Reason == CodeResumeUnsupported && (v.Resume.State == "blocked" || v.ProgressProof.State != "blocked") {
		return errContinuity
	}
	return nil
}
