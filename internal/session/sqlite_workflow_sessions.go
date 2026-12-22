package session

import (
	"context"
	"strings"
)

// WorkflowRunHead identifies the last run in one committed trees.summary.
type WorkflowRunHead struct {
	TreeID, RunID string
	HeadSeq       int64
}

type WorkflowRunWindow struct {
	InstanceID, State string
	StartSeq, EndSeq  int64
	Events            []TreeEvent
}

// WorkflowRunWindows reads only the markers for the requested prefixes. A run
// may have finished since the index scan. Never expose that later settlement.
// Missing, superseded at the requested head, or deleting rows have no entry.
func (s *SQLiteStore) WorkflowRunWindows(ctx context.Context, heads []WorkflowRunHead) (map[string]WorkflowRunWindow, error) {
	if len(heads) == 0 {
		return nil, nil
	}
	args := make([]any, 0, 3*len(heads))
	for _, h := range heads {
		args = append(args, h.TreeID, h.RunID, h.HeadSeq)
	}
	values := strings.TrimSuffix(strings.Repeat("(?,?,?),", len(heads)), ",")
	rows, err := s.db.QueryContext(ctx, `WITH wanted(tree_id,run_id,head) AS (VALUES `+values+`)
		SELECT w.tree_id,r.instance_id,r.start_seq,
			CASE WHEN r.end_seq<=w.head THEN r.end_seq ELSE 0 END,
			CASE WHEN r.end_seq<=w.head THEN r.state ELSE 'running' END,
			coalesce(e.seq,0),coalesce(e.at,''),coalesce(e.kind,''),e.payload
		FROM wanted w
		JOIN trees t ON t.tree_id=w.tree_id AND t.deleting_at IS NULL AND t.head_seq>=w.head
		JOIN runs r ON r.tree_id=w.tree_id AND r.run_id=w.run_id AND r.start_seq=(
			SELECT max(start_seq) FROM runs WHERE tree_id=w.tree_id AND start_seq<=w.head)
		JOIN events first ON first.tree_id=w.tree_id AND first.seq=r.start_seq AND first.kind='run.started'
		JOIN events head ON head.tree_id=w.tree_id AND head.seq=w.head
		LEFT JOIN events e ON e.tree_id=w.tree_id AND e.seq BETWEEN r.start_seq AND w.head
			AND (e.kind IN ('run.finished','workflow.complete_requested','workflow.resume_rejected','workflow.terminated')
				OR (e.kind='workflow.supplemented' AND e.seq>r.end_seq))
		ORDER BY w.tree_id,e.seq`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	windows := make(map[string]WorkflowRunWindow, len(heads))
	for rows.Next() {
		var id string
		var w WorkflowRunWindow
		var e TreeEvent
		var payload []byte
		if err := rows.Scan(&id, &w.InstanceID, &w.StartSeq, &w.EndSeq, &w.State, &e.Seq, &e.At, &e.Type, &payload); err != nil {
			return nil, err
		}
		if e.Seq != 0 {
			if !validTime(e.At) || validateJSON(payload) != nil {
				e.Type = "" // Let the caller reject this tree without dropping the page.
			}
			e.Payload = payload
			w.Events = append(windows[id].Events, e)
		}
		windows[id] = w
	}
	return windows, rows.Err()
}

// VisibleTrees rechecks a page after reading private title and template files
// outside the database. Appends preserve the prefix, deletion invalidates it.
func (s *SQLiteStore) VisibleTrees(ctx context.Context, ids []string) (map[string]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	rows, err := s.db.QueryContext(ctx, "SELECT tree_id FROM trees WHERE deleting_at IS NULL AND tree_id IN ("+marks+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	visible := make(map[string]bool, len(ids))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		visible[id] = true
	}
	return visible, rows.Err()
}
