package session

import (
	"context"
	"encoding/json"
	"path/filepath"
)

type treeInputKey struct{}

// WithTreeInput supplies the private body for one event. Pass the returned
// context only to that AppendEvent call. Core puts in.Ref() in the same row
// and validates the payload binding both before commit and on replay.
func WithTreeInput(ctx context.Context, in TreeInput) context.Context {
	return context.WithValue(ctx, treeInputKey{}, &in)
}

func (r TreeInputRef) validForAppend(id string, expected int64, typ string, payload json.RawMessage) bool {
	if !r.Valid() || r.TreeID != id || r.AdmissionSeq-1 != expected {
		return false
	}
	if typ == "driver.event" || typ == "context.changed" {
		return expected > 0 && r.validSharedRow(typ, payload)
	}
	return (typ == "run.started" || typ == "steer.queued" && expected > 0) && r.TaskID == id ||
		typ == "task.admitted" && expected > 0 && r.TaskID != id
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
		RunID  string `json:"run_id"`
		TaskID string `json:"task_id"`
		Op     string `json:"op"`
		Input  input  `json:"input"`
		Event  struct {
			Type   string `json:"type"`
			TaskID string `json:"task_id"`
			State  string `json:"state"`
		} `json:"event"`
		Shared struct {
			Input input `json:"input"`
		} `json:"shared"`
	}
	if r.Bytes > 4096 || json.Unmarshal(payload, &row) != nil || row.RunID != r.RunID {
		return false
	}
	if typ == "context.changed" {
		return row.Op == "correct" && row.TaskID == r.TaskID && row.Input == (input{"correct", "recorded", r})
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
func (l *TreeLog) ReadTreeInput(ctx context.Context, ref TreeInputRef) (string, error) {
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
		text, err = l.readMemoryTreeInput(ctx, ref)
	}
	if err != nil {
		return "", err
	}
	if err := ioContextErr(ctx); err != nil {
		return "", err
	}
	return text, nil
}
