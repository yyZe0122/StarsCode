package localipc

import (
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	maxRootViewNodes  = 256
	maxRootReplyBytes = 8 << 10
)

type rootViewHost interface {
	RootView(RootViewParams) (RootViewResult, error)
}

func decodeRootViewParams(o object) (RootViewParams, error) {
	var p RootViewParams
	if err := o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID,
	}, nil); err != nil {
		return p, err
	}
	return p, checkTreeID(p.TreeID)
}

func (v RootViewSnapshot) MarshalJSON() ([]byte, error) {
	if v.TreeState == nil {
		v.TreeState = []TreeNode{}
	}
	if v.Pending == nil {
		v.Pending = []Pending{}
	}
	type snapshot RootViewSnapshot
	return json.Marshal(snapshot(v))
}

func (v *RootViewSnapshot) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if !pairedSurrogates(raw) {
		return errors.New("localipc: invalid Unicode escape in root view")
	}
	if err := o.takeTreeKind(&v.TreeKind); err != nil {
		return err
	}
	_, hasHandoff := o["handoff_state"]
	if err := o.decode(map[string]any{
		"tree_id": &v.TreeID, "run_id": &v.RunID,
		"start_seq": (*wireSequence)(&v.StartSeq), "head_seq": (*wireSequence)(&v.HeadSeq),
		"state": &v.State, "selection": &v.Selection, "tree_state": &v.TreeState,
		"pending": &v.Pending, "root_reply": &v.RootReply,
	}, map[string]any{
		"handoff_state": &v.HandoffState, "effort": &v.Effort, "effort_locked": &v.EffortLocked,
		"archived_at": &v.ArchivedAt, "pinned_at": &v.PinnedAt,
	}); err != nil {
		return err
	}
	if (o["archived_at"] != nil) != (v.ArchivedAt != "") || (o["pinned_at"] != nil) != (v.PinnedAt != "") {
		return errors.New("localipc: empty root view timestamp")
	}
	if o["effort"] != nil && v.Effort == "" {
		return errors.New("localipc: empty root view effort")
	}
	if hasHandoff && v.HandoffState == "" {
		return errors.New("localipc: empty root view handoff state")
	}
	return v.validate()
}

func (r *RootReply) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	return o.decode(map[string]any{"text": &r.Text, "truncated": &r.Truncated}, nil)
}

func (v RootViewSnapshot) validate() error {
	if !hexIDPattern.MatchString(v.TreeID) || !hexIDPattern.MatchString(v.RunID) ||
		v.StartSeq < 1 || v.HeadSeq < v.StartSeq {
		return errors.New("localipc: invalid root view identity or sequence")
	}
	if !validSessionTimes(v.ArchivedAt, v.PinnedAt) || v.ArchivedAt != "" && v.State == "running" {
		return errors.New("localipc: invalid root view session state")
	}
	if v.State != "running" && !driver.TaskTerminal(v.State).Valid() {
		return errors.New("localipc: invalid root view run state")
	}
	if v.State != "running" && len(v.Pending) != 0 {
		return errors.New("localipc: terminal root view cannot carry pending items")
	}
	switch v.HandoffState {
	case "", HandoffApplied:
	case HandoffPending:
		if v.State != "running" {
			return errors.New("localipc: pending handoff requires a running root view")
		}
	case HandoffUnconfirmed:
		if v.State != "failed" && v.State != "cancelled" {
			return errors.New("localipc: unconfirmed handoff requires a failed or cancelled root view")
		}
	default:
		return errors.New("localipc: invalid root view handoff state")
	}
	s := v.Selection
	if v.Effort != "" && !(CandidateStep{Driver: s.Driver, Model: s.Model, Effort: v.Effort}).ValidTurnTarget() {
		return errors.New("localipc: invalid root view effort")
	}
	if err := checkHandoffSelection(s); err != nil {
		return err
	}
	provider, _, ok := driver.SplitModelRef(s.Model)
	requested, effective := driver.Mode(s.RequestedMode), driver.Mode(s.Mode)
	permission := driver.Permission(s.Permission)
	if !ok || provider != s.Provider || !driver.SelectionValue(s.Driver) || !driver.ValidRole(s.Role) ||
		!requested.Valid() || !effective.Valid() || permission&^driver.AllEffects != 0 ||
		(requested == driver.Plan && effective != driver.Plan) ||
		(effective == driver.Plan && permission&driver.MutatingEffects != 0) || s.BackendRef == "" {
		return errors.New("localipc: invalid root view selection")
	}
	if len(v.RootReply.Text) > maxRootReplyBytes || !utf8.ValidString(v.RootReply.Text) {
		return errors.New("localipc: invalid root view reply excerpt")
	}
	if len(v.TreeState) > maxRootViewNodes || len(v.Pending) > len(v.TreeState) {
		return errors.New("localipc: too many root view nodes or pending items")
	}
	nodes := make(map[string]bool, len(v.TreeState)) // true once a pending item names the node
	for _, node := range v.TreeState {
		if _, duplicate := nodes[node.TaskID]; duplicate || !hexIDPattern.MatchString(node.TaskID) {
			return errors.New("localipc: invalid root view task_id")
		}
		_, parentExists := nodes[node.ParentTaskID]
		if node.TaskID == v.TreeID && node.ParentTaskID != "" || node.TaskID != v.TreeID && !parentExists {
			return errors.New("localipc: invalid root view parent_task_id")
		}
		switch node.State {
		case "admitted", "queued", "running", "waiting", "completed", "failed", "cancelled":
		default:
			return errors.New("localipc: invalid root view task state")
		}
		nodes[node.TaskID] = false
	}
	for _, item := range v.Pending {
		hasPending, exists := nodes[item.TaskID]
		if !exists || hasPending || !validLabel(item.ID) || (item.Kind != ApprovalKind && item.Kind != QuestionKind) {
			return errors.New("localipc: invalid root view pending item")
		}
		nodes[item.TaskID] = true
	}
	return nil
}
