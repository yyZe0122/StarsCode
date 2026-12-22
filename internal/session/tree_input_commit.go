package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type treeInputKey struct{}

// WithTreeInput supplies the private body for one event. Pass the returned
// context only to that Append call. Core puts in.Ref() in the same row
// and validates the payload binding both before commit and on replay.
func WithTreeInput(ctx context.Context, in TreeInput) context.Context {
	return context.WithValue(ctx, treeInputKey{}, &in)
}

func (r TreeInputRef) validForAppend(id string, expected int64, typ string, payload json.RawMessage) bool {
	if !r.Valid() || r.TreeID != id || r.AdmissionSeq-1 != expected {
		return false
	}
	var workflowKind string
	var limit int
	switch typ {
	case "workflow.supplemented":
		workflowKind, limit = "supplement", 128<<10
	case "workflow.complete_requested":
		workflowKind, limit = "acceptance", MaxTreeInputBytes
	case "workflow.followup":
		workflowKind, limit = "followup", 8<<10
	case "workflow.decision_requested":
		workflowKind, limit = "decision_request", 8<<10
	}
	if workflowKind != "" {
		var row struct {
			Root struct {
				TreeID string `json:"tree_id"`
				RunID  string `json:"run_id"`
				TaskID string `json:"task_id"`
				Seq    int64  `json:"admission_seq"`
			} `json:"root"`
			ExpectedStateSeq int64 `json:"expected_state_seq"`
			CallSeq          int64 `json:"call_seq"`
			Input            struct {
				Kind  string       `json:"kind"`
				State string       `json:"state"`
				Ref   TreeInputRef `json:"ref"`
			} `json:"input"`
		}
		return r.TaskID == id && r.Bytes <= limit && json.Unmarshal(payload, &row) == nil &&
			row.Root.TreeID == id && row.Root.TaskID == id && row.Root.RunID == r.RunID &&
			row.Root.Seq > 0 && row.Root.Seq <= row.ExpectedStateSeq && row.ExpectedStateSeq <= expected &&
			(typ != "workflow.followup" || row.CallSeq > row.Root.Seq && row.CallSeq <= expected) &&
			row.Input.Kind == workflowKind && row.Input.State == "recorded" && row.Input.Ref == r
	}
	if typ == "notebook.updated" {
		var row struct {
			RunID      string `json:"run_id"`
			TaskID     string `json:"task_id"`
			StartSeq   int64  `json:"start_seq"`
			BindingSeq int64  `json:"binding_seq"`
			CallSeq    int64  `json:"call_seq"`
			Input      struct {
				Kind  string       `json:"kind"`
				State string       `json:"state"`
				Ref   TreeInputRef `json:"ref"`
			} `json:"input"`
		}
		return r.TaskID == id && r.Bytes <= 8<<10 && json.Unmarshal(payload, &row) == nil &&
			row.RunID == r.RunID && row.TaskID == id && row.StartSeq > 0 && row.StartSeq <= row.BindingSeq &&
			row.BindingSeq <= expected && row.CallSeq > row.StartSeq && row.CallSeq <= expected &&
			row.Input.Kind == "notebook" && row.Input.State == "recorded" && row.Input.Ref == r
	}
	if typ == "driver.event" || typ == "context.changed" {
		return expected > 0 && r.validSharedRow(typ, payload)
	}
	// A root input and a private write can have the same tree/run/task
	// tuple. An admission cannot be used to publish a typed settlement.
	var admission struct {
		WorkflowResult json.RawMessage `json:"workflow_result"`
		Input          struct {
			Kind string `json:"kind"`
		} `json:"input"`
	}
	if json.Unmarshal(payload, &admission) != nil || admission.WorkflowResult != nil {
		return false
	}
	kind := admission.Input.Kind
	return (typ == "run.started" || typ == "steer.queued" && expected > 0) && r.TaskID == id && (kind == "" || kind == "user") ||
		typ == "task.admitted" && expected > 0 && r.TaskID != id && (kind == "" || kind == "delegation")
}

// Only settlements and user corrections can carry additional private text.
// Core checks the full event against its live call or original source.
func (r TreeInputRef) validSharedRow(typ string, payload json.RawMessage) bool {
	type input struct {
		Kind  string       `json:"kind"`
		State string       `json:"state"`
		Ref   TreeInputRef `json:"ref"`
	}
	var row struct {
		RunID          string `json:"run_id"`
		TaskID         string `json:"task_id"`
		AdmissionSeq   int64  `json:"admission_seq"`
		Review         string `json:"review"`
		WorkflowResult *struct {
			NodeID    string `json:"node_id"`
			AttemptNo int    `json:"attempt_no"`
			ReviewSeq int64  `json:"review_seq"`
			Input     input  `json:"input"`
		} `json:"workflow_result"`
		Op    string `json:"op"`
		Input input  `json:"input"`
		Event struct {
			Type   string `json:"type"`
			TaskID string `json:"task_id"`
			State  string `json:"state"`
		} `json:"event"`
		Shared *struct {
			Input input `json:"input"`
		} `json:"shared"`
	}
	if json.Unmarshal(payload, &row) != nil || row.RunID != r.RunID {
		return false
	}
	if result := row.WorkflowResult; result != nil {
		return typ == "driver.event" && row.Shared == nil && r.TaskID != r.TreeID &&
			row.Event.Type == "task_end" && row.Event.TaskID == r.TaskID && row.Event.State == "completed" &&
			row.AdmissionSeq > 1 && row.AdmissionSeq < r.AdmissionSeq &&
			driver.ValidProfileID(result.NodeID) && result.AttemptNo > 0 &&
			(row.Review == "changes_requested" && result.ReviewSeq == r.AdmissionSeq ||
				(row.Review == "" || row.Review == "approved") && result.ReviewSeq == 0) &&
			result.Input == (input{"workflow_result", "recorded", r})
	}
	if r.Bytes > 4096 {
		return false
	}
	if typ == "context.changed" {
		return row.Op == "correct" && row.TaskID == r.TaskID && row.Input == (input{"correct", "recorded", r})
	}
	if row.Shared == nil {
		return false
	}
	if r.TaskID == r.TreeID {
		return row.Event.Type == "tool_end" && (row.Event.TaskID == "" || row.Event.TaskID == r.TaskID) &&
			row.Shared.Input == (input{"tool", "recorded", r})
	}
	return row.Event.Type == "task_end" && row.Event.TaskID == r.TaskID && row.Event.State == "completed" &&
		row.Shared.Input == (input{"child", "recorded", r})
}

// ReadTreeInput requires a reference from a committed admission verified by
// Core, never a reference supplied by an IPC client. A file alone is not proof
// of a commit: a failed append can leave an unreferenced body on disk.
func (l *SQLiteStore) ReadTreeInput(ctx context.Context, ref TreeInputRef) (string, error) {
	if !ref.Valid() {
		return "", ErrInvalidTreeInput
	}
	if err := ioContextErr(ctx); err != nil {
		return "", err
	}
	var text string
	var err error
	if l.Persistent() {
		text, err = l.readTreeInput(filepath.Join(l.dir, ref.TreeID), ref)
	} else {
		text, err = l.readObject(ref.TreeID, ref.fileName())
		if err != nil || !ref.matches([]byte(text)) {
			return "", errTreeInputRead
		}
	}
	if err != nil {
		return "", err
	}
	if err := ioContextErr(ctx); err != nil {
		return "", err
	}
	return text, nil
}

func privateDir(path string) error {
	if err := checkTreeInputDir(path, true); errors.Is(err, os.ErrNotExist) {
		if err := mkdirTreeInputs(path); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := syncDir(filepath.Dir(path)); err != nil {
			return err
		}
		return checkTreeInputDir(path, true)
	} else {
		return err
	}
}

func (s *SQLiteStore) ensureCopies(id string) error {
	v2 := filepath.Dir(s.dir)
	for _, path := range []string{filepath.Dir(filepath.Dir(v2)), filepath.Dir(v2), v2} {
		if err := checkTreeInputDir(path, false); err != nil {
			return err
		}
	}
	if err := privateDir(s.dir); err != nil {
		return err
	}
	return privateDir(filepath.Join(s.dir, id))
}

func (s *SQLiteStore) copies(id string) *sync.Map {
	objects, _ := s.objects.LoadOrStore(id, new(sync.Map))
	return objects.(*sync.Map)
}

func (s *SQLiteStore) readObject(id, name string) (string, error) {
	if objects, ok := s.objects.Load(id); ok {
		if text, ok := objects.(*sync.Map).Load(name); ok {
			return text.(string), nil
		}
	}
	return "", errTreeArtifact
}

func (s *SQLiteStore) publishInput(ctx context.Context, d TreeDelta) error {
	if err := ioContextErr(ctx); err != nil {
		return err
	}
	in, _ := ctx.Value(treeInputKey{}).(*TreeInput)
	if in == nil {
		return nil
	}
	if !in.ref.validForAppend(d.TreeID, d.ExpectedHead, d.Type, d.Payload) || !in.ref.matches([]byte(in.text)) {
		return ErrInvalidTreeInput
	}
	if !s.Persistent() {
		s.copies(d.TreeID).Store(in.ref.fileName(), in.text)
		return nil
	}
	if err := s.ensureCopies(d.TreeID); err != nil {
		return errTreeInputWrite
	}
	return s.writeTreeInput(filepath.Join(s.dir, d.TreeID), *in)
}
