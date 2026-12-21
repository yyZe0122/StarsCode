package core

import (
	"encoding/json"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Retain only the authorized question digest and admission evidence. This
// record lives with the current tree head and never becomes a delivery.
func (c *Core) resumeRejection(s *treeState, choice rootChoice, params localipc.StartTurnParams, question string) handoffRecord {
	r := handoffRecord{Source: s.rootBinding(), BaseSeq: s.view.Seq, Reason: localipc.CodeResumeUnavailable,
		RequestSHA256: question, RulesSHA256: choice.spec.Rules.SHA256()}
	admission, _ := json.Marshal([]any{choice.spec.Selection, choice.evidence, choice.binding.scope, choice.binding.profile,
		choice.spec.PromptLanguage, params.SubagentModel, params.SkipHistoryMedia, params.AllowRecall, params.MediaOutput, params.VideoInput})
	r.ConfirmationSHA256 = bindingHash(c.instance, s.view.TreeID, s.workspaceID, choice.snapshot.SavedRevision,
		string(admission))
	return r
}

func conditional(reason string) localipc.Capability {
	return localipc.Capability{State: "conditional", Reason: reason, Conditions: []string{reason}}
}

// The catalog describes static limits. Only a prepared choice can say
// whether a particular root registered recall or has usable progress.
func continuityCapabilities(caps driver.Capabilities, root localipc.Capability, profile string) *localipc.HandoffContinuity {
	if root.State == "blocked" {
		return &localipc.HandoffContinuity{Resume: root, ProgressProof: root, StructuredHistory: root,
			TextContext: root, ContextRecall: root, DeliveryReceipt: root}
	}
	feature := func(ok bool, reason string) localipc.Capability {
		if !ok {
			return blocked(reason)
		}
		return root
	}
	v := &localipc.HandoffContinuity{
		Resume:            feature(caps.NativeResume, localipc.CodeResumeUnavailable),
		ProgressProof:     feature(caps.ProgressProof, "progress_proof_unsupported"),
		StructuredHistory: feature(caps.StructuredHistory, "structured_history_unsupported"),
		TextContext:       feature(caps.TextContext, "text_context_unsupported"),
		DeliveryReceipt:   feature(caps.DeliveryReceipt, "delivery_receipt_unsupported"),
		ContextRecall:     blocked("context_recall_unsupported"),
	}
	if caps.ContextRecall {
		v.ContextRecall = conditional("recall_registration_required")
	}
	if profile == providerconfig.KimiCodeACPProfile || profile == providerconfig.LocalCommandACPProfile {
		if caps.NativeResume {
			v.Resume = conditional("acp_resume_required")
		}
		if profile == providerconfig.KimiCodeACPProfile {
			if caps.TextContext {
				v.TextContext = v.Resume
			}
			if caps.DeliveryReceipt {
				v.DeliveryReceipt = v.Resume
			}
		}
	}
	return v
}

func (p handoffPreparation) continuity() *localipc.HandoffContinuity {
	var profile string
	if ap := p.choice.binding.profile; ap != nil {
		profile = ap.Name
	}
	caps := p.choice.adapter.caps
	allowed := localipc.Capability{State: "allowed", Reason: "supported"}
	v := continuityCapabilities(caps, allowed, profile)
	if caps.ContextRecall {
		v.ContextRecall = blocked("recall_registration_required")
		if p.choice.spec.RecallRegistered {
			v.ContextRecall = allowed
		}
	}
	if p.record.Reason == localipc.CodeResumeUnavailable {
		v.Resume = blocked(p.record.Reason)
	}
	if caps.ProgressProof {
		switch {
		case p.record.Action == "resume":
			v.ProgressProof = conditional("progress_verification_required")
		case p.record.Reason != "" && p.record.Reason != localipc.CodeResumeUnavailable:
			v.ProgressProof = blocked(p.record.Reason)
		}
	}
	return v
}
