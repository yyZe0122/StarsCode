package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

func (c *Core) PrepareHandoff(params localipc.PrepareHandoffParams) (localipc.PrepareHandoffResult, error) {
	var result localipc.PrepareHandoffResult
	if !idPattern.MatchString(params.TreeID) {
		return result, errUnsupportedTree
	}
	if !c.beginActivity() {
		return result, errClosing
	}
	defer c.endActivity()
	path, info, id, err := resolveWorkspace(params.Workspace)
	if err != nil {
		return result, commandError(errInvalidWorkspace, err)
	}
	t := c.tree(params.TreeID)
	defer c.releaseTree(t)
	if current := t.lease.Load(); current != nil {
		if current.workspaceID != id || !workspaceMatches(current.workspace, info, id) {
			return result, errWorkspaceMismatch
		}
		return result, errRunBusy
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.problem != nil {
		return result, t.problem
	}
	state, err := c.loadTreeChecked(t, func(s *treeState) error {
		if s.workspaceID != id || !workspaceMatches(s.workspace, info, id) {
			return errWorkspaceMismatch
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	if t.lease.Load() != nil {
		return result, errRunBusy
	}
	if state.archivedAt != "" {
		return result, errSessionArchived
	}
	if state.rootEvidence().Identity == "" {
		return result, errBindingMissing
	}
	if state.active != "" {
		return result, errRunUnresolved
	}
	target := localipc.StartTurnParams{Workspace: path, Driver: &params.Driver, Model: &params.Model, Provider: params.Provider, Mode: params.Mode, Effort: params.Effort,
		SystemPrompt: params.SystemPrompt, SubagentModel: params.SubagentModel, SkipHistoryMedia: params.SkipHistoryMedia,
		PermissionTier: params.PermissionTier,
		PromptLanguage: params.PromptLanguage,
		MediaOutput:    params.MediaOutput, VideoInput: params.VideoInput, AllowRecall: params.AllowRecall, Continuity: params.Continuity,
		NoProfileCandidates: params.NoProfileCandidates, NoAntigravity: params.NoAntigravity}
	snapshot, err := c.acquireBoundSnapshot(state, target, nil, true)
	if err != nil {
		return result, err
	}
	defer c.releaseSnapshot(snapshot)
	prepared, err := c.buildHandoff(t, snapshot, target, params.Context, params.Body, params.NoInputHistory, target.SystemPrompt)
	if err != nil {
		return result, err
	}
	if !c.server.BindHandoffTree(params) {
		return result, selectionFailure(driver.InvalidHandoff)
	}
	result = localipc.PrepareHandoffResult{HandoffMetadata: prepared.record.view(prepared.choice.spec.Selection),
		Body: prepared.body, Plan: prepared.plan}
	if params.Continuity {
		result.Continuity = prepared.continuity()
	}
	return result, nil
}

func (c *Core) checkHandoffTarget(state *treeState, params localipc.StartTurnParams, shared bool) (driver.Selection, error) {
	if state.workflow != nil || !state.handoffBoundary() || params.Driver == nil || params.Model == nil {
		return driver.Selection{}, selectionFailure(driver.InvalidHandoff)
	}
	if err := checkRootSelection(params); err != nil {
		return driver.Selection{}, selectionFailure(err)
	}
	targetAdapter, targetKnown := c.drivers.lookup(*params.Driver)
	if !targetKnown {
		return driver.Selection{}, selectionFailure(driver.UnknownDriver)
	}
	extended := params.Continuity && shared && state.allowsShared()
	if !extended {
		source, ok := c.drivers.lookup(state.selection.Driver)
		if !ok {
			return driver.Selection{}, selectionFailure(driver.UnknownDriver)
		}
		if !source.caps.NativeResume || !source.caps.AcceptsHandoff() || !targetAdapter.caps.NativeResume {
			return driver.Selection{}, selectionFailure(driver.HandoffUnsupported)
		}
	}
	if !targetAdapter.caps.AcceptsHandoff() {
		return driver.Selection{}, selectionFailure(driver.HandoffUnsupported)
	}
	provider, _, _ := driver.SplitModelRef(*params.Model)
	target := driver.Selection{Driver: *params.Driver, Model: *params.Model, Provider: provider}
	if !extended && !state.handoffSwitch(target) {
		return driver.Selection{}, selectionFailure(driver.BindingMismatch)
	}
	return target, nil
}

func (s *treeState) handoffSwitch(target driver.Selection) bool {
	source := s.selection
	return source.Driver != target.Driver || source.Model != target.Model ||
		sharedKey(source) == sharedKey(target) && s.reuseBlock(source) != ""
}

// This prefix is part of the confirmed body even when the user replaces
// the draft. Recheck it on start independently of the client-supplied hash.
func (s *treeState) handoffMediaNotice(lang promptlang.Language) string {
	var notice string
	if s.handoffHistory.image {
		notice += lang.Text("原图未转交\n", "Original image not transferred.\n")
	}
	if s.handoffHistory.video {
		notice += lang.Text("原视频未转交\n", "Original video not transferred.\n")
	}
	return notice
}

func (c *Core) prepareHandoffRecord(s *treeState, target driver.Selection, payload driver.Handoff) handoffRecord {
	record := handoffRecord{Source: s.rootBinding(), BaseSeq: s.view.Seq, Bytes: payload.Bytes(), SHA256: payload.SHA256()}
	record.ConfirmationSHA256 = record.digest(c.instance, s.view.TreeID, s.workspace, s.workspaceID, target, payload.PromptLanguage())
	return record
}

// A saved change to the target between preview and confirmation must
// invalidate the confirmation. Older records retain their original digest.
func (r handoffRecord) forBinding(scope officialScope, b sessionBinding) handoffRecord {
	if scope != "" {
		r.ConfirmationSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(r.ConfirmationSHA256+"\x00"+string(scope))))
	}
	if b.Identity != "" {
		r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, b.Identity, b.AuthFields, fmt.Sprint(b.ConfigEffects),
			b.Compact.Model, b.Compact.CatalogKey, b.Compact.Identity, b.Compact.AuthFields)
		if b.PermissionMode != "" {
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, "permission_mode", b.PermissionMode)
		}
		if b.ACPModeSHA256 != "" {
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, "acp_mode", b.ACPModeSHA256)
		}
		if b.Candidate != nil {
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, b.Candidate.selected().Effort)
		}
		if b.TurnEffort != "" {
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, "turn_effort", b.TurnEffort, fmt.Sprint(b.ExplicitEffort))
		}
		if d := b.Drawing; d.Allowed {
			t := d.Dedicated
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, "drawing", fmt.Sprint(d.Self), t.Model, t.CatalogKey, t.Identity, t.AuthFields)
		}
		if r.Delivery != nil {
			tools := fmt.Sprintf("{%t %t %t}", b.HostTools.TaskRegistered, b.HostTools.ListModelsRegistered, b.HostTools.GenerateImageRegistered)
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, "tools", tools, fmt.Sprint(b.Drawing.Active))
		}
		if b.HostTools.RecallRegistered {
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, "recall_context", "true")
		}
		if b.HostTools.NotebookRegistered {
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, "task_notebook", "true")
		}
		if b.HostTools.TaskBatchRegistered {
			r.ConfirmationSHA256 = bindingHash(r.ConfirmationSHA256, "task_batch", "true")
		}
	}
	return r
}

func (r handoffRecord) digest(instance, treeID, workspace, workspaceID string, target driver.Selection, lang promptlang.Language) string {
	if r.Action != "resume" {
		target.BackendRef = ""
	}
	encoded, _ := json.Marshal(struct {
		InstanceID     string
		TreeID         string
		Workspace      string
		WorkspaceID    string
		BaseSeq        int64
		Source         rootBinding
		Target         driver.Selection
		Bytes          int
		SHA256         string
		PromptLanguage promptlang.Language `json:"prompt_language,omitempty"`
	}{instance, treeID, workspace, workspaceID, r.BaseSeq, r.Source, target, r.Bytes, r.SHA256, lang})
	sum := fmt.Sprintf("%x", sha256.Sum256(encoded))
	if r.Delivery != nil || r.RulesSHA256 != "" {
		r.ConfirmationSHA256 = ""
		sealed, _ := json.Marshal(r)
		sum = bindingHash(sum, string(sealed))
	}
	return sum
}

func (r handoffRecord) view(target driver.Selection) localipc.HandoffMetadata {
	return localipc.HandoffMetadata{
		Source: r.Source.view(), Target: handoffSelection(target), BaseSeq: r.BaseSeq,
		Bytes: r.Bytes, SHA256: r.SHA256, ConfirmationSHA256: r.ConfirmationSHA256,
	}
}

func (b rootBinding) view() localipc.HandoffBinding {
	return localipc.HandoffBinding{Seq: b.Seq, Selection: handoffSelection(driver.Selection(b.Selection))}
}

func handoffSelection(s driver.Selection) localipc.HandoffSelection {
	return localipc.HandoffSelection{
		Driver: s.Driver, Provider: s.Provider, Model: s.Model, Role: s.Role, RequestedMode: string(s.RequestedMode),
		Mode: string(s.Mode), Permission: uint8(s.Permission), BackendRef: s.BackendRef,
		PermissionTier: s.PermissionTier, PermissionRules: s.PermissionRules,
	}
}

func (a handoffAttempt) deliveryState(run string) string {
	if a.appliedSeq > 0 {
		return localipc.HandoffApplied
	}
	if run == running {
		return localipc.HandoffPending
	}
	return localipc.HandoffUnconfirmed
}

func (c *Core) GetTurnHandoff(params localipc.RunParams) (localipc.TurnHandoffResult, error) {
	var result localipc.TurnHandoffResult
	if !idPattern.MatchString(params.TreeID) || !idPattern.MatchString(params.RunID) {
		return result, errNotFound
	}
	if !c.beginActivity() {
		return result, errClosing
	}
	defer c.endActivity()
	t := c.tree(params.TreeID)
	defer c.releaseTree(t)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.problem != nil {
		return result, t.problem
	}
	state, err := c.loadTree(t)
	if err != nil {
		return result, err
	}
	run, known := state.runs[params.RunID]
	if !known {
		return result, errNotFound
	}
	if attempt, ok := state.handoffs[params.RunID]; ok {
		view := localipc.TurnHandoffRecord{HandoffMetadata: attempt.record.view(attempt.target),
			State: attempt.deliveryState(run), Reason: attempt.reason, Effective: attempt.record.Source.view()}
		if attempt.record.Action == "replace" {
			plan := attempt.record.Delivery.Import
			view.Import = &localipc.HandoffImport{Mode: plan.mode(), Model: plan.Compact.Model}
			if attempt.product != nil {
				view.Import.Result = new(*attempt.product)
			}
		}
		if view.State == localipc.HandoffApplied {
			view.Effective = rootBinding{Seq: attempt.appliedSeq, Selection: selectionRecord(attempt.target)}.view()
		}
		result.Handoff = &view
	}
	return result, nil
}
