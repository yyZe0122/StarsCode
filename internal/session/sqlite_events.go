package session

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"
)

const treeMaxLineBytes = 256 * 1024

var (
	ErrInvalidTreeInput  = errors.New("invalid tree input")
	ErrTreeSeqConflict   = errors.New("tree sequence conflict")
	ErrTreeCommitUnknown = errors.New("tree commit result unknown")
	ErrTreeCorrupt       = errors.New("corrupt tree")

	treeIDPattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	treeTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
	treeTimePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?Z$`)
)

// TreeEvent is a single committed event in a tree.
type TreeEvent struct {
	Seq     int64           `json:"seq"`
	At      string          `json:"at"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

const RootArchived = "root.archived"

// TreeSummary reports a tree's last committed event type and time.
type TreeSummary struct {
	TreeID    string
	LastType  string
	UpdatedAt time.Time
}

func decodeTreeObject(raw []byte, fields map[string]any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("expected JSON object")
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return errors.New("expected JSON object key")
		}
		target, known := fields[key]
		if !known {
			return fmt.Errorf("unknown field %q", key)
		}
		if target == nil {
			return fmt.Errorf("duplicate field %q", key)
		}
		if err := decoder.Decode(target); err != nil {
			return fmt.Errorf("field %q: %w", key, err)
		}
		fields[key] = nil
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("trailing data after JSON object")
	}
	for key, target := range fields {
		if target != nil {
			return fmt.Errorf("missing field %q", key)
		}
	}
	return nil
}

func (s *SQLiteStore) FirstEvent(ctx context.Context, id string) (TreeEvent, error) {
	rows, err := s.ReadEvents(ctx, id, 1, 1, 1)
	if errors.Is(err, sql.ErrNoRows) {
		return TreeEvent{}, os.ErrNotExist
	}
	if err != nil {
		return TreeEvent{}, err
	}
	return rows[0], nil
}

func (s *SQLiteStore) ConfirmEvent(ctx context.Context, id string, candidate TreeEvent) (TreeEvent, error) {
	rows, err := s.ReadEvents(ctx, id, candidate.Seq, candidate.Seq, candidate.Seq)
	if err != nil {
		return TreeEvent{}, errors.Join(ErrTreeCommitUnknown, err)
	}
	row := rows[0]
	if row.At != candidate.At || row.Type != candidate.Type || !bytes.Equal(row.Payload, candidate.Payload) {
		return TreeEvent{}, ErrTreeCommitUnknown
	}
	return row, nil
}

func (s *SQLiteStore) ReadPage(ctx context.Context, id string, head, first int64, count int) ([]TreeEvent, error) {
	if count == 0 {
		return nil, nil
	}
	if first < 1 || first > head || count < 1 || count > 64 {
		return nil, ErrInvalidTreeInput
	}
	rows, err := s.ReadEvents(ctx, id, first, first+min(head-first, int64(count-1)), head)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, os.ErrNotExist
	}
	return rows, err
}

// Materialize bounded pages before callbacks so a visitor never owns the connection.
func (s *SQLiteStore) WalkTreePrefix(ctx context.Context, id string, head int64, visit func(TreeEvent) error) error {
	return s.walkEvents(ctx, id, 0, head, visit)
}

func (s *SQLiteStore) WalkCommitted(ctx context.Context, id string, after int64, visit func(TreeEvent) error) error {
	t, err := s.GetTree(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return os.ErrNotExist
	}
	if err != nil {
		return err
	}
	if after > t.HeadSeq {
		return ErrTreeCorrupt
	}
	return s.walkEvents(ctx, id, after, t.HeadSeq, visit)
}

func (s *SQLiteStore) walkEvents(ctx context.Context, id string, after, head int64, visit func(TreeEvent) error) error {
	for after < head {
		rows, err := s.ReadPage(ctx, id, head, after+1, 64)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := visit(row); err != nil {
				return err
			}
			after = row.Seq
		}
	}
	return nil
}
