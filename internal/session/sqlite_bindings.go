package session

import (
	"context"
	"database/sql"
	"errors"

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

const nativeOwnerSQL = `SELECT tree_id FROM backend_bindings WHERE driver='native' AND backend_ref=?`

// NativeOwner includes trees waiting for cleanup. No other tree may reuse a
// reference until its previous owner's files have been removed.
func (s *SQLiteStore) NativeOwner(ctx context.Context, ref string) (string, error) {
	var owner string
	err := s.db.QueryRowContext(ctx, nativeOwnerSQL, ref).Scan(&owner)
	return owner, err
}
