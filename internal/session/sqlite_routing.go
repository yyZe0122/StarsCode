package session

import (
	"context"
	"encoding/json"
	"reflect"
	"time"
)

// SaveRoutingUsage records only calls with no committed tree. The canonical
// payload retains the original timestamp spelling, while the index uses UTC
// at fixed precision. Reusing a call ID is safe only for the same payload.
func (s *SQLiteStore) SaveRoutingUsage(ctx context.Context, r RoutingUsage) error {
	if !r.Valid() || r.TreeID != "" {
		return ErrInvalidTreeInput
	}
	at, _ := time.Parse(time.RFC3339Nano, r.At)
	payload, err := json.Marshal(r)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO events(at,kind,payload,routing_call_id)
		VALUES(?,'routing',?,?) ON CONFLICT(routing_call_id) DO NOTHING`, sqliteTime(at), payload, r.CallID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 1 {
		return err
	}
	old, err := s.GetRoutingUsage(ctx, r.CallID)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(old, r) {
		return ErrTreeSeqConflict
	}
	return nil
}

const routingSQL = `SELECT routing_call_id,at,payload FROM events WHERE routing_call_id IS NOT NULL `

func scanRouting(row sqliteScanner) (RoutingUsage, error) {
	var id, at string
	var payload []byte
	if err := row.Scan(&id, &at, &payload); err != nil {
		return RoutingUsage{}, err
	}
	var r RoutingUsage
	if json.Unmarshal(payload, &r) != nil || r.TreeID != "" || r.CallID != id {
		return RoutingUsage{}, ErrTreeCorrupt
	}
	t, _ := time.Parse(time.RFC3339Nano, r.At)
	if sqliteTime(t) != at {
		return RoutingUsage{}, ErrTreeCorrupt
	}
	return r, nil
}

func (s *SQLiteStore) GetRoutingUsage(ctx context.Context, callID string) (RoutingUsage, error) {
	return scanRouting(s.db.QueryRowContext(ctx, routingSQL+"AND routing_call_id=?", callID))
}

// ListRoutingUsage shares the model usage cursor's call-ID order.
func (s *SQLiteStore) ListRoutingUsage(ctx context.Context, afterID string, limit int) ([]RoutingUsage, error) {
	if limit <= 0 {
		return nil, ErrInvalidTreeInput
	}
	return sqlitePage(ctx, s.db, scanRouting, routingSQL+"AND routing_call_id>? ORDER BY routing_call_id LIMIT ?", afterID, limit)
}

const routingRangeSQL = routingSQL +
	"AND (at,routing_call_id)>(?,?) AND at<? ORDER BY at,routing_call_id LIMIT ?"

// RoutingUsageRange pages through [from,to) in (time,call ID) order.
func (s *SQLiteStore) RoutingUsageRange(ctx context.Context, from, to time.Time, after *RoutingUsage, limit int) ([]RoutingUsage, error) {
	if !from.Before(to) || limit <= 0 {
		return nil, ErrInvalidTreeInput
	}
	start, id := sqliteTime(from), ""
	if after != nil {
		t, err := time.Parse(time.RFC3339Nano, after.At)
		if err != nil || t.Before(from) || !t.Before(to) {
			return nil, ErrInvalidTreeInput
		}
		start, id = sqliteTime(t), after.CallID
	}
	return sqlitePage(ctx, s.db, scanRouting, routingRangeSQL, start, id, sqliteTime(to), limit)
}
