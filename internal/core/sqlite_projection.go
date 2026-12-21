package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Keep the workspace index independent of the live tree. Only a confirmed
// handoff changes the displayed backend. Inputs remain private references.
type treeIndex struct {
	Input                           *session.TreeInputRef
	FirstDriver, FirstRef, FirstRun string
	Agent, Instance, Run, State     string
	Waiting, Workflow               bool
}

// The initial admission owns the tree kind for every history projection.
func (x treeIndex) kind() string {
	if x.Workflow {
		return "workflow"
	}
	return "agent"
}

func (s *treeState) nextIndex(view treeProjection, record any) treeIndex {
	x := s.index
	x.Waiting = len(view.Pending) > 0
	setAgent := func(id string, profile *acpProfileRecord) {
		x.Agent = "unknown"
		switch id {
		case driver.NativeID, "codex", "claude", v2Antigravity:
			x.Agent = id
		case v2ACPDriver:
			if profile != nil && (profile.localCommand() || *profile == publishedV2DriverRules[v2ACPDriver].profile) {
				x.Agent = profile.Name
			}
		}
	}
	switch r := record.(type) {
	case startRecord:
		if view.Seq == 1 {
			x.FirstDriver, x.FirstRef, x.FirstRun = r.Selection.Driver, r.Selection.BackendRef, r.RunID
			x.Workflow = r.WorkflowVersion != 0
			if r.Input != nil {
				x.Input = r.Input.Ref
			}
		}
		x.Instance, x.Run, x.State = r.InstanceID, r.RunID, running
		if r.Handoff == nil {
			setAgent(r.Selection.Driver, r.ACPProfile)
		}
	case finishRecord:
		x.State = r.State
	case candidateSwitchRecord:
		if r.TaskID == view.TreeID {
			setAgent(r.Selection.Driver, r.ACPProfile)
		}
	case handoffReceiptRecord:
		target := s.handoffs[r.RunID].target
		backend := s.rootBackends[identityOf(target)]
		setAgent(target.Driver, &backend.acpProfile)
	}
	return x
}

func (s *treeState) treeDelta(ctx context.Context, db *session.SQLiteStore, view treeProjection, kind string, record any, payload []byte) (session.TreeDelta, error) {
	d := session.TreeDelta{TreeID: view.TreeID, ExpectedHead: view.Seq - 1, Type: kind, Payload: payload, At: time.Now().UTC()}
	index := s.nextIndex(view, record)
	var err error
	if index != s.index {
		d.Summary, err = json.Marshal(index)
		if err != nil {
			return d, err
		}
	}
	var task string
	var selection driver.Selection
	effective := true
	switch r := record.(type) {
	case startRecord:
		if view.Seq == 1 {
			d.Create = &session.TreeWorkspace{WorkspaceID: r.WorkspaceID, Workspace: r.Workspace}
		}
		task, selection, effective = d.TreeID, driver.Selection(r.Selection), r.Handoff == nil
	case renameRecord:
		d.Title = &r.Title
	case handoffReceiptRecord:
		task, selection = d.TreeID, s.handoffs[r.RunID].target
	case candidateSwitchRecord:
		task, selection = r.TaskID, driver.Selection(r.Selection)
	case taskAdmissionRecord:
		task, selection, effective = r.TaskID, driver.Selection(r.Selection), false
	case outputRecord:
		if r.Event.Type == "task_start" {
			task, selection = r.Event.TaskID, driver.Selection(r.Selection)
			if selection.Driver == "" {
				selection = s.calls[task].selection
			}
		}
	case progressRecord:
		task, selection = d.TreeID, s.selection
	}
	if task != "" && selection.Driver != "" {
		id := identityOf(selection)
		if id.driver == driver.NativeID && task != d.TreeID {
			id.ref = task
		}
		if id.ref != "" {
			b := session.BackendBinding{TaskID: task, Driver: id.driver, Provider: id.provider, BackendRef: id.ref, FirstSeq: view.Seq}
			if view.Seq > 1 {
				old, err := db.GetBackendBinding(ctx, d.TreeID, id.driver, id.provider, id.ref)
				if err == nil {
					b.FirstSeq = old.FirstSeq
				} else if !errors.Is(err, sql.ErrNoRows) {
					return d, err
				}
			}
			if effective {
				b.EffectiveSeq = view.Seq
			}
			if progress, ok := record.(progressRecord); ok {
				b.EffectiveSeq = 0
				b.Evidence, err = json.Marshal(progress.Point)
				if err != nil {
					return d, err
				}
			}
			d.Bindings = []session.BackendBinding{b}
		}
	}
	return d, s.projectConversation(&d, record)
}

type runSummary struct {
	Meta  localipc.ConversationTurn
	Input *inputRecord
}
type itemSummary struct {
	At, Tool, SteerID string
	ToolCallSeq       int64 `json:"tool_call_seq,string,omitempty"`
	Issues            []string
	Candidate         *localipc.CandidateNotice
	Input             *inputRecord
}

// Project just the appendable tail. Never clone accumulated text or mutate
// the live slices while a transaction can still roll back.
func (s *treeState) projectConversation(d *session.TreeDelta, record any) error {
	seq := d.ExpectedHead + 1
	var p ConversationProjection
	body, process := 0, 0
	if d.Type != runStarted {
		if s.active == "" {
			return nil
		}
		turns := s.conversation.turns
		current := turns[len(turns)-1]
		body, process = len(current.body), len(current.process)
		tail := projectedTurn{meta: current.meta, input: current.input, open: current.open}
		tail.meta.Process.Issues = slices.Clone(current.meta.Process.Issues)
		switch current.open {
		case "delta":
			body--
			tail.body = []projectedTurnItem{{TurnItem: current.body[body].TurnItem}}
		case "thinking":
			process--
			tail.process = []projectedTurnItem{{TurnItem: current.process[process].TurnItem}}
		}
		p.turns = []projectedTurn{tail}
	}
	p.apply(d.TreeID, seq, d.At.Format("2006-01-02T15:04:05.000000000Z"), record, s.steers)
	t := p.turns[0]
	add := func(section string, base int, items []projectedTurnItem) error {
		if len(items) == 0 {
			return nil
		}
		i := items[len(items)-1]
		if i.LastSeq != seq {
			return nil
		}
		meta, err := json.Marshal(itemSummary{i.At, i.Tool, i.SteerID, i.ToolCallSeq, i.Issues, i.Candidate, i.input})
		if err != nil {
			return err
		}
		d.Items = append(d.Items, session.TurnItemRow{RunID: t.meta.RunID, Section: section, ItemIndex: int64(base + len(items) - 1), Kind: i.Type, FirstSeq: i.FirstSeq, LastSeq: seq, TextBytes: i.TextBytes, Meta: meta})
		return nil
	}
	if err := add("body", body, t.body); err != nil {
		return err
	}
	if err := add("process", process, t.process); err != nil {
		return err
	}
	if d.Type != runStarted && d.Type != runFinished && (len(d.Items) == 0 || d.Items[0].FirstSeq != seq) {
		return nil
	}
	t.meta.BodyCount = body + len(t.body)
	summary, err := json.Marshal(runSummary{t.meta, t.input})
	if err != nil {
		return err
	}
	d.Run = &session.RunDelta{RunID: t.meta.RunID, StartSeq: t.meta.StartSeq, Source: t.meta.Source, State: t.meta.State, Summary: summary}
	if r, ok := record.(startRecord); ok {
		d.Run.InstanceID = r.InstanceID
	}
	return nil
}
