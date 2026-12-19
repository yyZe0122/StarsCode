package core

import (
	"encoding/json"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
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
