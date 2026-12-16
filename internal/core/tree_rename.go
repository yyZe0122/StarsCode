package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type renameRecord struct {
	Title string `json:"title"`
}

func decodeRename(payload json.RawMessage) (renameRecord, error) {
	var raw json.RawMessage
	if err := decodeRecordFields(payload, map[string]any{"title": &raw}, nil); err != nil {
		return renameRecord{}, err
	}
	var r renameRecord
	if err := json.Unmarshal(raw, &r.Title); err != nil || !losslessBackendRef(raw, r.Title) || !localipc.ValidSessionTitle(r.Title) {
		return renameRecord{}, errors.New("invalid committed session title")
	}
	return r, nil
}

// Read backwards from the index scan's fixed head. Idle workflow decisions
// can intervene between a finished run and its renames. Confirm the original
// row without seeding a tree.
func (c *Core) renamedTitle(ctx context.Context, tree indexedSession) (string, error) {
	var latest session.TreeEvent
	for high := tree.headSeq; high > 1; high -= localipc.RootHistoryPageEvents {
		rows, err := c.historyRows(ctx, tree.TreeID, tree.headSeq, 2, high, true)
		if err != nil {
			return "", err
		}
		for _, row := range slices.Backward(rows) {
			if row.Type == rootRenamed {
				if latest.Seq == 0 {
					latest = row
				}
				continue
			}
			if latest.Seq == 0 || row.Type == workflowTerminated || row.Type == workflowResumeRejected || row.Type == contextChanged {
				continue
			}
			if row.Type != runFinished {
				return "", errStorage
			}
			rename, err := decodeRename(latest.Payload)
			if err != nil {
				return "", err
			}
			if _, err := c.confirmStoredEvent(ctx, tree.TreeID, latest); err != nil {
				return "", err
			}
			return rename.Title, nil
		}
	}
	if latest.Seq != 0 {
		return "", errStorage
	}
	return "", nil
}
