package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"time"
)

type TreeWorkspace struct {
	WorkspaceID string
	Workspace   string
}

// TreeDelta describes one projected event. Only creation supplies Create.
// Nil projections leave the corresponding rows unchanged. Core owns the
// semantics of the payload and produces the projections before taking the DB.
type TreeDelta struct {
	TreeID       string
	ExpectedHead int64
	At           time.Time
	Type         string
	Payload      json.RawMessage
	Create       *TreeWorkspace
	Title        *string
	Summary      []byte
	Run          *RunDelta
	Items        []TurnItemRow
	Bindings     []BackendBinding
	Receipt      *CommandResult
}

// Append publishes the exact event and all of its projection changes together.
// On an ambiguous commit the candidate can be checked by reading its sequence.
func (s *SQLiteStore) Append(ctx context.Context, d TreeDelta) (TreeEvent, error) {
	if !treeIDPattern.MatchString(d.TreeID) || d.ExpectedHead < 0 || d.ExpectedHead == math.MaxInt64 ||
		(d.ExpectedHead == 0) != (d.Create != nil) || !treeTypePattern.MatchString(d.Type) || d.Type == "routing" ||
		(d.Type == "run.started" || d.Type == "run.finished") && d.Run == nil ||
		d.Type == "root.renamed" && d.Title == nil ||
		len(d.Payload) > treeMaxLineBytes || validateJSON(d.Payload) != nil {
		return TreeEvent{}, ErrInvalidTreeInput
	}
	if d.At.IsZero() {
		d.At = time.Now()
	}
	// Metadata can contain a large file map. Encode and hash it before
	// acquiring the sole SQLite connection.
	var checkpoint []byte
	if d.Run != nil && d.Run.CheckpointMeta != nil {
		var err error
		checkpoint, err = encodeRunCheckpoint(d.Run.key(d.TreeID), d.Run.CheckpointMeta)
		if err != nil {
			return TreeEvent{}, err
		}
	}
	if err := s.publishInput(ctx, d); err != nil {
		return TreeEvent{}, err
	}
	event := TreeEvent{Seq: d.ExpectedHead + 1, At: sqliteTime(d.At), Type: d.Type, Payload: d.Payload}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TreeEvent{}, err
	}
	defer tx.Rollback()
	if err := d.advance(ctx, tx, event); err != nil {
		return TreeEvent{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events(tree_id,seq,at,kind,payload)
		VALUES(?,?,?,?,?)`, d.TreeID, event.Seq, event.At, event.Type, []byte(event.Payload)); err != nil {
		return TreeEvent{}, err
	}
	if d.Run != nil {
		if err := d.Run.apply(ctx, tx, d.TreeID, event, checkpoint); err != nil {
			return TreeEvent{}, err
		}
	}
	for _, item := range d.Items {
		if err := item.apply(ctx, tx, d.TreeID, event.Seq); err != nil {
			return TreeEvent{}, err
		}
	}
	for _, binding := range d.Bindings {
		if err := binding.apply(ctx, tx, d.TreeID, event.Seq); err != nil {
			return TreeEvent{}, err
		}
	}
	if d.Receipt != nil {
		if err := settleCommand(ctx, tx, *d.Receipt); err != nil {
			return TreeEvent{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return s.failedTreeCommit(ctx, d.TreeID, event, err)
	}
	return event, nil
}

func (s *SQLiteStore) failedTreeCommit(ctx context.Context, id string, event TreeEvent, err error) (TreeEvent, error) {
	// database/sql may have started rollback (ErrTxDone), or SQLite itself
	// may report cancellation. Never classify a wrapped or joined failure
	// as cancellation just because the caller has also stopped.
	if stopped := ctx.Err(); stopped != nil && (err == stopped || err == sql.ErrTxDone) {
		// The sole connection is returned after commit or rollback. Check
		// both boundaries in one snapshot. A new tree has neither row.
		check, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		var head, last int64
		readErr := s.db.QueryRowContext(check, `SELECT
			coalesce((SELECT head_seq FROM trees WHERE tree_id=?1 AND deleting_at IS NULL),0),
			coalesce((SELECT max(seq) FROM events WHERE tree_id=?1),0)`, id).Scan(&head, &last)
		if readErr != nil {
			return event, fmt.Errorf("%w: %w (rollback check: %w)", ErrTreeCommitUnknown, err, readErr)
		}
		if check.Err() == nil && head == event.Seq-1 && last == head {
			return TreeEvent{}, stopped
		}
	}
	return event, fmt.Errorf("%w: %w", ErrTreeCommitUnknown, err)
}

// The first write is the compare-and-swap. A failed comparison cannot
// publish a projection, including when a cleanup already owns the tree.
func (d TreeDelta) advance(ctx context.Context, tx *sql.Tx, event TreeEvent) error {
	if w := d.Create; w != nil {
		if w.WorkspaceID == "" || w.Workspace == "" || event.Type != "run.started" {
			return ErrInvalidTreeInput
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO trees
			(tree_id,workspace_key,workspace_id,workspace,head_seq,updated_at,title,summary)
			VALUES(?,?,?,?,1,?,coalesce(?,''),?) ON CONFLICT(tree_id) DO NOTHING`,
			d.TreeID, treeInputDigest([]byte(w.WorkspaceID)), w.WorkspaceID, w.Workspace, event.At, d.Title, d.Summary)
		return sqliteChanged(result, err, ErrTreeSeqConflict)
	}
	result, err := tx.ExecContext(ctx, `UPDATE trees SET head_seq=head_seq+1, updated_at=?1,
		title=coalesce(?2,title), summary=coalesce(?3,summary),
		archived_at=CASE ?4 WHEN 'root.archived' THEN ?1 WHEN 'root.unarchived' THEN NULL ELSE archived_at END,
		pinned_at=CASE ?4 WHEN 'root.pinned' THEN ?1 WHEN 'root.unpinned' THEN NULL
			WHEN 'root.archived' THEN NULL ELSE pinned_at END
		WHERE tree_id=?5 AND head_seq=?6 AND deleting_at IS NULL
			AND (archived_at IS NOT NULL)=(?4='root.unarchived')`,
		event.At, d.Title, d.Summary, event.Type, d.TreeID, d.ExpectedHead)
	return sqliteChanged(result, err, ErrTreeSeqConflict)
}

// ReadEvents returns the inclusive interval [fromSeq,min(toSeq,head)].
// The fixed boundary must still exist and the interval must be gap-free.
func (s *SQLiteStore) ReadEvents(ctx context.Context, treeID string, fromSeq, toSeq, head int64) ([]TreeEvent, error) {
	if fromSeq <= 0 || toSeq < fromSeq || head <= 0 {
		return nil, ErrInvalidTreeInput
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.head_seq,e.seq,e.at,e.kind,e.payload
		FROM trees AS t LEFT JOIN events AS e ON e.tree_id=t.tree_id AND e.seq BETWEEN ? AND ?
		WHERE t.tree_id=? AND t.deleting_at IS NULL ORDER BY e.seq`, fromSeq, min(head, toSeq), treeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var page []TreeEvent
	var current int64
	for rows.Next() {
		var seq sql.NullInt64
		var at, kind sql.NullString
		var payload []byte
		if err := rows.Scan(&current, &seq, &at, &kind, &payload); err != nil {
			return nil, err
		}
		if current < head {
			return nil, ErrTreeCorrupt
		}
		if !seq.Valid {
			break
		}
		if seq.Int64 != fromSeq+int64(len(page)) || validateJSON(payload) != nil || !treeTypePattern.MatchString(kind.String) || !validTime(at.String) {
			return nil, ErrTreeCorrupt
		}
		page = append(page, TreeEvent{Seq: seq.Int64, At: at.String, Type: kind.String, Payload: payload})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if current == 0 {
		return nil, sql.ErrNoRows
	}
	if int64(len(page)) != max(0, min(head, toSeq)-fromSeq+1) {
		return nil, ErrTreeCorrupt
	}
	return page, nil
}

type TreeRow struct {
	TreeWorkspace
	TreeID       string
	WorkspaceKey string
	HeadSeq      int64
	UpdatedAt    string
	ArchivedAt   string
	PinnedAt     string
	Title        string
	Summary      []byte
	DeletingAt   string
	Cleanup      []byte
}

const treeColumns = `tree_id,workspace_key,workspace_id,workspace,head_seq,updated_at,
	coalesce(archived_at,''),coalesce(pinned_at,''),title,summary,coalesce(deleting_at,''),cleanup`

func scanTree(row sqliteScanner) (TreeRow, error) {
	var t TreeRow
	err := row.Scan(&t.TreeID, &t.WorkspaceKey, &t.WorkspaceID, &t.Workspace, &t.HeadSeq, &t.UpdatedAt,
		&t.ArchivedAt, &t.PinnedAt, &t.Title, &t.Summary, &t.DeletingAt, &t.Cleanup)
	return t, err
}

func (s *SQLiteStore) GetTree(ctx context.Context, treeID string) (TreeRow, error) {
	return scanTree(s.db.QueryRowContext(ctx, "SELECT "+treeColumns+" FROM trees WHERE tree_id=? AND deleting_at IS NULL", treeID))
}

const treePageSQL = `SELECT ` + treeColumns + ` FROM trees
	WHERE deleting_at IS NULL AND workspace_key=? AND (archived_at IS NOT NULL)=?
	AND tree_id>? ORDER BY tree_id LIMIT ?`

// ListTrees uses the exclusive ID cursor of list_sessions.
func (s *SQLiteStore) ListTrees(ctx context.Context, key string, archived bool, afterID string, limit int) ([]TreeRow, error) {
	if limit <= 0 {
		return nil, ErrInvalidTreeInput
	}
	return sqlitePage(ctx, s.db, scanTree, treePageSQL, key, archived, afterID, limit)
}

// ListAllTrees pages across workspaces for global execution and usage queries.
func (s *SQLiteStore) ListAllTrees(ctx context.Context, afterID string, limit int) ([]TreeRow, error) {
	if limit <= 0 {
		return nil, ErrInvalidTreeInput
	}
	return sqlitePage(ctx, s.db, scanTree, `SELECT `+treeColumns+` FROM trees
		WHERE deleting_at IS NULL AND tree_id>? ORDER BY tree_id LIMIT ?`, afterID, limit)
}

// Split the descending timestamp and ascending ID into two index seeks so
// ties do not require rescanning the already returned portion of the page.
func recentTreeSQL(pinsFirst bool) (first, tied, older string) {
	rank := "updated_at"
	if pinsFirst {
		rank = "((pinned_at IS NOT NULL) || coalesce(pinned_at, updated_at))"
	}
	const base = "SELECT " + treeColumns + " FROM trees WHERE workspace_key=? AND deleting_at IS NULL AND archived_at IS NULL"
	order := " ORDER BY " + rank + " DESC,tree_id LIMIT ?"
	return base + order, base + " AND " + rank + "=? AND tree_id>? ORDER BY tree_id LIMIT ?",
		base + " AND " + rank + "<?" + order
}

// RecentTrees takes the last row of the previous page, or nil to start.
func (s *SQLiteStore) RecentTrees(ctx context.Context, key string, pinsFirst bool, after *TreeRow, limit int) ([]TreeRow, error) {
	if limit <= 0 {
		return nil, ErrInvalidTreeInput
	}
	first, tied, older := recentTreeSQL(pinsFirst)
	if after == nil {
		return sqlitePage(ctx, s.db, scanTree, first, key, limit)
	}
	stamp := after.UpdatedAt
	if pinsFirst {
		if after.PinnedAt != "" {
			stamp = "1" + after.PinnedAt
		} else {
			stamp = "0" + stamp
		}
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	page, err := sqlitePage(ctx, tx, scanTree, tied, key, stamp, after.TreeID, limit)
	if err != nil || len(page) == limit {
		return page, err
	}
	tail, err := sqlitePage(ctx, tx, scanTree, older, key, stamp, limit-len(page))
	if err != nil {
		return nil, err
	}
	return append(page, tail...), nil
}

const sqliteRetention = 14 * 24 * time.Hour

const treeExpirySQL = `SELECT ` + treeColumns + ` FROM trees
	WHERE deleting_at IS NULL AND archived_at IS NOT NULL AND archived_at<=? AND (archived_at,tree_id)>(?,?)
	ORDER BY archived_at,tree_id LIMIT ?`
const treeCleanupSQL = `SELECT ` + treeColumns + ` FROM trees
	WHERE deleting_at IS NOT NULL AND (deleting_at,tree_id)>(?,?) ORDER BY deleting_at,tree_id LIMIT ?`

// ExpiredTrees and DeletingTrees use ascending (timestamp,tree_id) cursors.
func (s *SQLiteStore) ExpiredTrees(ctx context.Context, now time.Time, after *TreeRow, limit int) ([]TreeRow, error) {
	if limit <= 0 || now.IsZero() {
		return nil, ErrInvalidTreeInput
	}
	var at, id string
	if after != nil {
		at, id = after.ArchivedAt, after.TreeID
	}
	return sqlitePage(ctx, s.db, scanTree, treeExpirySQL, sqliteTime(now.Add(-sqliteRetention)), at, id, limit)
}

func (s *SQLiteStore) DeletingTrees(ctx context.Context, after *TreeRow, limit int) ([]TreeRow, error) {
	if limit <= 0 {
		return nil, ErrInvalidTreeInput
	}
	var at, id string
	if after != nil {
		at, id = after.DeletingAt, after.TreeID
	}
	return sqlitePage(ctx, s.db, scanTree, treeCleanupSQL, at, id, limit)
}

func (s *SQLiteStore) GetDeletingTree(ctx context.Context, treeID string) (TreeRow, error) {
	return scanTree(s.db.QueryRowContext(ctx, "SELECT "+treeColumns+" FROM trees WHERE tree_id=? AND deleting_at IS NOT NULL", treeID))
}

// MarkTreeDeleting publishes the cleanup manifest in the same atomic update
// that hides the tree. It never overwrites an earlier cleanup authorization.
func (s *SQLiteStore) MarkTreeDeleting(ctx context.Context, target PendingDelete, at time.Time, cleanup []byte) error {
	if at.IsZero() || len(cleanup) == 0 {
		return ErrInvalidTreeInput
	}
	result, err := s.db.ExecContext(ctx, `UPDATE trees SET deleting_at=?,cleanup=?
		WHERE tree_id=? AND workspace_id=? AND head_seq=? AND archived_at IS NOT NULL AND deleting_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM runs WHERE tree_id=trees.tree_id AND end_seq IS NULL)`,
		sqliteTime(at), cleanup, target.TreeID, target.WorkspaceID, target.HeadSeq)
	return sqliteChanged(result, err, ErrTreeSeqConflict)
}

// PurgeTree releases ownership only after external cleanup has succeeded.
func (s *SQLiteStore) PurgeTree(ctx context.Context, treeID string) error {
	return s.PurgeTreeWithReceipt(ctx, treeID, nil)
}

func (s *SQLiteStore) PurgeTreeWithReceipt(ctx context.Context, treeID string, receipt *CommandResult) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "DELETE FROM trees WHERE tree_id=? AND deleting_at IS NOT NULL", treeID)
	if err := sqliteChanged(result, err, sql.ErrNoRows); err != nil {
		return err
	}
	if receipt != nil {
		if err := settleCommand(ctx, tx, *receipt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
