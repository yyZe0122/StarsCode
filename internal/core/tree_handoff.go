package core

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type rootBinding struct {
	Seq       int64           `json:"seq"`
	Selection selectionRecord `json:"selection"`
}

func (b *rootBinding) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"seq": &b.Seq, "selection": &b.Selection}, nil)
}

type handoffRecord struct {
	Source             rootBinding `json:"source"`
	BaseSeq            int64       `json:"base_seq"`
	Bytes              int         `json:"bytes"`
	SHA256             string      `json:"sha256"`
	ConfirmationSHA256 string      `json:"confirmation_sha256"`
}

func (r *handoffRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"source": &r.Source, "base_seq": &r.BaseSeq, "bytes": &r.Bytes,
		"sha256": &r.SHA256, "confirmation_sha256": &r.ConfirmationSHA256,
	}, nil)
}

type handoffReceiptRecord struct {
	RunID      string `json:"run_id"`
	TaskID     string `json:"task_id"`
	StartSeq   int64  `json:"start_seq"`
	BackendRef string `json:"backend_ref"`
	SHA256     string `json:"sha256"`
}

type handoffAttempt struct {
	record     handoffRecord
	target     driver.Selection
	appliedSeq int64
}

// Native private IDs are shared by the workspace Engine. An official binding
// retains its instance ID even when another alias shares the same login.
type backendIdentity struct{ driver, provider, ref string }

func identityOf(s driver.Selection) backendIdentity {
	if s.Driver == driver.NativeID {
		return backendIdentity{driver: s.Driver, ref: s.BackendRef}
	}
	return backendIdentity{s.Driver, s.Provider, s.BackendRef}
}

type rootBackend struct {
	binding           sessionBinding
	scope             officialScope
	agyConversationID string
	permission        driver.Permission
	usage             providerapi.Usage
	acpProfile        acpProfileRecord
	ruleFree          bool
}

func (s *treeState) rootBinding() rootBinding {
	return rootBinding{Seq: s.selectionSeq, Selection: selectionRecord(s.selection)}
}

func (s *treeState) rootPermissionLimit() *driver.Permission {
	if s.firstRoot.Role == driver.RoleExplore || s.rootProfile != (profileRecord{}) {
		return &s.firstRoot.Permission
	}
	// An ordinary root can leave plan mode, but enabling a feature later
	// cannot grant effects that were disabled when the tree was created.
	if s.firstBinding.Identity != "" {
		return &s.firstBinding.ConfigEffects
	}
	return nil
}

func (s *treeState) handoffBoundary() bool {
	return s.active == "" && driver.TaskTerminal(s.runs[s.lastRun]).Valid() && s.selectionSeq > 0 &&
		s.selection.BackendRef != "" && s.limits != (treeLimits{})
}

func (s *treeState) checkHandoffStart(row startRecord, next driver.Selection, history v2DriverRules) error {
	h := *row.Handoff
	confirmed := h
	confirmed.ConfirmationSHA256 = h.digest(row.InstanceID, s.view.TreeID, row.Workspace, row.WorkspaceID, next)
	if !s.handoffBoundary() || h.BaseSeq != s.view.Seq || h.Source != s.rootBinding() ||
		h.Bytes < 1 || h.Bytes > driver.MaxHandoffBytes || !ruleHashPattern.MatchString(h.SHA256) ||
		h.ConfirmationSHA256 != confirmed.forBinding(row.OfficialScope, row.Binding).ConfirmationSHA256 {
		return errors.New("handoff does not match the committed source and confirmation")
	}
	if next.Role != s.selection.Role || !switchesBackend(s.selection, next, next.Driver == driver.NativeID) || s.backendRefUsed("", next, row.OfficialScope) ||
		!history[next.Driver].handoff || !history[s.selection.Driver].handoff ||
		row.SchedulerVersion != schedulerVersion || row.Rules == nil {
		return errors.New("invalid committed handoff target")
	}
	return nil
}

func (s *treeState) checkHandoffReceipt(row handoffReceiptRecord) error {
	root := s.view.TreeID
	call := s.calls[root]
	attempt, ok := s.handoffs[row.RunID]
	if !ok || s.active != row.RunID || row.TaskID != root || row.StartSeq != call.seq ||
		row.BackendRef != call.selection.BackendRef || row.SHA256 != attempt.record.SHA256 ||
		attempt.appliedSeq != 0 || call.state != running || s.cancelledScope(root) || !s.rulesReady(root) {
		return errors.New("handoff receipt does not match the active, unapplied root start and rules")
	}
	return nil
}

func (s *treeState) handoffReady() bool {
	attempt, ok := s.handoffs[s.active]
	return !ok || attempt.appliedSeq != 0
}

func (s *treeState) backendRefUsed(excludeTask string, selection driver.Selection, scope officialScope) bool {
	key := identityOf(selection)
	if _, known := s.rootBackends[key]; known {
		return true
	}
	alias := func(other backendIdentity, otherScope officialScope) bool {
		return scope != "" && scope == otherScope && other.driver == key.driver && other.ref == key.ref
	}
	if scope != "" {
		for other, bound := range s.rootBackends {
			if alias(other, bound.scope) {
				return true
			}
		}
	}
	for id, node := range s.nodes {
		other := identityOf(node.selection)
		if id != s.view.TreeID && id != excludeTask &&
			(other == key || alias(other, node.scope) || (selection.Driver == driver.NativeID && id == selection.BackendRef)) {
			return true
		}
	}
	return false
}

func (s *treeState) rememberRootBackend(selected driver.Selection, row startRecord) {
	if selected.BackendRef == "" {
		return
	}
	key := identityOf(selected)
	bound, known := s.rootBackends[key]
	bound.binding = row.Binding
	if !known {
		bound.scope = row.OfficialScope
		bound.permission = selected.Permission
	}
	if row.ACPProfile != nil {
		bound.acpProfile = *row.ACPProfile
		bound.ruleFree = (!known || bound.ruleFree) && row.Rules.Bytes == 0
	}
	s.rootBackends[key] = bound
}

func (s *treeState) setRootBinding(seq int64, selected driver.Selection) {
	s.selection, s.selectionSeq = selected, seq
	node := s.nodes[s.view.TreeID]
	node.selection = selected
	s.nodes[s.view.TreeID] = node
}

func (s *treeState) backendUsage(id string) providerapi.Usage {
	if id == s.view.TreeID {
		return s.rootBackends[identityOf(s.calls[id].selection)].usage
	}
	return s.nodes[id].usage
}

func (s *treeState) recordBackendUsage(id string, delta *providerapi.Usage) {
	usage, _ := addBackendUsage(s.backendUsage(id), delta)
	if id == s.view.TreeID {
		key := identityOf(s.calls[id].selection)
		backend := s.rootBackends[key]
		backend.usage = usage
		s.rootBackends[key] = backend
	} else {
		node := s.nodes[id]
		node.usage = usage
		s.nodes[id] = node
	}
}
