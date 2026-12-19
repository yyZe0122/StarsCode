package session

import (
	"context"
	"database/sql"
	"math"
)

// RunDelta changes just the current run. The start event supplies InstanceID
// and Source. Subsequent events cannot change either or reopen a sealed run.
type RunDelta struct {
	RunID          string
	StartSeq       int64
	InstanceID     string
	Source         string
	State          string
	Summary        []byte
	CheckpointMeta *CheckpointMeta
}

type RunRow struct {
	RunDelta
	StartedAt string
	EndSeq    int64
	EndedAt   string
}

func (r RunDelta) key(treeID string) CheckpointKey {
	return CheckpointKey{TreeID: treeID, RunID: r.RunID, StartSeq: r.StartSeq}
}

func (r RunDelta) apply(ctx context.Context, tx *sql.Tx, treeID string, event TreeEvent, checkpoint []byte) error {
	if !treeIDPattern.MatchString(r.RunID) || (r.State != "running") != (event.Type == "run.finished") {
		return ErrInvalidTreeInput
	}
	if event.Type == "run.started" {
		if r.StartSeq != event.Seq || !treeIDPattern.MatchString(r.InstanceID) || r.Source == "" {
			return ErrInvalidTreeInput
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO runs
			(tree_id,run_id,instance_id,start_seq,started_at,source,state,summary)
			VALUES(?,?,?,?,?,?,?,?)`, treeID, r.RunID, r.InstanceID, r.StartSeq, event.At, r.Source, r.State, r.Summary); err != nil {
			return err
		}
	} else {
		result, err := tx.ExecContext(ctx, `UPDATE runs SET state=?1, summary=coalesce(?2,summary),
			end_seq=CASE WHEN ?1<>'running' THEN ?3 END, ended_at=CASE WHEN ?1<>'running' THEN ?4 END
			WHERE tree_id=?5 AND run_id=?6 AND start_seq=?7 AND end_seq IS NULL`,
			r.State, r.Summary, event.Seq, event.At, treeID, r.RunID, r.StartSeq)
		if err := sqliteChanged(result, err, ErrInvalidTreeInput); err != nil {
			return err
		}
	}
	if r.CheckpointMeta != nil {
		return writeRunCheckpoint(ctx, tx, r.key(treeID), r.CheckpointMeta.WorkspaceID, checkpoint)
	}
	return nil
}

type sqliteWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// SetRunCheckpoint also supports capture finalization, restoration evidence
// and retirement (nil meta) after a run ends. A node attempt has its own slot.
func (s *SQLiteStore) SetRunCheckpoint(ctx context.Context, key CheckpointKey, meta *CheckpointMeta) error {
	if !key.Valid() || key.NodeID != "" {
		return ErrInvalidTreeInput
	}
	if meta == nil {
		return writeRunCheckpoint(ctx, s.db, key, "", nil)
	}
	encoded, err := encodeRunCheckpoint(key, meta)
	if err != nil {
		return err
	}
	return writeRunCheckpoint(ctx, s.db, key, meta.WorkspaceID, encoded)
}

func encodeRunCheckpoint(key CheckpointKey, meta *CheckpointMeta) ([]byte, error) {
	if meta.CheckpointKey != key {
		return nil, ErrInvalidTreeInput
	}
	return EncodeCheckpoint(*meta)
}

func writeRunCheckpoint(ctx context.Context, db sqliteWriter, key CheckpointKey, workspaceID string, encoded []byte) error {
	result, err := db.ExecContext(ctx, `UPDATE runs SET checkpoint_meta=?1
		WHERE tree_id=?2 AND run_id=?3 AND start_seq=?4 AND EXISTS
		(SELECT 1 FROM trees WHERE tree_id=?2 AND (?1 IS NULL OR (deleting_at IS NULL AND workspace_id=?5)))`,
		encoded, key.TreeID, key.RunID, key.StartSeq, workspaceID)
	return sqliteChanged(result, err, ErrCheckpointUnavailable)
}

const runColumns = `r.tree_id,r.run_id,r.instance_id,r.start_seq,r.started_at,coalesce(r.end_seq,0),
	coalesce(r.ended_at,''),r.source,r.state,r.summary,r.checkpoint_meta,t.workspace_id`
const visibleRuns = ` FROM runs AS r JOIN trees AS t ON t.tree_id=r.tree_id
	WHERE t.deleting_at IS NULL AND r.tree_id=? `

func scanRun(row sqliteScanner) (RunRow, error) {
	var r RunRow
	var treeID, workspaceID string
	var encoded []byte
	if err := row.Scan(&treeID, &r.RunID, &r.InstanceID, &r.StartSeq, &r.StartedAt, &r.EndSeq, &r.EndedAt,
		&r.Source, &r.State, &r.Summary, &encoded, &workspaceID); err != nil {
		return RunRow{}, err
	}
	if encoded != nil {
		m, err := DecodeCheckpoint(encoded)
		if err != nil || m.CheckpointKey != r.key(treeID) || m.WorkspaceID != workspaceID {
			return RunRow{}, ErrCheckpointUnavailable
		}
		r.CheckpointMeta = &m
	}
	return r, nil
}

func (s *SQLiteStore) GetRun(ctx context.Context, treeID, runID string) (RunRow, error) {
	return scanRun(s.db.QueryRowContext(ctx, "SELECT "+runColumns+visibleRuns+"AND r.run_id=?", treeID, runID))
}

// ListRuns returns stored runs newest first, strictly before beforeStartSeq
// (zero starts at the newest). Historical views cut the straddling turn via
// ReadEvents at their fixed head, never via the current mutable summary.
func (s *SQLiteStore) ListRuns(ctx context.Context, treeID string, beforeStartSeq int64, limit int) ([]RunRow, error) {
	if beforeStartSeq < 0 || limit <= 0 {
		return nil, ErrInvalidTreeInput
	}
	through := beforeStartSeq - 1
	if beforeStartSeq == 0 {
		through = math.MaxInt64
	}
	return sqlitePage(ctx, s.db, scanRun, "SELECT "+runColumns+visibleRuns+
		"AND r.start_seq<=? ORDER BY r.start_seq DESC LIMIT ?", treeID, through, limit)
}

// TurnItemRow contains a location and projection metadata, not a copy of
// the accumulated response. Merged text extends the same item in place.
type TurnItemRow struct {
	RunID     string
	Section   string
	ItemIndex int64
	Kind      string
	FirstSeq  int64
	LastSeq   int64
	TextBytes int64
	Meta      []byte
}

func (i TurnItemRow) apply(ctx context.Context, tx *sql.Tx, treeID string, seq int64) error {
	if i.LastSeq != seq || i.Kind == "" {
		return ErrInvalidTreeInput
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO turn_items
		(tree_id,run_id,section,item_index,kind,first_seq,last_seq,text_bytes,meta)
		SELECT ?1,?2,?3,?4,?5,?6,?7,?8,?9 FROM runs
		WHERE tree_id=?1 AND run_id=?2 AND start_seq<=?6 AND (end_seq IS NULL OR end_seq>=?7)
		ON CONFLICT(tree_id,run_id,section,item_index) DO UPDATE SET
			last_seq=excluded.last_seq, text_bytes=excluded.text_bytes, meta=excluded.meta
		WHERE first_seq=excluded.first_seq AND kind=excluded.kind
			AND last_seq<excluded.last_seq AND text_bytes<=excluded.text_bytes`,
		treeID, i.RunID, i.Section, i.ItemIndex, i.Kind, i.FirstSeq, i.LastSeq, i.TextBytes, i.Meta)
	return sqliteChanged(result, err, ErrInvalidTreeInput)
}

const visibleItems = `SELECT i.run_id,i.section,i.item_index,i.kind,i.first_seq,i.last_seq,i.text_bytes,i.meta
	FROM turn_items AS i JOIN trees AS t ON t.tree_id=i.tree_id
	WHERE t.deleting_at IS NULL AND i.tree_id=? AND i.run_id=? AND i.section=? `

func scanTurnItem(row sqliteScanner) (TurnItemRow, error) {
	var i TurnItemRow
	err := row.Scan(&i.RunID, &i.Section, &i.ItemIndex, &i.Kind, &i.FirstSeq, &i.LastSeq, &i.TextBytes, &i.Meta)
	return i, err
}

func (s *SQLiteStore) GetTurnItem(ctx context.Context, treeID, runID, section string, index int64) (TurnItemRow, error) {
	return scanTurnItem(s.db.QueryRowContext(ctx, visibleItems+"AND i.item_index=?", treeID, runID, section, index))
}

func (s *SQLiteStore) ListTurnItems(ctx context.Context, treeID, runID, section string, firstIndex int64, limit int) ([]TurnItemRow, error) {
	if firstIndex < 0 || limit <= 0 || section != "body" && section != "process" {
		return nil, ErrInvalidTreeInput
	}
	return sqlitePage(ctx, s.db, scanTurnItem, visibleItems+"AND i.item_index>=? ORDER BY i.item_index LIMIT ?",
		treeID, runID, section, firstIndex, limit)
}
