package session

import (
	"context"
	"path/filepath"
)

type treeInputKey struct{}

// WithTreeInput supplies the private body for one admission. Pass the returned
// context only to that AppendEvent call. Core puts in.Ref() in the same row
// and validates the payload binding both before commit and on replay.
func WithTreeInput(ctx context.Context, in TreeInput) context.Context {
	return context.WithValue(ctx, treeInputKey{}, &in)
}

func (r TreeInputRef) validForAppend(id string, expected int64, typ string) bool {
	if !r.Valid() || r.TreeID != id || r.AdmissionSeq-1 != expected {
		return false
	}
	return typ == "run.started" && r.TaskID == id ||
		typ == "task.admitted" && expected > 0 && r.TaskID != id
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
