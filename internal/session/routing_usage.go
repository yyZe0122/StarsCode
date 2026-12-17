package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// A route that leads to a new tree is embedded in its first commit, so
// deletion, fixed-head replay and crash recovery share the tree's boundary.
// Only dispatches without that commit enter the independent namespace.
type RoutingUsage struct {
	CallID       string            `json:"call_id"`
	At           string            `json:"at"`
	WorkspaceKey string            `json:"workspace_key"`
	TreeID       string            `json:"tree_id,omitempty"`
	ProviderID   string            `json:"provider_id"`
	ModelRef     string            `json:"model_ref"`
	ModelID      string            `json:"model_id"`
	Purpose      string            `json:"purpose"`
	Inclusive    bool              `json:"inclusive_prompt"`
	Failed       bool              `json:"failed"`
	Usage        providerapi.Usage `json:"usage"`
}

func (r RoutingUsage) Valid() bool {
	_, err := time.Parse(time.RFC3339Nano, r.At)
	return treeIDPattern.MatchString(r.CallID) && treeTimePattern.MatchString(r.At) && err == nil && len(r.WorkspaceKey) == 64 &&
		(r.TreeID == "" || treeIDPattern.MatchString(r.TreeID)) && r.ProviderID != "" && r.ModelID != "" && r.ModelRef != "" && r.Purpose == "routing"
}

// This private storage type has exactly one canonical representation.
// Reject duplicate keys, ignored extensions and missing required zeroes.
func (r *RoutingUsage) UnmarshalJSON(data []byte) error {
	type record RoutingUsage
	var decoded record
	if json.Unmarshal(data, &decoded) != nil || !RoutingUsage(decoded).Valid() {
		return ErrTreeCorrupt
	}
	encoded, err := json.Marshal(decoded)
	if err != nil || !bytes.Equal(encoded, data) {
		return ErrTreeCorrupt
	}
	*r = RoutingUsage(decoded)
	return nil
}

type RoutingLog struct{ log *TreeLog }

func OpenRoutingLog(configDir string, memory bool) (*RoutingLog, error) {
	if memory {
		return &RoutingLog{NewMemoryTreeLog()}, nil
	}
	log, err := OpenTreeLog(configDir)
	if err != nil {
		return nil, err
	}
	log.dir = filepath.Join(filepath.Dir(log.dir), "routing")
	return &RoutingLog{log}, nil
}

func (l *RoutingLog) Save(ctx context.Context, r RoutingUsage) error {
	if !r.Valid() || r.TreeID != "" {
		return ErrInvalidTreeInput
	}
	payload, err := json.Marshal(r)
	if err != nil {
		return err
	}
	event, err := l.log.AppendEvent(ctx, r.CallID, 0, "routing", payload)
	if errors.Is(err, ErrTreeCommitUnknown) {
		_, err = l.log.ConfirmEvent(ctx, r.CallID, event)
	}
	if errors.Is(err, ErrTreeSeqConflict) {
		if old, e := l.Read(ctx, r.CallID); e == nil && old == r {
			return nil
		}
	}
	return err
}

func (l *RoutingLog) Scan(ctx context.Context, match func(string) bool, visit func(string)) (bool, error) {
	return l.log.ScanExecutionHeads(ctx, func(id string, first TreeEvent) (bool, error) {
		return match(id), nil
	}, func(h TreeSummary, _ int64) { visit(h.TreeID) })
}

func (l *RoutingLog) Read(ctx context.Context, id string) (RoutingUsage, error) {
	var r RoutingUsage
	snapshot, err := l.log.openPageSnapshot(ctx, id)
	if err != nil {
		return r, err
	}
	defer snapshot.Close()
	if snapshot.head.Seq != 1 {
		return r, ErrTreeCorrupt
	}
	page, err := snapshot.Next(ctx, 1)
	if err != nil {
		return r, err
	}
	event := page[0]
	if event.Type != "routing" || event.Seq != 1 || json.Unmarshal(event.Payload, &r) != nil || r.TreeID != "" || r.CallID != id {
		return RoutingUsage{}, ErrTreeCorrupt
	}
	return r, nil
}
