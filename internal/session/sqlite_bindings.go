package session

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var ErrNativeOwnerConflict = errors.New("native backend already belongs to another tree")

// BackendBinding persists every claimed identity, including a handoff that
// has not become effective yet. Zero EffectiveSeq denotes no application.
type BackendBinding struct {
	TaskID       string
	Driver       string
	Provider     string
	BackendRef   string
	FirstSeq     int64
	EffectiveSeq int64
	Evidence     []byte
}

func (b BackendBinding) apply(ctx context.Context, tx *sql.Tx, treeID string, seq int64) error {
	if !treeIDPattern.MatchString(b.TaskID) || b.Driver == "" || b.FirstSeq > seq || b.EffectiveSeq > seq {
		return ErrInvalidTreeInput
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO backend_bindings
		(tree_id,task_id,driver,provider,backend_ref,first_seq,effective_seq,evidence)
		VALUES(?,?,?,?,?,?,nullif(?,0),?)
		ON CONFLICT(tree_id,driver,provider,backend_ref) DO UPDATE SET
			effective_seq=coalesce(excluded.effective_seq,effective_seq),evidence=coalesce(excluded.evidence,evidence)
		WHERE task_id=excluded.task_id AND first_seq=excluded.first_seq
			AND (effective_seq IS NULL OR excluded.effective_seq IS NULL OR excluded.effective_seq>=effective_seq)`,
		treeID, b.TaskID, b.Driver, b.Provider, b.BackendRef, b.FirstSeq, b.EffectiveSeq, b.Evidence)
	// The composite primary key is handled by the upsert above. native_owner
	// is the only remaining UNIQUE constraint on this table.
	var sqliteErr *sqlite.Error
	if b.Driver == "native" && errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return ErrNativeOwnerConflict
	}
	return sqliteChanged(result, err, ErrInvalidTreeInput)
}

const bindingSQL = `SELECT b.task_id,b.driver,b.provider,b.backend_ref,b.first_seq,coalesce(b.effective_seq,0),b.evidence
	FROM backend_bindings AS b JOIN trees AS t ON t.tree_id=b.tree_id
	WHERE t.deleting_at IS NULL AND b.tree_id=? `

func scanBinding(row sqliteScanner) (BackendBinding, error) {
	var b BackendBinding
	err := row.Scan(&b.TaskID, &b.Driver, &b.Provider, &b.BackendRef, &b.FirstSeq, &b.EffectiveSeq, &b.Evidence)
	return b, err
}

func (s *SQLiteStore) GetBackendBinding(ctx context.Context, treeID, driver, provider, ref string) (BackendBinding, error) {
	return scanBinding(s.db.QueryRowContext(ctx, bindingSQL+"AND b.driver=? AND b.provider=? AND b.backend_ref=?", treeID, driver, provider, ref))
}

func (s *SQLiteStore) ListBackendBindings(ctx context.Context, treeID string) ([]BackendBinding, error) {
	return sqlitePage(ctx, s.db, scanBinding, bindingSQL+"ORDER BY b.driver,b.provider,b.backend_ref", treeID)
}

// RootBindingEvent ties the effective binding to its originating run. Only a
// handoff receipt needs a second event to recover the original selection.
type RootBindingEvent struct {
	Binding      BackendBinding
	RunID        string
	Event, Start TreeEvent
}

// RootBindingEvents joins one page of index heads in a single snapshot.
// Select the maximum before checking its evidence. Missing or stale evidence
// must never make a previous model appear current.
func (s *SQLiteStore) RootBindingEvents(ctx context.Context, heads map[string]int64) (map[string]RootBindingEvent, error) {
	if len(heads) == 0 {
		return nil, nil
	}
	args := make([]any, 0, 2*len(heads))
	for id, head := range heads {
		args = append(args, id, head)
	}
	values := strings.TrimSuffix(strings.Repeat("(?,?),", len(heads)), ",")
	rows, err := s.db.QueryContext(ctx, `WITH wanted(tree_id,head) AS (VALUES `+values+`),
		latest AS (
			SELECT w.tree_id,w.head,max(b.effective_seq) AS seq
			FROM wanted w JOIN trees t ON t.tree_id=w.tree_id AND t.deleting_at IS NULL AND t.head_seq=w.head
			JOIN backend_bindings b ON b.tree_id=w.tree_id AND b.task_id=w.tree_id
			GROUP BY w.tree_id,w.head
		)
		SELECT l.tree_id,b.driver,b.provider,b.backend_ref,e.seq,e.kind,e.payload,
			r.run_id,r.start_seq,a.payload
		FROM latest l
		JOIN backend_bindings b ON b.tree_id=l.tree_id AND b.task_id=l.tree_id AND b.effective_seq=l.seq
		JOIN events e ON e.tree_id=l.tree_id AND e.seq=l.seq AND e.seq<=l.head
		JOIN runs r ON r.tree_id=l.tree_id AND r.start_seq=(
			SELECT max(start_seq) FROM runs WHERE tree_id=l.tree_id AND start_seq<=l.seq)
			AND (r.end_seq IS NULL OR l.seq<r.end_seq)
		LEFT JOIN events a ON e.kind='handoff.applied' AND a.tree_id=l.tree_id AND a.seq=r.start_seq AND a.kind='run.started'`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]RootBindingEvent, len(heads))
	for rows.Next() {
		var r RootBindingEvent
		var payload, start []byte
		b := &r.Binding
		if err := rows.Scan(&b.TaskID, &b.Driver, &b.Provider, &b.BackendRef, &r.Event.Seq, &r.Event.Type, &payload,
			&r.RunID, &r.Start.Seq, &start); err != nil {
			return nil, err
		}
		if _, duplicate := out[b.TaskID]; duplicate {
			out[b.TaskID] = RootBindingEvent{}
			continue
		}
		b.EffectiveSeq = r.Event.Seq
		r.Event.Payload = payload
		r.Start.Type, r.Start.Payload = "run.started", start
		out[b.TaskID] = r
	}
	return out, rows.Err()
}

const nativeOwnerSQL = `SELECT tree_id FROM backend_bindings WHERE driver='native' AND backend_ref=?`

// NativeOwner includes trees waiting for cleanup. No other tree may reuse a
// reference until its previous owner's files have been removed.
func (s *SQLiteStore) NativeOwner(ctx context.Context, ref string) (string, error) {
	var owner string
	err := s.db.QueryRowContext(ctx, nativeOwnerSQL, ref).Scan(&owner)
	return owner, err
}
