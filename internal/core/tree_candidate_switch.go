package core

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// A switch starts a new rule delivery within the original admission. It
// carries neither a second user input nor a second task start.
type candidateSwitchRecord struct {
	RunID            string            `json:"run_id"`
	TaskID           string            `json:"task_id"`
	AdmissionSeq     int64             `json:"admission_seq"`
	Selection        selectionRecord   `json:"selection"`
	Binding          sessionBinding    `json:"session_binding"`
	Rules            *rulesRecord      `json:"rules"`
	OfficialScope    officialScope     `json:"official_scope,omitempty"`
	ACPProfile       *acpProfileRecord `json:"acp_profile,omitempty"`
	CodexToolsSHA256 string            `json:"codex_tools_sha256,omitempty"`
}

type candidateExhaustion struct {
	AdmissionSeq int64           `json:"admission_seq"`
	Source       string          `json:"source"`
	Steps        []candidateStep `json:"steps"`
}

// The connection digest includes the provider and wire model. Different
// local model keys for the same target cannot justify a second request.
type candidateTarget struct {
	identity, effort string
}

func (b sessionBinding) candidateTarget() candidateTarget {
	return candidateTarget{b.Identity, b.Candidate.selected().Effort}
}

func (e *candidateExhaustion) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"admission_seq": &e.AdmissionSeq, "source": &e.Source, "steps": &e.Steps,
	}, nil)
}

func (s *treeState) noteCandidateEffect(id string) {
	if call := s.calls[id]; call.candidateCount != 0 && !call.candidateEffect {
		call.candidateEffect = true
		s.calls[id] = call
	}
}

// This gate uses only the committed prefix, including prior effects which
// may no longer be visible in the current projection (e.g. answered asks).
func (s *treeState) rejectedCandidate(ref ParentRef) *profileCandidate {
	call := s.calls[ref.TaskID]
	if call.candidateCount < 2 || call.candidateEffect || !call.started || call.generateImage ||
		call.selection.Driver != driver.NativeID || s.workflow != nil || !s.rulesReady(ref.TaskID) {
		return nil
	}
	if _, err := s.parentPath(ref); err != nil {
		return nil
	}
	if ref.TaskID == s.view.TreeID {
		for _, media := range s.rootMedia(call.selection) {
			if media.IsVideo() {
				return nil
			}
		}
		return s.rootEvidence().Candidate
	}
	return s.nodes[ref.TaskID].binding.Candidate
}

func (s *treeState) checkCandidateProgress(ref ParentRef, pick *profileCandidate, exhausted bool) error {
	old := s.rejectedCandidate(ref)
	count := s.calls[ref.TaskID].candidateCount
	if old == nil || pick == nil || pick.Source != "profile" ||
		len(pick.Steps) < len(old.Steps) || len(pick.Steps) > count ||
		exhausted && len(pick.Steps) != count {
		return driver.BindingMismatch
	}
	i := len(old.Steps) - 1
	if !slices.Equal(old.Steps[:i], pick.Steps[:i]) {
		return driver.BindingMismatch
	}
	last := pick.Steps[i]
	if last.Reason != "rate_limited" && last.Reason != "insufficient_quota" {
		return driver.BindingMismatch
	}
	last.Reason = "selected"
	if last != old.selected() {
		return driver.BindingMismatch
	}
	return pick.validateSteps(i+1, ref.TaskID != ref.TreeID, exhausted)
}

func (s *treeState) checkCandidateExhaustion(runID, taskID string, exhausted *candidateExhaustion) error {
	ref := ParentRef{TreeID: s.view.TreeID, RunID: runID, TaskID: taskID, Seq: exhausted.AdmissionSeq}
	return s.checkCandidateProgress(ref, &profileCandidate{Source: exhausted.Source, Steps: exhausted.Steps}, true)
}

func (s *treeState) checkCandidateSwitch(row candidateSwitchRecord, history v2DriverRules) error {
	ref := ParentRef{TreeID: s.view.TreeID, RunID: row.RunID, TaskID: row.TaskID, Seq: row.AdmissionSeq}
	pick := row.Binding.Candidate
	if err := s.checkCandidateProgress(ref, pick, false); err != nil {
		return err
	}
	id := ref.TaskID
	root := id == ref.TreeID
	node, call := s.nodes[id], s.calls[id]
	next := driver.Selection(row.Selection)
	rule, known := history[next.Driver]
	target := pick.selected()
	if !known || next.Driver != target.Driver || next.Model != target.Model ||
		!rule.validReference(next.BackendRef) || s.backendRefUsed(id, next, row.OfficialScope) ||
		row.Binding.Identity == "" || row.Rules == nil || validateRecordedSelection(next) != nil ||
		next.CheckPermissionCeiling(call.selection) != nil || next.Mode != call.selection.Mode ||
		!rule.hostTasks && next.Permission&driver.Task != 0 || rule.checkSelection != nil && rule.checkSelection(next) != nil {
		return driver.BindingMismatch
	}
	if call.budget.LimitedSteps && call.budget.Steps <= 1 && !rule.official {
		return driver.TaskBudgetExceeded
	}
	if err := row.Binding.validateAdmission(next, root); err != nil {
		return err
	}
	profile, ancestor, prior := node.profile, s.calls[node.parent].selection.Permission, node.binding
	if !root && s.calls[node.parent].requireApproval && !row.Binding.honorsApproval(next) {
		return driver.PermissionEscalation
	}
	if root {
		profile, ancestor, prior = s.rootProfile, driver.AllEffects, s.rootEvidence()
		if s.workflow == nil {
			profile.Role = call.selection.Role
		}
		before, after := prior.Drawing, row.Binding.Drawing
		if after.Allowed && !before.Allowed || rule.drawing &&
			(after.Allowed != before.Allowed || after.Dedicated != before.Dedicated ||
				after.Active != (after.target(next.Model) != "") ||
				next.Model == call.selection.Model && after.Self != before.Self) {
			return driver.BindingMismatch
		}
		if row.Binding.ConfigEffects != s.firstBinding.ConfigEffects ||
			!rule.acceptsMedia(s.rootMedia(call.selection)) {
			return driver.BindingMismatch
		}
	} else if !rule.canBeChild || next.Driver == driver.NativeID && next.BackendRef != id ||
		node.worktreeOwner != "" && (next.Driver != driver.NativeID || next.Permission&driver.WorktreeForbiddenEffects != 0) ||
		node.worktreeOwner == id && next.Permission&driver.FileWrite == 0 {
		return driver.BindingMismatch
	}
	if call.selection.Model == next.Model && (row.Binding.Identity != prior.Identity ||
		row.Binding.AuthFields != prior.AuthFields || row.Binding.Compact != prior.Compact) {
		return driver.BindingMismatch
	}
	if target := row.Binding.candidateTarget(); target == prior.candidateTarget() || slices.Contains(call.rejectedTargets, target) {
		return driver.BindingMismatch
	}
	if err := profile.checkSelection(next, call.selection, ancestor); err != nil {
		return err
	}
	if err := row.Rules.validate(next.Driver, profile.Ref, s.promptLanguage, history); err != nil {
		return err
	}
	start := startRecord{Selection: row.Selection, Profile: profile, Binding: row.Binding,
		OfficialScope: row.OfficialScope, ACPProfile: row.ACPProfile, Rules: row.Rules}
	bound, reused := s.rootBackends[identityOf(next)]
	if root {
		start.PromptLanguage, start.InputVersion, start.CodexToolsSHA256 = s.promptLanguage, s.inputVersion, row.CodexToolsSHA256
		if err := rule.checkRegistration(start, bound, reused); err != nil {
			return err
		}
	} else if row.CodexToolsSHA256 != "" {
		return driver.BindingMismatch
	}
	if err := rule.checkOfficialStart(start, bound, reused); err != nil {
		return err
	}
	if err := rule.checkACPProfile(start, bound, reused); err != nil {
		return err
	}
	return nil
}

func (s *treeState) applyCandidateSwitch(seq int64, row candidateSwitchRecord) {
	call := s.calls[row.TaskID]
	old := call.selection
	prior := s.nodes[row.TaskID].binding
	if row.TaskID == s.view.TreeID {
		prior = s.rootEvidence()
	}
	call.rejectedTargets = append(call.rejectedTargets, prior.candidateTarget())
	call.mainCall, call.compactCall, call.drawingCall = 0, 0, 0
	call.mainBudget, call.planetUsage = nil, nil
	call.selection = driver.Selection(row.Selection)
	call.requireApproval = row.Binding.PermissionMode == "approval"
	// Lower only this invocation's ceiling. The Native request already
	// charged each shared ancestor. The permanent node keeps its first cap.
	if publishedV2DriverRules[call.selection.Driver].official {
		call.budget.Steps, call.budget.LimitedSteps = 0, false
	} else if call.budget.LimitedSteps {
		call.budget.Steps--
	}
	s.calls[row.TaskID] = call
	if row.TaskID == s.view.TreeID {
		s.rememberRootBackend(call.selection, startRecord{
			PromptLanguage:   s.promptLanguage,
			CodexToolsSHA256: row.CodexToolsSHA256,
			Binding:          row.Binding, OfficialScope: row.OfficialScope, ACPProfile: row.ACPProfile, Rules: row.Rules,
		})
		s.setRootBinding(seq, call.selection)
		if ids := s.rootMediaIDs[old.BackendRef]; len(ids) != 0 {
			delete(s.rootMediaIDs, old.BackendRef)
			if call.selection.Driver == driver.NativeID {
				s.rootMediaIDs[call.selection.BackendRef] = ids
			}
		}
	} else {
		node := s.nodes[row.TaskID]
		if call.selection.Driver == driver.NativeID {
			node.previousCandidateModel = old.Model
		} else {
			node.previousCandidateModel = ""
		}
		node.selection, node.binding, node.scope = call.selection, row.Binding, row.OfficialScope
		s.nodes[row.TaskID] = node
	}
	s.endRuleStart(row.RunID, row.TaskID)
	s.ruleStarts[row.RunID] = append(s.ruleStarts[row.RunID], turnRuleStart{seq: seq, taskID: row.TaskID, rules: row.Rules})
}
