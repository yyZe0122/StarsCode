package claude

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// These are session totals, including other models and restored history.
// Only the separate result.usage stream belongs to the current turn.
type UsageSnapshot struct {
	TotalCost providerapi.Cost
	Models    map[string]ModelUsage
}

type ModelUsage struct {
	Usage             providerapi.Usage
	ContextWindow     providerapi.TokenCount
	MaxOutputTokens   providerapi.TokenCount
	WebSearchRequests int64
}

// UsageSnapshot returns the last SDK estimate after RunTurn returns.
func (h *Handle) UsageSnapshot() UsageSnapshot { return h.usageSnapshot }

type resultCounts struct {
	Input      *providerapi.TokenCount `json:"input_tokens"`
	Output     *providerapi.TokenCount `json:"output_tokens"`
	Total      *providerapi.TokenCount `json:"total_tokens"`
	CacheWrite *providerapi.TokenCount `json:"cache_creation_input_tokens"`
	CacheRead  *providerapi.TokenCount `json:"cache_read_input_tokens"`
	Reasoning  *providerapi.TokenCount `json:"reasoning_tokens"`
}

func (c resultCounts) usage() (providerapi.Usage, bool) {
	var u providerapi.Usage
	var known providerapi.TokenCount
	for _, field := range []struct {
		src  *providerapi.TokenCount
		dst  *providerapi.TokenCount
		flag providerapi.UsageFields
	}{
		{c.Input, &u.InputTokens, providerapi.UsageInput},
		{c.Output, &u.OutputTokens, providerapi.UsageOutput},
		{c.CacheRead, &u.CacheReadTokens, providerapi.UsageCacheRead},
		{c.CacheWrite, &u.CacheWriteTokens, providerapi.UsageCacheWrite},
		{c.Reasoning, &u.ReasoningTokens, providerapi.UsageReasoning},
	} {
		if field.src == nil {
			continue
		}
		count := *field.src
		if count < 0 {
			return providerapi.Usage{}, false
		}
		*field.dst = count
		u.Reported |= field.flag
		if field.flag != providerapi.UsageReasoning {
			if count > math.MaxInt64-known {
				return providerapi.Usage{}, false
			}
			known += count
		}
	}
	total, complete := u.ExclusiveTotal()
	if c.Total != nil {
		if *c.Total < known || complete && *c.Total != total {
			return providerapi.Usage{}, false
		}
		total = *c.Total
	}
	if complete || c.Total != nil {
		u.TotalTokens, u.Reported = total, u.Reported|providerapi.UsageTotal
	}
	return u, true
}

func (h *Handle) resultUsage(frame streamFrame) (*providerapi.Usage, error) {
	var counts resultCounts
	if len(frame.Usage) != 0 && json.Unmarshal(frame.Usage, &counts) != nil {
		return nil, providerapi.WithFailure(errors.New("invalid Claude Code result usage"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	usage, ok := counts.usage()
	if !ok {
		return nil, providerapi.WithFailure(errors.New("invalid Claude Code result token counts"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	total := usdCost(frame.TotalCostUSD)
	h.usageSnapshot = UsageSnapshot{TotalCost: total, Models: modelUsage(frame.ModelUsage)}
	// A resumed SDK result can include spend from before this process.
	// With no matching baseline or a reset, retain only the snapshot.
	if !h.resuming {
		usage.Cost = total
	} else if total.Currency == "USD" && h.priorCost.Currency == "USD" && h.priorCost.Valid() && total.Micros >= h.priorCost.Micros {
		usage.Cost = providerapi.Cost{Currency: "USD", Micros: total.Micros - h.priorCost.Micros}
	}
	if usage.Reported == 0 && usage.Cost.Currency == "" {
		return nil, nil
	}
	return &usage, nil
}

func modelUsage(raw json.RawMessage) map[string]ModelUsage {
	var rows map[string]struct {
		Input         *providerapi.TokenCount `json:"inputTokens"`
		Output        *providerapi.TokenCount `json:"outputTokens"`
		Total         *providerapi.TokenCount `json:"totalTokens"`
		CacheRead     *providerapi.TokenCount `json:"cacheReadInputTokens"`
		CacheWrite    *providerapi.TokenCount `json:"cacheCreationInputTokens"`
		Thinking      *providerapi.TokenCount `json:"thinkingTokens"`
		ContextWindow providerapi.TokenCount  `json:"contextWindow"`
		MaxOutput     providerapi.TokenCount  `json:"maxOutputTokens"`
		WebSearch     int64                   `json:"webSearchRequests"`
		Cost          json.RawMessage         `json:"costUSD"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &rows) != nil || len(rows) == 0 {
		return nil
	}
	models := make(map[string]ModelUsage, len(rows))
	for model, row := range rows {
		counts := resultCounts{Input: row.Input, Output: row.Output, Total: row.Total, CacheRead: row.CacheRead, CacheWrite: row.CacheWrite, Reasoning: row.Thinking}
		u, ok := counts.usage()
		if !ok || !ValidModelID(model) || !driver.SelectionValue(model) || row.ContextWindow < 0 || row.MaxOutput < 0 || row.WebSearch < 0 {
			return nil // Never turn an invalid multi-model snapshot into a single-model reading.
		}
		u.Cost = usdCost(row.Cost)
		models[model] = ModelUsage{Usage: u, ContextWindow: row.ContextWindow, MaxOutputTokens: row.MaxOutput, WebSearchRequests: row.WebSearch}
	}
	return models
}

// Round the decimal SDK estimate once, before differencing. Bound numeric
// input before exact arithmetic and never convert an overflowing float to int.
func usdCost(raw json.RawMessage) providerapi.Cost {
	if len(raw) == 0 || len(raw) > 64 || raw[0] < '0' || raw[0] > '9' {
		return providerapi.Cost{}
	}
	value, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || value > 1e13 {
		return providerapi.Cost{}
	}
	if value < 1e-7 {
		return providerapi.Cost{Currency: "USD"}
	}
	amount, ok := new(big.Rat).SetString(string(raw))
	if !ok {
		return providerapi.Cost{}
	}
	amount.Mul(amount, big.NewRat(1_000_000, 1))
	amount.Add(amount, big.NewRat(1, 2))
	micros := new(big.Int).Quo(amount.Num(), amount.Denom())
	if !micros.IsInt64() {
		return providerapi.Cost{}
	}
	return providerapi.Cost{Currency: "USD", Micros: micros.Int64()}
}
