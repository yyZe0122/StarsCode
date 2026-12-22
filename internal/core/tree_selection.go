package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// A zero record means selection was absent. A present object must supply
// every field, including a permission mask whose valid value can be zero.
type selectionRecord driver.Selection

func (s *selectionRecord) UnmarshalJSON(raw []byte) error {
	var ref json.RawMessage
	if err := decodeRecordFields(raw, map[string]any{
		"driver": &s.Driver, "provider": &s.Provider, "model": &s.Model, "role": &s.Role,
		"requested_mode": &s.RequestedMode, "effective_mode": &s.Mode,
		"permission_tier": &s.PermissionTier, "permission_rules": (*localipc.PermissionRuleSummary)(&s.PermissionRules),
		"effective_permission": &s.Permission, "backend_ref": &ref,
	}, nil); err != nil {
		return err
	}
	if err := json.Unmarshal(ref, &s.BackendRef); err != nil {
		return err
	}
	if !losslessBackendRef(ref, s.BackendRef) {
		return errors.New("invalid Unicode in committed backend reference")
	}
	// Only the enclosing event and its historical rule can decide whether
	// this is an unbound admission or a confirmed backend reference.
	return validateRecordedSelection(driver.Selection(*s))
}

// Only explicitly optional model annotations can treat JSON null as omitted.
// Committed record fields remain non-nullable.
type optionalJSON struct{ json.RawMessage }

func decodeRecordFields(raw []byte, required, optional map[string]any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return errors.New("expected a Core record object")
	}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		field, ok := required[key]
		if !ok {
			field, ok = optional[key]
		}
		if !ok {
			return fmt.Errorf("unexpected or repeated Core record field %q", key)
		}
		delete(required, key)
		delete(optional, key)
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return err
		}
		if _, nullable := field.(*optionalJSON); !nullable && bytes.Equal(value, []byte("null")) {
			return fmt.Errorf("null Core record field %q", key)
		}
		// Selections and frozen profile records must retain the same exact role.
		if key == "role" && !driver.ValidJSONUnicode(value) {
			return errors.New("invalid Unicode in committed role")
		}
		if err := json.Unmarshal(value, field); err != nil {
			return fmt.Errorf("Core record field %q: %w", key, err)
		}
	}
	if _, err := d.Token(); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("unexpected data after Core record")
	}
	if len(required) != 0 {
		return errors.New("missing required Core record fields")
	}
	return nil
}

func validateRecordedSelection(s driver.Selection) error {
	provider, _, ok := driver.SplitModelRef(s.Model)
	if !ok || provider != s.Provider || !driver.SelectionValue(s.Driver) ||
		!driver.ValidRole(s.Role) || !s.PermissionTier.Valid() || s.PermissionTier.Mode() != s.Mode ||
		!localipc.PermissionRuleSummary(s.PermissionRules).Valid() ||
		!s.RequestedMode.Valid() || !s.Mode.Valid() || s.Permission&^driver.AllEffects != 0 {
		return errors.New("invalid committed selection")
	}
	if ((s.Role == driver.RoleExplore || s.RequestedMode == driver.Plan) && s.Mode != driver.Plan) ||
		(s.Mode == driver.Plan && s.Permission&driver.MutatingEffects != 0) {
		return errors.New("invalid committed mode and permissions")
	}
	return nil
}

func (s *treeState) checkRootSelection(row startRecord, history v2DriverRules) error {
	next := driver.Selection(row.Selection)
	previous := s.selection
	if s.view.Seq != 0 && (s.firstBinding.Identity == "") != (row.Binding.Identity == "") ||
		row.Binding.Identity != "" && (next.Driver == "" || row.Limits == nil || row.SchedulerVersion != schedulerVersion) {
		return errors.New("inconsistent committed session binding")
	}
	if err := row.Binding.validateAdmission(next, true); err != nil {
		return err
	}
	if row.Binding.HostTools.RecallRegistered && (row.Profile != (profileRecord{}) || s.workflow != nil ||
		row.hasWorkflowHeader() || row.WorkflowAttempt != nil || row.OutputModality != "" || row.InputVersion != inputVersion) {
		return driver.BindingMismatch
	}
	if row.Binding.HostTools.NotebookRegistered && (row.InputVersion != inputVersion || row.OutputModality != "") {
		return driver.BindingMismatch
	}
	if row.Handoff == nil && previous.Driver != "" && (row.Binding.HostTools.RecallRegistered != s.rootEvidence().HostTools.RecallRegistered ||
		row.Binding.HostTools.NotebookRegistered != s.rootEvidence().HostTools.NotebookRegistered) {
		return driver.BindingMismatch
	}
	if (s.workflow != nil || row.hasWorkflowHeader()) && (row.Binding.HostTools.ListModelsRegistered || row.Binding.Drawing.Allowed) {
		return driver.BindingMismatch
	}
	if previous.Driver != "" {
		before, after := s.rootEvidence().Drawing, row.Binding.Drawing
		if row.Handoff != nil && row.Handoff.Action == "resume" {
			before = s.rootBackends[identityOf(next)].binding.Drawing
		}
		if after.Allowed && !before.Allowed || row.Handoff == nil &&
			(after.Allowed != before.Allowed || after.Dedicated != before.Dedicated) {
			return driver.BindingMismatch
		}
	}
	if previous.Driver != "" && s.firstBinding.ConfigEffects != row.Binding.ConfigEffects {
		return errors.New("committed root configuration permissions changed")
	}
	if row.Handoff == nil && previous.Driver != "" && s.rootEvidence().Compact != row.Binding.Compact {
		return errors.New("committed root summary recipient changed")
	}
	if row.Handoff == nil && previous.Model == next.Model && previous.Driver != "" && !s.rootEvidence().same(row.Binding) {
		return errors.New("committed root connection changed")
	}
	if s.workflow != nil && next.Model == s.firstRoot.Model && !row.Binding.same(s.firstBinding) {
		return errors.New("committed supervisor connection changed")
	}
	pick := row.Binding.Candidate
	if err := pick.validateAdmission(row.Binding.Identity != "" && row.Profile != (profileRecord{}), next,
		row.CandidateCount, s.view.Seq == 0 && !row.hasWorkflowHeader() && row.WorkflowAttempt == nil,
		row.Handoff == nil && previous.Driver != "" && previous.Model == next.Model, false); err != nil {
		return err
	}
	if row.CandidateCount != 0 && (row.Handoff != nil || row.InteractionVersion != interactionVersion) {
		return driver.BindingMismatch
	}
	if pick != nil {
		switch {
		case row.Handoff != nil:
			if pick.Source != "handoff" {
				return driver.BindingMismatch
			}
		case previous.Driver == "":
			if pick.Source != "profile" && pick.Source != "default" && (row.hasWorkflowHeader() || pick.Source != "amend") {
				return driver.BindingMismatch
			}
		case s.workflow != nil && next.Model != s.firstRoot.Model:
			if pick.Source != "amend" {
				return driver.BindingMismatch
			}
		}
	}
	if s.view.Seq != 0 && row.Profile != s.rootProfile {
		return errors.New("committed root profile changed")
	}
	if next == (driver.Selection{}) {
		if previous.Driver != "" || row.Handoff != nil || row.Profile != (profileRecord{}) {
			return errors.New("committed root selection disappeared")
		}
		return nil // Older Core records predate selection.
	}
	if err := validateRecordedSelection(next); err != nil {
		return err
	}
	if previous.Driver != "" && (row.SteeredFrom != nil || s.workflow != nil && (previous.EffectiveTier() == driver.TierPlan || row.Binding.PermissionMode == "approval")) {
		if err := next.CheckPermissionCeiling(previous); err != nil {
			return err
		}
	}
	rule, known := history[next.Driver]
	if p := row.Profile; p != (profileRecord{}) {
		if !known || p.Kind != agentprofile.Star || p.Worktree != agentprofile.Inherit || row.WorktreeVersion != worktreeVersion {
			return errors.New("invalid committed root profile binding")
		}
		first := s.firstRoot
		if s.workflow == nil && !row.hasWorkflowHeader() {
			// A temporary role uses the same frozen template and effect mask.
			p.Role = next.Role
			first = driver.Selection{}
		}
		if err := p.checkSelection(next, first, driver.AllEffects); err != nil {
			return err
		}
	} else if next.Mode != next.RequestedMode && next.Role != driver.RoleExplore {
		return errors.New("invalid committed root mode")
	}
	if !rule.validReference(next.BackendRef) || next.Role == driver.RoleWeb ||
		(next.Driver == driver.NativeID && previous.Driver == "" && next.BackendRef != s.view.TreeID) ||
		(s.workspace != "" && previous.Driver == "" && next.Driver != driver.NativeID) {
		return errors.New("invalid committed root binding")
	}
	if known && !rule.hostTasks && next.Permission&driver.Task != 0 ||
		rule.checkSelection != nil && rule.checkSelection(next) != nil {
		return errors.New("invalid committed root permissions")
	}
	if limit := s.rootPermissionLimit(); limit != nil && next.Permission&^*limit != 0 {
		return errors.New("committed root exceeded its permission ceiling")
	}
	if row.Handoff != nil {
		return s.checkHandoffStart(row, next, history)
	}
	if block := s.reuseBlock(previous); previous.Driver != "" && block != "" {
		return block
	}
	model := previous.Model
	if s.workflow != nil {
		// A model amendment belongs to one supervisor attempt. Ordinary
		// successors return to the first admitted model on the same backend.
		model = s.firstRoot.Model
		if control := row.WorkflowControl; control != nil {
			if err := s.checkWorkflowControlModel(*control); err != nil {
				return err
			}
			if control.Model != "" && control.NodeID == s.workflow.Graph.StarID() {
				model = control.Model
			}
		}
	}
	if previous.Driver != "" && (identityOf(previous) != identityOf(next) || s.workflow != nil && previous.Role != next.Role ||
		(previous.Driver != driver.NativeID || s.workflow != nil) && model != next.Model) {
		return errors.New("committed root binding changed")
	}
	if rule.official && previous.Driver != "" && (next.Permission != s.rootBackends[identityOf(next)].permission ||
		row.Binding.HostTools != s.rootEvidence().HostTools) {
		return fmt.Errorf("committed %s root changed its registered tool permissions", rule.name)
	}
	return nil
}

func (s *treeState) checkTaskOutput(row outputRecord, history v2DriverRules) error {
	if !s.validToolCall(row.Event) {
		return errors.New("invalid tool call binding")
	}
	if e := row.Event; e.Type == driver.EventMessagePreview && (s.selection.Driver != "codex" || s.workflow != nil ||
		len(e.Text) > 32<<10 || e != (driver.Event{Type: driver.EventMessagePreview, Text: e.Text})) {
		return errors.New("invalid Codex root message preview")
	}
	if e := row.Event; e.Type == driver.ModelFallback && (!e.IsModelFallback() || s.calls[s.outputTaskID(e)].selection.Driver != "claude") {
		return errors.New("invalid Claude Code model fallback notice")
	}
	if s.schedulerVersion != 0 {
		return s.checkScheduledOutput(row, history)
	}
	if row.Event.State != "" {
		return errors.New("unexpected terminal state in legacy task output")
	}
	if s.limits == (treeLimits{}) {
		if row.AdmissionSeq != nil {
			return errors.New("unexpected admission reference in legacy task output")
		}
		if s.selection.Driver == driver.NativeID && s.nativeTaskStart(row.Event) && !idPattern.MatchString(row.Event.TaskID) {
			return errors.New("invalid legacy native task ID")
		}
		return s.checkLegacyTaskSelection(row)
	}
	event := row.Event
	call := s.calls[event.TaskID]
	if event.Type == "task_start" {
		node := s.nodes[event.TaskID]
		if node.source != nativeTask || event.TaskID == s.view.TreeID || call.state != admitted ||
			row.AdmissionSeq == nil || *row.AdmissionSeq != call.seq ||
			driver.Selection(row.Selection) != call.selection || event.Text != call.selection.Role {
			return errors.New("native task start does not match an active admission")
		}
		return nil
	}
	if row.AdmissionSeq != nil || row.Selection != (selectionRecord{}) {
		return errors.New("unexpected task output binding")
	}
	if event.TaskID == "" || event.TaskID == s.view.TreeID {
		if event.Type == "task_end" {
			return errors.New("task end cannot identify the root")
		}
		return nil
	}
	if call.state != running {
		return errors.New("driver output requires a running child")
	}
	return nil
}

func (s *treeState) checkLegacyTaskSelection(row outputRecord) error {
	selection := driver.Selection(row.Selection)
	parent := s.selection
	if selection == (driver.Selection{}) {
		if parent.Driver != driver.NativeID {
			return nil
		}
		if row.Event.Type == "task_start" {
			return errors.New("missing committed native task selection")
		}
		if id := row.Event.TaskID; id != "" && id != s.view.TreeID {
			if parent.Permission&driver.Task == 0 {
				return errors.New("committed native task event without parent task permission")
			}
			if !slices.ContainsFunc(s.view.TreeState[1:], func(node localipc.TreeNode) bool { return node.TaskID == id }) {
				return errors.New("committed native task event without a task start in this run")
			}
		}
		return nil
	}
	if err := validateRecordedSelection(selection); err != nil {
		return err
	}
	id := row.Event.TaskID
	if row.Event.Type != "task_start" || parent.Driver != driver.NativeID || selection.Driver != driver.NativeID ||
		!idPattern.MatchString(id) || id == s.view.TreeID || selection.BackendRef != id || selection.Role != row.Event.Text ||
		parent.Permission&driver.Task == 0 || selection.Permission&driver.Task != 0 || selection.CheckPermissionCeiling(parent) != nil ||
		selection.RequestedMode != parent.Mode {
		return errors.New("invalid committed native task binding or permissions")
	}
	if first := s.nodes[id].selection; first.Driver != "" && (selection.Role != first.Role || selection.Model != first.Model ||
		selection.CheckPermissionCeiling(first) != nil) {
		return errors.New("committed task binding changed or exceeded its permission ceiling")
	}
	return nil
}
