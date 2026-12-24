package core

import (
	"errors"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	workflowVersion           = 1
	workflowSeeded            = "workflow.seeded"
	workflowReworked          = "workflow.reworked"
	workflowCompleteRequested = "workflow.complete_requested"
	workflowResumeRejected    = "workflow.resume_rejected"
	workflowTerminated        = "workflow.terminated"
)

type workflowCallRecord struct {
	TreeID string `json:"tree_id"`
	RunID  string `json:"run_id"`
	TaskID string `json:"task_id"`
	Seq    int64  `json:"admission_seq"`
}

func recordWorkflowCall(call ParentRef) workflowCallRecord {
	return workflowCallRecord(call)
}

func (r *workflowCallRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"tree_id": &r.TreeID, "run_id": &r.RunID, "task_id": &r.TaskID, "admission_seq": &r.Seq,
	}, nil)
}

type workflowAttemptRecord struct {
	Call workflowCallRecord `json:"call"`
	workflow.Attempt
	SupplementRulesSHA256 *string `json:"supplement_rules_sha256,omitempty"`
}

func recordWorkflowAttempt(call ParentRef, a workflow.Attempt) *workflowAttemptRecord {
	return &workflowAttemptRecord{Call: recordWorkflowCall(call), Attempt: a}
}

func (r *workflowAttemptRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"call": &r.Call, "workflow_node_id": &r.NodeID, "attempt_no": &r.AttemptNo,
	}, map[string]any{"inputs": &r.Inputs, "supplement_rules_sha256": &r.SupplementRulesSHA256})
}

type workflowSeedRecord struct {
	Root              workflowCallRecord `json:"root"`
	Outputs           []workflow.Output  `json:"outputs"`
	TaskSummarySource *string            `json:"task_summary_source,omitempty"`
}

type workflowReworkRecord struct {
	Root      workflowCallRecord `json:"root"`
	EdgeID    string             `json:"edge_id"`
	ReviewSeq int64              `json:"review_seq"`
}

type workflowCompleteRecord struct {
	Root             workflowCallRecord    `json:"root"`
	ExpectedStateSeq int64                 `json:"expected_state_seq,omitempty"`
	Checks           []workflowCheckRecord `json:"checks,omitempty"`
	Input            *inputRecord          `json:"input,omitempty"`
	ApprovalID       string                `json:"approval_id,omitempty"`
}

type workflowResumeRejectedRecord struct {
	InstanceID string `json:"instance_id"`
	RunID      string `json:"run_id"`
	Reason     string `json:"reason"`
}

// An idle rename can advance the physical head without changing the graph.
// Only the last settled supervisor in the same generation can auto-resume.
func (s *treeState) canResumeWorkflow(instanceID, runID string) bool {
	return s.workflow != nil && s.instance == instanceID && s.active == "" && s.lastRun == runID &&
		s.runEnds[runID] == s.workflow.LastSettlementSeq && s.rootEvidence().Identity != "" &&
		!s.workflow.Completed && !s.workflow.Terminated && s.workflow.NeedsDecision == nil
}

func workflowProfileRecord(p workflow.ExecutionProfile) profileRecord {
	return profileRecord{p.Ref, p.Kind, p.Role, p.Mode, p.PermissionCeiling, p.Worktree}
}

// Pin launch choices in graph order. A first automatic assignment or a
// human amendment can replace one entry before its task is bound.
type workflowPlanetModel struct {
	NodeID  string         `json:"node_id"`
	Driver  string         `json:"driver"`
	Model   string         `json:"model"`
	Binding sessionBinding `json:"session_binding,omitzero"`
}

func planetModel(id string, choice childChoice) workflowPlanetModel {
	b := choice.binding
	// The compact target belongs to the Native session created at dispatch.
	evidence := b.evidence()
	evidence.Candidate = choice.evidence.Candidate
	return workflowPlanetModel{NodeID: id, Driver: b.selection.Driver, Model: b.selection.Model, Binding: evidence}
}

func (m *workflowPlanetModel) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"node_id": &m.NodeID, "driver": &m.Driver, "model": &m.Model},
		map[string]any{"session_binding": &m.Binding})
}

func (s *treeState) checkPlanetBinding(id string, selected driver.Selection, b sessionBinding) error {
	for _, m := range s.workflowModels {
		if m.NodeID == id && m.Driver == selected.Driver && m.Model == selected.Model && m.Binding.Candidate.equal(b.Candidate) {
			return m.Binding.check(b)
		}
	}
	return errConnectionChanged
}

func (s *treeState) replacePlanetModel(m workflowPlanetModel) {
	s.workflowModels = slices.Clone(s.workflowModels)
	for i, original := range s.workflowModels {
		if original.NodeID == m.NodeID {
			s.workflowModels[i] = m
			return
		}
	}
}

// The admission already owns the connection and selected candidate. Keep
// only the same private subset as a launch choice in the workflow projection.
func (row taskAdmissionRecord) planetModel() workflowPlanetModel {
	return workflowPlanetModel{
		NodeID: row.WorkflowAttempt.NodeID, Driver: row.Selection.Driver, Model: row.Selection.Model,
		Binding: sessionBinding{Identity: row.Binding.Identity, AuthFields: row.Binding.AuthFields, Candidate: row.Binding.Candidate},
	}
}

func (s *treeState) checkStepBinding(n workflow.Node, row taskAdmissionRecord) error {
	if err := s.workflowGrants.check(n.NodeID, driver.Selection(row.Selection), row.Binding); err != nil {
		return err
	}
	if row.WorkflowModel != nil {
		m := row.planetModel()
		prior := s.planetCandidate(n.NodeID)
		if row.Op != "create" || row.Source != hostTask || row.Binding.Identity == "" ||
			!canAssignPlanet(s.workflow, n) || prior == nil || prior.Source != "default" ||
			*row.WorkflowModel != m.Model || !validPlanetModelRef(m.Model, row.Selection.Role) || !m.validCandidate("default") {
			return driver.BindingMismatch
		}
		// A new target has its own identity. Naming the original model
		// never authorizes a new connection or a different effort for it.
		if m.Model != prior.selected().Model {
			return nil
		}
	}
	if row.Binding.Identity != "" && s.checkPlanetBinding(n.NodeID, driver.Selection(row.Selection), row.Binding) != nil {
		return driver.BindingMismatch
	}
	want := s.workflowPlanetSpec(n, "").Selection
	if want.Model != "" && want.Model != row.Selection.Model || want.Driver != "" && want.Driver != row.Selection.Driver {
		return driver.BindingMismatch
	}
	return nil
}

func (m workflowPlanetModel) validCandidate(source string) bool {
	pick := m.Binding.Candidate
	return publishedV2DriverRules[m.Driver].canBeChild && m.Binding.ConfigEffects == 0 && m.Binding.Compact == (compactBinding{}) &&
		m.Binding.Effort == nil && m.Binding.TurnEffort == "" && !m.Binding.ExplicitEffort && m.Binding.PermissionMode == "" && m.Binding.ACPModeSHA256 == "" &&
		m.Binding.HostTools == (driver.HostTools{}) && m.Binding.Drawing == (drawingBinding{}) &&
		pick.validate(true, driver.Selection{Driver: m.Driver, Model: m.Model}) == nil && pick.Source == source
}

func (row startRecord) checkWorkflowModels() error {
	models := row.WorkflowModels
	if models != nil && len(models) == 0 {
		return driver.BindingMismatch
	}
	for _, n := range row.WorkflowGraph.Nodes {
		source := "profile"
		if row.WorkflowGraph.Profile(n.NodeID).DefaultSlot {
			source = "default"
		}
		if n.Kind == workflow.Star && row.Binding.Identity != "" &&
			(row.Binding.Candidate == nil || row.Binding.Candidate.Source != source) {
			return driver.BindingMismatch
		}
		if n.Kind != workflow.Planet {
			continue
		}
		model := row.Selection.Model
		pinned := row.Binding.Identity != ""
		if len(models) > 0 && models[0].NodeID == n.NodeID {
			m := models[0]
			if _, _, ok := driver.SplitModelRef(m.Model); !ok || !driver.SelectionValue(m.Driver) || m.Driver == v2Antigravity ||
				(m.Binding.Identity != "") != pinned || pinned && !m.validCandidate(source) ||
				!pinned && (m.Model == model || !row.WorkflowGraph.Profile(n.NodeID).DefaultSlot) {
				return driver.BindingMismatch
			}
			model, models = m.Model, models[1:]
		} else if pinned {
			return driver.BindingMismatch
		}
		if n.Model != "" && n.Model != model {
			return driver.BindingMismatch
		}
	}
	if len(models) != 0 {
		return driver.BindingMismatch
	}
	return nil
}

func (row startRecord) hasWorkflowHeader() bool {
	return row.WorkflowVersion != 0 || row.WorkflowRef != (workflow.Ref{}) || row.WorkflowDigest != "" || row.WorkflowGraph != nil || row.WorkflowModels != nil || row.WorkflowGrants != nil || row.StrictAcceptance != nil
}

func (s *treeState) projectWorkflowStart(seq int64, row startRecord) (*workflow.Runtime, error) {
	r := s.workflow
	permissions := s.workflowGrants
	control, amendment := row.WorkflowControl, row.WorkflowAmendment
	if r != nil && permissions == nil && row.Binding.Identity != "" && control != nil && control.Model != "" && control.NodeID != r.Graph.StarID() {
		if amendment == nil || amendment.NodeID != control.NodeID || amendment.Model != control.Model ||
			!driver.SelectionValue(amendment.Driver) || amendment.Driver == v2Antigravity || amendment.Binding.Identity == "" ||
			!amendment.validCandidate("amend") {
			return nil, driver.BindingMismatch
		}
	} else if amendment != nil {
		return nil, driver.BindingMismatch
	}
	if row.hasWorkflowHeader() {
		if seq != 1 || !idPattern.MatchString(s.view.TreeID) || row.WorkflowVersion != workflowVersion || !row.WorkflowRef.Valid() ||
			!driver.ValidProfileRevision(row.WorkflowDigest) || row.WorkflowGraph == nil {
			return nil, errors.New("invalid initial workflow header")
		}
		var err error
		r, err = workflow.NewRuntime(s.view.TreeID, *row.WorkflowGraph)
		if err != nil {
			return nil, err
		}
		r.Supervised = row.StrictAcceptance != nil
		if err := row.checkWorkflowModels(); err != nil {
			return nil, err
		}
		permissions = row.WorkflowGrants
		if permissions != nil {
			if err := permissions.validate(row); err != nil {
				return nil, err
			}
		}
	}
	a := row.WorkflowAttempt
	if r == nil && a == nil && row.WorkflowControl == nil {
		return nil, nil
	}
	if r == nil || a == nil ||
		row.Handoff != nil || row.InteractionVersion != interactionVersion || row.InputVersion != inputVersion ||
		row.Selection.Permission&driver.Task == 0 || row.Profile != permissions.profile(r.Graph, r.Graph.StarID()) {
		return nil, errors.New("invalid workflow root admission")
	}
	if digest := a.SupplementRulesSHA256; digest != nil && (!row.Binding.HostTools.NotebookRegistered ||
		!mixedSupplementRules(row.Selection.PermissionRules) || *digest != row.Selection.PermissionRules.SHA256) {
		return nil, driver.BindingMismatch
	}
	if err := permissions.check(r.Graph.StarID(), driver.Selection(row.Selection), row.Binding); err != nil {
		return nil, err
	}
	if r.PendingRequirements() > 0 && (row.Selection.Model != s.firstRoot.Model ||
		row.Selection.BackendRef != s.firstRoot.BackendRef || s.firstBinding.check(row.Binding) != nil) {
		return nil, driver.BindingMismatch
	}
	if row.WorkflowControl != nil {
		if r.SeedRecoveryPending() {
			if _, ok := s.seedRecoveryGoal(driver.Selection(row.Selection), row.Binding); !ok {
				return nil, driver.BindingMismatch
			}
		}
		return r.StartControlled(seq, row.RunID, a.Attempt, *row.WorkflowControl)
	}
	if s.workflow != nil && row.PromptLanguage != s.promptLanguage {
		return nil, errors.New("automatic workflow continuation changed prompt language")
	}
	return r.Start(seq, row.RunID, a.Attempt)
}

func (s *treeState) workflowRootReady(root workflowCallRecord) bool {
	call := s.calls[s.view.TreeID]
	return s.workflow != nil && ParentRef(root) == s.workflow.Root && call.state == running &&
		call.cancelReason == "" && s.rulesReady(s.view.TreeID)
}

func sameWorkflowDecision(a, b *workflow.Decision) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// A planet's reply can itself be the artifact. Keep the lifecycle, accounting
// and supervisor's public reply, without streaming private tool arguments,
// results or fragments of a structured publication into history or snapshots.
func (s *treeState) workflowEvent(e driver.Event) driver.Event {
	switch {
	case e.Type == "usage" && e.Purpose == "compact" && e.Text == "" && e.Tool == "":
		return e
	case e.IsModelFallback():
		return e // The fixed scope is public even for a planet.
	case e.Type == "task_start":
		e.Tool, e.Purpose = "", "" // Text is the role checked by the scheduler.
	case e.Type == "task_end":
		e.Tool, e.Purpose, e.Text = "", "", string(e.State)
	case strings.HasPrefix(e.Type, "tool_") || e.Tool != "" || s.outputTaskID(e) != s.view.TreeID:
		e.Text, e.Purpose = "", ""
	}
	return e
}

// The regular tree checks run first. The same physical row then either changes
// the workflow or advances only its head. Neither path mutates the live graph.
func (s *treeState) projectWorkflow(seq int64, record any) (*workflow.Runtime, error) {
	r := s.workflow
	switch row := record.(type) {
	case startRecord:
		return s.projectWorkflowStart(seq, row)
	case modelCallRecord:
		if row.Followup != nil {
			return r.ReserveFollowup(seq, r.Root)
		}
	case taskAdmissionRecord:
		a := row.WorkflowAttempt
		if r == nil && a == nil && row.WorkflowModel == nil {
			return nil, nil
		}
		root := workflowCallRecord{s.view.TreeID, row.RunID, row.ParentID, row.ParentSeq}
		if !s.workflowRootReady(root) || a == nil || a.SupplementRulesSHA256 != nil ||
			a.Call != (workflowCallRecord{s.view.TreeID, row.RunID, row.TaskID, seq}) ||
			row.Profile != s.workflowGrants.profile(r.Graph, a.NodeID) {
			return nil, errors.New("invalid workflow child admission")
		}
		node, _ := r.Graph.Node(a.NodeID)
		if err := s.checkStepBinding(node, row); err != nil {
			return nil, err
		}
		if err := s.checkWorkflowInputMedia(a.Inputs, row.Media); err != nil {
			return nil, err
		}
		if row.Selection.Driver != driver.NativeID {
			need, _ := node.MediaRequirements() // already validated by the frozen graph
			if need.Input != "" || need.Output != "" {
				return nil, driver.ModalityUnsupported
			}
		}
		return r.Admit(seq, ParentRef(root), row.TaskID, a.Attempt)
	case workflowSupplementRecord:
		return s.projectSupplement(seq, row)
	case workflowDecisionRecord:
		return s.projectDecisionRequest(seq, row)
	case workflowEffectRecord:
		if !s.validWorkflowEffect(row) {
			return nil, driver.BindingMismatch
		}
	case workflowArtifactReadRecord:
		if !s.validArtifactRead(row) {
			return nil, driver.NotebookFailed
		}
	case workflowReadRecord:
		if !s.validWorkflowRead(row) || row.ThroughSeq <= s.notebook.runs[row.Root.RunID].readThrough {
			return nil, driver.NotebookFailed
		}
	case workflowAckRecord:
		run := s.notebook.runs[row.Root.RunID]
		if !s.validWorkflowRead(row.workflowReadRecord) || row.ReceiptSeq != run.readSeq || row.ThroughSeq > run.readThrough {
			return nil, driver.NotebookFailed
		}
		return r.AckRequirements(seq, ParentRef(row.Root), row.ThroughSeq)
	case workflowResumeRejectedRecord:
		if !s.canResumeWorkflow(row.InstanceID, row.RunID) {
			return nil, workflow.ErrConflict
		}
		return r.RejectResume(seq, row.RunID, row.Reason)
	case workflowTerminatedRecord:
		if r == nil || s.active != "" {
			return nil, workflow.ErrConflict
		}
		return r.Terminate(seq, row.Control)
	case workflowSeedRecord:
		if !s.workflowRootReady(row.Root) {
			return nil, driver.TaskParentMismatch
		}
		if source := row.TaskSummarySource; source != nil {
			star, _ := r.Graph.Node(r.Graph.StarID())
			// Seed checks the entire publication against these declarations,
			// including uniqueness, type, modality, digest and byte count.
			if !s.taskSummaryEnabled() || (*source != "text" && *source != "path") || !slices.Contains(star.Outputs, taskSummaryPort) {
				return nil, workflow.ErrInvalid
			}
		}
		if err := s.checkWorkflowPublication(r.Graph.StarID(), row.Outputs, s.seedMedia); err != nil {
			return nil, err
		}
		return r.Seed(seq, ParentRef(row.Root), row.Outputs)
	case workflowReworkRecord:
		if !s.workflowRootReady(row.Root) {
			return nil, driver.TaskParentMismatch
		}
		return r.Rework(seq, ParentRef(row.Root), row.EdgeID, row.ReviewSeq)
	case workflowCompleteRecord:
		if !s.workflowRootReady(row.Root) {
			return nil, driver.TaskParentMismatch
		}
		if !s.validAcceptance(seq, row) {
			return nil, errors.New("invalid workflow acceptance")
		}
		return r.Complete(seq, ParentRef(row.Root))
	case outputRecord:
		e := row.Event
		if row.PlanetFailure != nil && !s.validPlanetFailure(seq, row) {
			return nil, errors.New("invalid planet failure binding")
		}
		if (row.Outputs != nil || row.Review != "" || row.Media != nil || row.WorkflowResult != nil || row.FindingFailed) && (r == nil || e.Type != "task_end" || e.State != driver.TaskCompleted) {
			return nil, errors.New("unexpected workflow publication")
		}
		if r != nil && e.Type == "task_end" {
			if e.State == driver.TaskCompleted {
				if row.FindingFailed && (row.Review != "" || r.Graph.RequiresReview(r.InFlight)) {
					return nil, errors.New("standalone finding cannot change a workflow review")
				}
				if row.WorkflowResult != nil && !s.validWorkflowResult(seq, row) {
					return nil, errors.New("invalid planet result binding")
				}
				if !s.rulesReady(e.TaskID) {
					return nil, errors.New("workflow result requires confirmed rules")
				}
				if err := s.checkWorkflowPublication(r.InFlight, row.Outputs, row.Media); err != nil {
					return nil, err
				}
			}
			child := ParentRef{TreeID: r.TreeID, RunID: row.RunID, TaskID: e.TaskID, Seq: *row.AdmissionSeq}
			if e.State != driver.TaskCompleted && s.workflowWritePossible(e.TaskID, row.Failure) {
				var err error
				r, err = r.HoldWrite(child)
				if err != nil {
					return nil, err
				}
			}
			return r.End(seq, child, string(e.State), row.Outputs, row.Review)
		}
	case taskStateRecord:
		// A child can fail or be cancelled before it records task_start.
		if r != nil && (row.State == failed || row.State == cancelled) {
			child := ParentRef{TreeID: r.TreeID, RunID: row.RunID, TaskID: row.TaskID, Seq: row.Seq}
			return r.End(seq, child, row.State, nil, "")
		}
	case taskCancelRecord:
		if r != nil {
			return r.Cancel(seq, ParentRef{TreeID: r.TreeID, RunID: row.RunID, TaskID: row.TaskID, Seq: row.Seq})
		}
	case interactionRequestRecord:
		if row.Followup != nil && !s.validFollowupRequest(row) {
			return nil, driver.BindingMismatch
		}
		if row.AcceptanceSHA256 != "" && !s.validGapRequest(row) {
			return nil, errors.New("invalid workflow acceptance approval")
		}
		if row.Gate != nil {
			root := workflowCallRecord{s.view.TreeID, row.RunID, row.TaskID, s.calls[row.TaskID].seq}
			if !s.workflowRootReady(root) || row.Kind != localipc.ApprovalKind || *row.Effects != 0 {
				return nil, errors.New("invalid workflow gate request")
			}
			return r.RequestGate(seq, ParentRef(root), row.ID, *row.Gate)
		}
	case interactionAnswerRecord:
		if r != nil && r.Nodes[r.InFlight].Status == workflow.NodeWaiting {
			// The ordinary ledger already matched this answer to the exact
			// pending request, including its lineage and approval kind.
			if row.Kind != localipc.ApprovalKind || row.ID != r.Nodes[r.InFlight].InteractionID {
				return nil, errors.New("workflow gate does not match the pending approval")
			}
			root := ParentRef{TreeID: r.TreeID, RunID: row.RunID, TaskID: row.TaskID, Seq: s.calls[row.TaskID].seq}
			return r.AnswerGate(seq, root, row.ID, *row.Decision)
		}
	case finishRecord:
		if r != nil {
			if row.State != completed && s.workflowWritePossible(r.TreeID, row.Failure) {
				var err error
				r, err = r.HoldWrite(r.Root)
				if err != nil {
					return nil, err
				}
			}
			if row.WorkflowResolution != nil {
				if child := r.Nodes[r.InFlight]; child.Status == workflow.NodeRunning && s.workflowWritePossible(child.TaskID, nil) {
					var err error
					r, err = r.HoldWrite(ParentRef{TreeID: r.TreeID, RunID: child.RunID, TaskID: child.TaskID, Seq: child.AdmissionSeq})
					if err != nil {
						return nil, err
					}
				}
				return r.ResolveRun(seq, s.instance, row.RunID, row.State, *row.WorkflowResolution)
			}
			return r.Finish(seq, row.RunID, row.State)
		}
		if row.NeedsDecision != nil || row.WorkflowResolution != nil {
			return nil, errors.New("unexpected workflow decision")
		}
	}
	if r == nil {
		return nil, nil
	}
	return r.Advance(seq)
}
