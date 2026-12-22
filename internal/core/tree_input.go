package core

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/yyZe0122/starscode/v2/internal/driver"

	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	inputVersion = 1

	inputUser       = "user"
	inputDelegation = "delegation"

	inputRecorded   = "recorded"
	inputTruncated  = "truncated"
	inputWithheld   = "withheld"
	inputUnrecorded = "unrecorded"
)

type inputRecord struct {
	Kind         string                `json:"kind"`
	State        string                `json:"state"`
	Ref          *session.TreeInputRef `json:"ref,omitempty"`
	SharedPrefix bool                  `json:"shared_prefix,omitempty"` // Share only the prose before code or output.

	body *session.TreeInput // only for the admission's AppendEvent
}

func inputWithBody(kind, state string, body session.TreeInput) *inputRecord {
	ref := body.Ref()
	return &inputRecord{Kind: kind, State: state, Ref: &ref, body: &body}
}

func (in *inputRecord) UnmarshalJSON(raw []byte) error {
	var record inputRecord
	var ref json.RawMessage
	if err := decodeRecordFields(raw, map[string]any{
		"kind": &record.Kind, "state": &record.State,
	}, map[string]any{"ref": &ref, "shared_prefix": &record.SharedPrefix}); err != nil {
		return err
	}
	if ref != nil {
		var r session.TreeInputRef
		if err := decodeRecordFields(ref, map[string]any{
			"tree_id": &r.TreeID, "run_id": &r.RunID, "task_id": &r.TaskID,
			"admission_seq": &r.AdmissionSeq, "bytes": &r.Bytes, "sha256": &r.SHA256,
		}, nil); err != nil {
			return err
		}
		record.Ref = &r
	}
	*in = record
	return nil
}

func (r startRecord) checkRootInput(treeID string, seq int64) error {
	call := ParentRef{TreeID: treeID, RunID: r.RunID, TaskID: treeID, Seq: seq}
	// The workspace index also checks the directory ID here, even for
	// official roots whose user input was withheld.
	if a := r.WorkflowAttempt; a != nil && a.Call != recordWorkflowCall(call) {
		return errors.New("invalid workflow root call binding")
	}
	if r.WorkflowControl != nil && (seq == 1 || r.WorkflowAttempt == nil) {
		return errors.New("workflow control requires a successor admission")
	}
	if seq > 1 && r.WorkflowAttempt != nil && (r.Input == nil || r.Input.State != inputUnrecorded) {
		return errors.New("workflow successor cannot archive control input")
	}
	return r.Input.check(r.InputVersion, inputUser, call)
}

// Replay checks the committed description without opening private input files.
func (in *inputRecord) check(version int, kind string, admission ParentRef) error {
	if version == 0 && in == nil {
		return nil
	}
	if version != inputVersion || in == nil || in.Kind != kind {
		return errors.New("invalid committed input version or source")
	}
	switch in.State {
	case inputWithheld, inputUnrecorded:
		if in.Ref != nil || in.SharedPrefix {
			return errors.New("unexpected committed input reference")
		}
		return nil
	case inputTruncated:
		if kind != inputDelegation {
			return errors.New("truncated root input")
		}
	case inputRecorded:
	default:
		return errors.New("invalid committed input state")
	}
	r := in.Ref
	if r == nil || !r.Valid() || r.TreeID != admission.TreeID || r.RunID != admission.RunID ||
		r.TaskID != admission.TaskID || r.AdmissionSeq != admission.Seq {
		return errors.New("invalid committed input binding")
	}
	if in.SharedPrefix {
		longUser := kind == inputUser && r.Bytes > sharedPartBytes
		excerpt := (kind == "correct" || kind == "child") && r.Bytes <= sharedPartBytes
		if !longUser && !excerpt {
			return errors.New("invalid shared input prefix")
		}
	}
	return nil
}

func (in *inputRecord) appendContext(ctx context.Context) (context.Context, error) {
	if in == nil || in.Ref == nil && in.body == nil {
		return ctx, nil
	}
	if in.Ref == nil || in.body == nil || *in.Ref != in.body.Ref() {
		return nil, errors.New("input body does not match admission reference")
	}
	return session.WithTreeInput(ctx, *in.body), nil
}

type steerNotice struct {
	RunID   string `json:"run_id"`
	SteerID string `json:"steer_id"`
}

// Only the public copy is sized and published. Keep the original bytes for
// storage and confirmation, including when replay catches up a seeded tree.
func checkedTreePayload(view treeProjection, typ string, original any, raw json.RawMessage) (json.RawMessage, *inputRecord, error) {
	record := original
	var input *inputRecord
	var expected string
	var encode bool
	switch row := record.(type) {
	case usageBaselineRecord:
		expected, raw = backendBaseline, json.RawMessage("{}")
	case modelCallRecord:
		expected, raw = modelCalled, json.RawMessage("{}")
	case modelMeasureRecord:
		expected, raw = modelMeasured, json.RawMessage("{}")
	case notebookRecord:
		expected, input, record = notebookUpdated, row.Input, struct{}{}
	case workflowSupplementRecord:
		expected, input, record = workflowSupplemented, row.Input, struct{}{}
	case workflowDecisionRecord:
		expected, input, record = workflowDecisionRequested, row.Input, struct{}{}
	case workflowEffectRecord:
		expected, raw = workflowEffectStarted, json.RawMessage("{}")
	case workflowFollowupRecord:
		expected, input, record = workflowFollowupSaved, row.Input, struct{}{}
	case workflowReadRecord:
		expected, raw = workflowRequirementsRead, json.RawMessage("{}")
	case workflowArtifactReadRecord:
		expected, raw = workflowArtifactRead, json.RawMessage("{}")
	case workflowAckRecord:
		expected, raw = workflowRequirementsAck, json.RawMessage("{}")
	case recallRecord:
		expected, raw = contextRecall, json.RawMessage(`{}`)
	case receivedRecord:
		expected, raw = contextReceived, json.RawMessage(`{}`)
	case compactedRecord:
		expected, raw = handoffCompacted, json.RawMessage("{}")
	case progressRecord:
		expected, raw = backendProgress, json.RawMessage(`{}`)
	case contextChange:
		expected, input, encode = contextChanged, row.Input, true
		record = struct{}{}
	case steerQueuedRecord:
		expected, encode, input = steerQueued, true, row.Input
		record = steerNotice{row.RunID, row.SteerID}
	case steerStateRecord:
		expected, encode = steerState, true
		record = steerNotice{row.RunID, row.SteerID}
	case rootStateRecord:
		expected = row.kind
	case renameRecord:
		expected = rootRenamed
		raw = json.RawMessage(`{}`)
	case startRecord:
		expected, encode = runStarted, row.PromptLanguage != "" || row.SteeredFrom != nil || row.WorkflowAttempt != nil || row.WorkflowControl != nil || row.WorkflowAmendment != nil || row.hasMedia() || row.SeedPortID != "" || row.OutputModality != "" || row.OfficialScope != "" || row.Binding.Identity != "" || row.CandidateCount != 0
		if row.Route != nil {
			encode = true
			row.Route = nil
		}
		row.PromptLanguage = ""
		row.CandidateCount = 0
		row.CodexToolsSHA256 = ""
		if row.Handoff != nil {
			h := row.Handoff
			row.Handoff = &handoffRecord{Source: h.Source, BaseSeq: h.BaseSeq, Bytes: h.Bytes, SHA256: h.SHA256, ConfirmationSHA256: h.ConfirmationSHA256}
			encode = true
		}
		steered := row.SteeredFrom != nil
		row.SteeredFrom = nil
		row.Binding = sessionBinding{}
		row.OfficialScope = ""
		input = row.Input
		row.Media, row.Attachments, row.SeedPortID, row.OutputModality = nil, nil, "", ""
		row.InputVersion, row.Input = 0, nil
		row.WorkflowVersion, row.WorkflowRef, row.WorkflowDigest = 0, workflow.Ref{}, ""
		row.WorkflowGraph, row.WorkflowAttempt, row.WorkflowControl = nil, nil, nil
		row.WorkflowModels = nil
		row.WorkflowGrants = nil
		row.StrictAcceptance = nil
		row.WorkflowAmendment = nil
		record = struct {
			startRecord
			Steered bool `json:"steered,omitempty"`
		}{row, steered}
	case taskAdmissionRecord:
		expected, encode = taskAdmitted, row.WorkflowAttempt != nil || row.WorkflowModel != nil || row.Media != nil || row.OfficialScope != "" || row.Binding.Identity != "" || row.CandidateCount != 0
		row.CandidateCount = 0
		row.Binding = sessionBinding{}
		row.OfficialScope = ""
		input = row.Input
		row.Input, row.WorkflowAttempt, row.Media = nil, nil, nil
		row.WorkflowModel = nil
		record = row
	case candidateSwitchRecord:
		// The sequence is public. Only authorized connections receive the
		// separate candidate notice, never the new private backend binding.
		expected, encode = candidateSwitched, true
		record = struct {
			RunID  string `json:"run_id"`
			TaskID string `json:"task_id"`
		}{row.RunID, row.TaskID}
	case outputRecord:
		expected, encode = driverOutput, row.Outputs != nil || row.Review != "" || row.Media != nil || row.FindingFailed
		row.FindingFailed = false
		if row.PlanetFailure != nil {
			encode, row.PlanetFailure = true, nil
		}
		if row.WorkflowResult != nil {
			encode, input, row.WorkflowResult = true, row.WorkflowResult.Input, nil
		}
		if row.Shared != nil {
			encode, input, row.Shared = true, row.Shared.Input, nil
		}
		if row.Event.Type == "task_end" && row.Event.State != driver.TaskCompleted {
			encode, row.Event.Text = true, string(row.Event.State)
		}
		if row.ReclaimError != "" {
			encode, row.ReclaimError = true, "reclaim_failed"
		}
		if row.CandidateExhausted != nil {
			encode = true
			row.CandidateExhausted = nil
			row.Event.Text = failed
		}
		row.Outputs, row.Review, row.Media = nil, "", nil
		record = row
	case interactionRequestRecord:
		expected, encode = interactionRequested, row.Gate != nil || row.AcceptanceSHA256 != "" || row.Followup != nil
		row.Followup = nil
		row.Gate = nil
		row.AcceptanceSHA256 = ""
		record = row
	case finishRecord:
		expected, encode = runFinished, row.RunResolution != "" || row.NeedsDecision != nil || row.WorkflowResolution != nil || row.Media != nil || row.AgyConversationID != "" || row.CandidateExhausted != nil
		row.CandidateExhausted = nil
		row.RunResolution = ""
		row.AgyConversationID = ""
		if row.ReclaimError != "" {
			encode, row.ReclaimError = true, "reclaim_failed"
		}
		if row.Error != "" && !validHandoffFinishError(row.State, row.Error, false) &&
			row.Error != string(driver.HandoffHistoryUnverified) && row.Error != "workflow_turn_failed" && row.Error != "steered_turn_failed" {
			encode, row.Error = true, "turn_failed"
		}
		row.NeedsDecision, row.WorkflowResolution, row.Media = nil, nil, nil
		record = row
	case workflowSeedRecord:
		expected, raw = workflowSeeded, json.RawMessage(`{}`)
	case workflowReworkRecord:
		expected, raw = workflowReworked, json.RawMessage(`{}`)
	case workflowCompleteRecord:
		expected, input, record, encode = workflowCompleteRequested, row.Input, struct{}{}, true
	case workflowResumeRejectedRecord:
		expected, raw = workflowResumeRejected, json.RawMessage(`{}`)
	case workflowTerminatedRecord:
		expected, raw = workflowTerminated, json.RawMessage(`{}`)
	case taskStateRecord:
		expected, encode = taskState, row.Reason != ""
	case taskCancelRecord:
		expected = taskCancel
	case interactionAnswerRecord:
		expected = interactionAnswered
	case rulesReceiptRecord:
		expected = rulesApplied
	case handoffReceiptRecord:
		expected, encode = handoffApplied, row.AgyConversationID != ""
		row.AgyConversationID = ""
		record = row
	case worktreeAllocationRecord:
		expected = worktreeAllocated
	default:
		return nil, nil, errors.New("unknown tree record")
	}
	if typ != expected {
		return nil, nil, errors.New("unexpected tree event type")
	}
	if input != nil || encode {
		public, err := json.Marshal(record)
		if err != nil {
			return nil, nil, err
		}
		raw = public
	}
	return raw, input, checkFrames(view.TreeView, typ, raw, original)
}
