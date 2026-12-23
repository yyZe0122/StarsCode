package session

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// UsagePrice freezes only the numeric rates and the output counting rule.
// Gemini reports candidate and thought tokens separately.
type UsagePrice struct {
	modelcatalog.Price
	Gemini bool `json:"gemini"`
}

// The canonical form also rejects duplicate fields, quoted numbers,
// missing thresholds and extensions within individual tiers.
func (p *UsagePrice) UnmarshalJSON(data []byte) error {
	type record UsagePrice
	var decoded record
	if json.Unmarshal(data, &decoded) != nil || !decoded.Price.Valid() {
		return ErrTreeCorrupt
	}
	encoded, err := json.Marshal(decoded)
	if err != nil || !bytes.Equal(encoded, data) {
		return ErrTreeCorrupt
	}
	*p = UsagePrice(decoded)
	return nil
}

func (p *UsagePrice) ValidFor(inclusive bool) bool {
	return p == nil || (inclusive || !p.Gemini) && p.Price.Valid()
}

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
	Price        *UsagePrice       `json:"price,omitempty"`
}

func (r RoutingUsage) Valid() bool {
	_, err := time.Parse(time.RFC3339Nano, r.At)
	return treeIDPattern.MatchString(r.CallID) && treeTimePattern.MatchString(r.At) && err == nil && len(r.WorkspaceKey) == 64 &&
		(r.TreeID == "" || treeIDPattern.MatchString(r.TreeID)) && r.ProviderID != "" && r.ModelID != "" && r.ModelRef != "" && r.Purpose == "routing" &&
		r.Price.ValidFor(r.Inclusive)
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
