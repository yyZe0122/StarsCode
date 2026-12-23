package providerhttp

import (
	"cmp"
	"encoding/json"
	"math"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// TokenCounts keeps an explicit zero distinct from a missing counter. Stream
// frames report cumulative counts, so only replace fields present in a frame.
type TokenCounts struct {
	Input, Output, Total, CacheRead, CacheWrite, Reasoning *int64
	Cost                                                   providerapi.Cost
}

func (c *TokenCounts) Merge(next TokenCounts) {
	latest := func(old, n *int64) *int64 {
		if n != nil && *n >= 0 {
			return n
		}
		return old
	}
	c.Input = latest(c.Input, next.Input)
	c.Output = latest(c.Output, next.Output)
	c.Total = latest(c.Total, next.Total)
	c.Reasoning = latest(c.Reasoning, next.Reasoning)
	// An invalid breakdown must invalidate the split, even after a valid one.
	c.CacheRead = cmp.Or(next.CacheRead, c.CacheRead)
	c.CacheWrite = cmp.Or(next.CacheWrite, c.CacheWrite)
	c.Cost = cmp.Or(next.Cost, c.Cost)
}

func (c TokenCounts) Usage() providerapi.Usage {
	u := providerapi.Usage{Cost: c.Cost}
	set := func(field providerapi.UsageFields, dst *providerapi.TokenCount, src *int64) {
		if src != nil && *src >= 0 {
			u.Reported |= field
			*dst = providerapi.TokenCount(*src)
		}
	}
	set(providerapi.UsageInput, &u.InputTokens, c.Input)
	set(providerapi.UsageOutput, &u.OutputTokens, c.Output)
	set(providerapi.UsageTotal, &u.TotalTokens, c.Total)
	set(providerapi.UsageCacheRead, &u.CacheReadTokens, c.CacheRead)
	set(providerapi.UsageCacheWrite, &u.CacheWriteTokens, c.CacheWrite)
	set(providerapi.UsageReasoning, &u.ReasoningTokens, c.Reasoning)
	return u
}

// OpenAI and Gemini include cached tokens in the prompt count.
func (c TokenCounts) InclusivePromptUsage() providerapi.Usage {
	if c.CacheRead != nil && *c.CacheRead < 0 || c.CacheWrite != nil && *c.CacheWrite < 0 {
		c.CacheRead, c.CacheWrite = nil, nil
	}
	return SplitInclusivePrompt(c.Usage())
}

// An invalid optional breakdown invalidates the split, not the message.
func CacheWrite(raw json.RawMessage) *int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var n int64
	if json.Unmarshal(raw, &n) != nil {
		n = -1
	}
	return &n
}

// Keep the inclusive count for context packing even if the breakdown is
// impossible. Without a reported cache read it cannot form a hit-rate sample.
func SplitInclusivePrompt(u providerapi.Usage) providerapi.Usage {
	if u.CacheReadTokens < 0 || u.CacheWriteTokens < 0 || u.CacheReadTokens > math.MaxInt64-u.CacheWriteTokens ||
		u.Has(providerapi.UsageInput) && u.CacheReadTokens+u.CacheWriteTokens > u.InputTokens {
		u.CacheReadTokens, u.CacheWriteTokens = 0, 0
		u.Reported &^= providerapi.UsageCacheRead | providerapi.UsageCacheWrite
	} else if u.Has(providerapi.UsageInput) {
		u.InputTokens -= u.CacheReadTokens + u.CacheWriteTokens
	}
	return u
}

// OpenRouter charges usage.cost in USD credits. Never infer the unit from
// the model, provider name, an arbitrary compatible host or a redirect.
func OpenRouterCost(response *http.Response, path string, raw json.RawMessage) providerapi.Cost {
	if len(raw) == 0 || len(raw) > 64 || raw[0] < '0' || raw[0] > '9' || response.Request == nil {
		return providerapi.Cost{}
	}
	req := response.Request
	u := req.URL
	if u == nil || req.Response != nil || u.Scheme != "https" || u.User != nil ||
		req.Host != "" && !strings.EqualFold(req.Host, u.Host) ||
		!strings.EqualFold(u.Host, "openrouter.ai") && !strings.EqualFold(u.Host, "openrouter.ai:443") ||
		u.EscapedPath() != path || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return providerapi.Cost{}
	}
	// Bound the exponent before exact decimal arithmetic. Round only once,
	// half up, preserving a reported zero even below one microdollar.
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
