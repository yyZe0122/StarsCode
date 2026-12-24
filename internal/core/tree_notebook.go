package core

import (
	"maps"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const notebookUpdated = "notebook.updated"

// Backend references alone are insufficient. A Native session can retain
// its reference while changing models, including a one-turn amendment.
type notebookTarget struct {
	backend                         backendIdentity
	provider, model, identity, auth string
}

func (s *treeState) notebookTarget() notebookTarget {
	b := s.rootEvidence()
	return notebookTarget{identityOf(s.selection), s.selection.Provider, s.selection.Model, b.Identity, b.AuthFields}
}

type notebookKey struct {
	target  notebookTarget
	section string
}

type notebookReceipt struct {
	target notebookTarget
	ref    string
}

type notebookEntry struct {
	version  int64
	ref      session.TreeInputRef
	author   driver.Selection
	approval bool
	results  []int64 // immutable task_end sequences visible when this section was written
}

type notebookRun struct {
	owner                notebookTarget
	start                int64
	readThrough, readSeq int64 // supervised user requirements received by this call
	// Roots without shared context have no handoff manifest. Keep only
	// private references for this exact binding's effective inputs.
	local        []sharedSource
	dependencies sharedRun
	decision     notebookEntry // at most one supervisor request per run
}

type notebookState struct {
	entries   map[notebookKey]notebookEntry
	order     []string
	runs      map[string]notebookRun
	known     map[notebookReceipt]bool
	artifacts map[workflowArtifactKey]int // last continuously delivered byte per task_end and port
	followups map[workflowArtifactKey]workflowFollowup
}

func (n notebookState) clone() notebookState {
	n.entries = maps.Clone(n.entries)
	n.order = slices.Clip(n.order)
	n.runs = maps.Clone(n.runs)
	for id, run := range n.runs {
		run.local = slices.Clip(run.local)
		run.dependencies.inputs = slices.Clip(run.dependencies.inputs)
		n.runs[id] = run
	}
	n.known = maps.Clone(n.known)
	n.artifacts = maps.Clone(n.artifacts)
	n.followups = maps.Clone(n.followups)
	return n
}

// Invoked only after the selection becomes effective. A pending delivery
// neither owns the new question nor inherits the previous root's notebook.
func (s *treeState) startNotebookRun(in *inputRecord) {
	if !s.rootEvidence().HostTools.NotebookRegistered {
		return
	}
	n := &s.notebook
	if n.runs == nil {
		n.runs = make(map[string]notebookRun)
	}
	start := s.calls[s.view.TreeID].seq
	n.runs[s.active] = notebookRun{owner: s.notebookTarget(), start: start}
	n.order = append(n.order, s.active)
	s.notebookInput(start, "input", in)
}

// A recovery can use only the original archived input, for the same
// supervisor and within the same permissions. A supplement cannot stand
// in for a missing or withheld goal.
func (s *treeState) seedRecoveryGoal(next driver.Selection, binding sessionBinding) (sharedSource, bool) {
	if !s.supplementRecipient() || len(s.notebook.order) == 0 || next.Model != s.firstRoot.Model || next.Provider != s.firstRoot.Provider ||
		identityOf(next) != identityOf(s.firstRoot) || !s.firstBinding.same(binding) ||
		s.firstRoot.CheckPermissionCeiling(next) != nil || s.firstBinding.PermissionMode != "approval" && binding.PermissionMode == "approval" {
		return sharedSource{}, false
	}
	first := s.notebook.runs[s.notebook.order[0]]
	if first.start != 1 || first.owner != s.notebookTarget() || len(first.local) == 0 {
		return sharedSource{}, false
	}
	goal := first.local[0]
	return goal, goal.seq == 1 && goal.kind == "input" && s.conversation.hidden[goal.run] == 0
}

// The first turn and an explicitly authorized recovery can carry the goal.
// A start, dispatch or supplement alone never establishes delivery.
func (s *treeState) noteWorkflowDelivery(record any) {
	if s.workflow == nil || s.workflow.Root.Seq != 1 && !s.workflow.RecoveringSeed {
		return
	}
	id := s.active
	if s.workflow.RecoveringSeed {
		id = s.notebook.order[0]
	}
	run := s.notebook.runs[id]
	if run.start != 1 || run.dependencies.received || s.calls[s.view.TreeID].mainCall == 0 {
		return
	}
	switch row := record.(type) {
	case taskAdmissionRecord, workflowSeedRecord, workflowReworkRecord, workflowCompleteRecord, workflowDecisionRecord, notebookRecord, workflowReadRecord:
	case interactionRequestRecord:
		if row.Gate == nil {
			return
		}
	case outputRecord:
		e := row.Event
		if s.outputTaskID(e) != s.view.TreeID || !(e.Type == "delta" && e.Text != "" || e.Type == "tool_start" && e.Tool != "") {
			return
		}
	default:
		return
	}
	run.dependencies.received = true
	s.notebook.runs[id] = run
}

func (s *treeState) notebookInput(seq int64, kind string, in *inputRecord) {
	id := s.active
	if kind == "supplement" {
		id = in.Ref.RunID
	}
	run, ok := s.notebook.runs[id]
	if !ok || s.allowsShared() {
		return
	}
	if in == nil || in.State == inputWithheld || in.State == inputTruncated {
		run.dependencies.restricted = true
	} else if in.Ref != nil {
		run.dependencies.inputs = append(run.dependencies.inputs, *in.Ref)
		if kind != "" {
			run.local = append(run.local, sharedSource{seq: seq, version: seq, admission: run.start,
				run: id, task: s.view.TreeID, kind: kind, ref: *in.Ref})
		}
	}
	s.notebook.runs[id] = run
}

// Keep the model and connection of each actual receipt in addition to
// sharedState's thread-level knowledge. Neither intent nor exposure suffices.
func (s *treeState) notebookReceived(refs []string) {
	if len(refs) == 0 || !s.rootEvidence().HostTools.NotebookRegistered {
		return
	}
	if s.notebook.known == nil {
		s.notebook.known = make(map[notebookReceipt]bool)
	}
	target := s.notebookTarget()
	for _, ref := range refs {
		s.notebook.known[notebookReceipt{target, ref}] = true
	}
}

type notebookRecord struct {
	RunID      string       `json:"run_id"`
	TaskID     string       `json:"task_id"`
	StartSeq   int64        `json:"start_seq"`
	BindingSeq int64        `json:"binding_seq"`
	CallSeq    int64        `json:"call_seq"`
	Section    string       `json:"section"`
	Version    int64        `json:"version"`
	Input      *inputRecord `json:"input"`
}

func notebookWritable(section string) bool {
	return section == "notes" || section == "plan" || section == "data"
}

// Native can switch models without changing the private transcript. This
// widens the restrictions on derivatives, never the set of readable sources.
func (s *treeState) notebookDependency(src sharedSource, backend backendIdentity) bool {
	return s.shared.runs[src.run].owner == backend || s.shared.exposed[sharedExposure{backend, src.seq}]
}

// At each confirmed write, pin the versions this supervisor could have
// used, including summaries that never establish delivery. A
// subsequent publication on another branch cannot retire an earlier note.
func (s *treeState) notebookResults(target notebookTarget) []int64 {
	if s.workflowGrants == nil || !s.workflowGrants.Share {
		return nil
	}
	var results []int64
	for _, node := range s.workflow.Graph.Nodes {
		seq := s.workflow.ResultSeq(node.NodeID)
		if result, ok := s.workflowResults[seq]; ok && s.notebook.runs[result.input.RunID].owner == target &&
			s.canShareTaskReport(s.workflow.Root, node.NodeID, "") {
			results = append(results, seq)
		}
	}
	return results
}

// Confirmation and correction permanently retire the old body. Only a
// receipt for the new revision by this exact recipient permits replacement.
// Check the same committed evidence when replaying a replacement write.
func (entry notebookEntry) access(s *treeState) (superseded, allowed bool) {
	if entry.author.CheckPermissionCeiling(s.selection) != nil || !entry.approval && s.rootEvidence().PermissionMode == "approval" {
		return false, false
	}
	target := s.notebookTarget()
	for _, seq := range entry.results {
		result := s.workflowResults[seq]
		if !s.canShareTaskReport(s.workflow.Root, result.nodeID, "") || s.notebook.runs[result.input.RunID].owner != target {
			return false, false
		}
		// A fresh attempt can publish identical bytes. Only the original
		// task_end, still current, can support the old body.
		if s.workflow.ResultSeq(result.nodeID) != seq {
			superseded = true
		}
	}
	for _, seq := range s.shared.order {
		if seq >= entry.ref.AdmissionSeq {
			break
		}
		src := s.shared.sources[seq]
		if src.version < entry.ref.AdmissionSeq || !s.notebookDependency(src, target.backend) {
			continue
		}
		superseded = true
		if src.withdrawn || src.requires&^s.selection.Permission != 0 || s.conversation.hidden[src.run] != 0 {
			return false, false
		}
		for part := int64(1); part <= int64(src.partCount()); part++ {
			if s.sharedState(src, part, s.selection) != "known" || !s.notebook.known[notebookReceipt{target, src.reference(part)}] {
				return false, false
			}
		}
	}
	return superseded, true
}

// Rendering occurs before the first model dispatch and may precede rule
// delivery. Reads, receipts and writes require a dispatched main call.
func (s *treeState) notebookReady(ref ParentRef, rendering bool) bool {
	call := s.calls[ref.TaskID]
	bound := s.rootBackends[identityOf(s.selection)]
	run := s.notebook.runs[ref.RunID]
	return ref.IsRoot() && ref.TreeID == s.view.TreeID && ref.RunID == s.active && call.seq == ref.Seq &&
		call.state == running && call.started && !call.generateImage && !s.cancelledScope(ref.TaskID) &&
		call.selection == s.selection && s.handoffReady() && !s.sharedWithdrawn(s.selection) &&
		s.conversation.hidden[ref.RunID] == 0 && bound.binding.HostTools.NotebookRegistered &&
		bound.binding.Identity != "" && bound.effectiveRun == ref.RunID && bound.effectiveSeq == s.selectionSeq &&
		bound.progressRun != ref.RunID && run.start == ref.Seq && run.owner == s.notebookTarget() &&
		(s.workflow == nil || s.workflow.Root == ref && s.workflowGrants.check(s.workflow.Graph.StarID(), s.selection, bound.binding) == nil) &&
		(rendering || call.mainCall > 0 && call.mainCall > call.compactCall && s.rulesReady(ref.TaskID))
}

func (s *treeState) checkNotebook(seq int64, row notebookRecord) error {
	root := ParentRef{TreeID: s.view.TreeID, TaskID: row.TaskID, RunID: row.RunID, Seq: row.StartSeq}
	key := notebookKey{s.notebookTarget(), row.Section}
	prior, exists := s.notebook.entries[key]
	if !s.notebookReady(root, false) || row.BindingSeq != s.selectionSeq || row.CallSeq != s.calls[row.TaskID].mainCall ||
		!notebookWritable(row.Section) || row.Version <= 0 || row.Version != prior.version+1 {
		return driver.NotebookFailed
	}
	if exists {
		if _, allowed := prior.access(s); !allowed {
			return driver.NotebookFailed
		}
	}
	root.Seq = seq // The private copy belongs to the write, not the admission.
	if row.Input.check(inputVersion, "notebook", root) != nil || row.Input.State != inputRecorded ||
		row.Input.Ref.Bytes > driver.MaxNotebookTextBytes {
		return driver.NotebookFailed
	}
	return nil
}

func (s *treeState) applyNotebook(row notebookRecord) {
	if s.notebook.entries == nil {
		s.notebook.entries = make(map[notebookKey]notebookEntry)
	}
	key := notebookKey{s.notebookTarget(), row.Section}
	s.notebook.entries[key] = notebookEntry{
		version: row.Version, ref: *row.Input.Ref, author: s.selection,
		approval: s.rootEvidence().PermissionMode == "approval", results: s.notebookResults(key.target),
	}
	s.noteCandidateEffect(row.TaskID)
}
