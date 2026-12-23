package core

import (
	"encoding/json"
	"math"
	"math/big"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func dispatchPrice(m *providerconfig.Resolved) *session.UsagePrice {
	price, ok := m.Catalog.Price(m.BaseURL, m.ModelID)
	if !ok {
		return nil
	}
	return &session.UsagePrice{Price: price, Gemini: m.Protocol == providerconfig.ProtocolGeminiGenerate}
}

// Host summaries and follow-ups send text independently of the caller's
// driver and attachments. A workflow planet can use media under "workflow".
func (s *treeState) textPriceEligible(row modelCallRecord) bool {
	if row.Purpose == "handoff" || row.Followup != nil {
		return true
	}
	call := s.calls[row.TaskID]
	if call.selection.Driver != driver.NativeID || row.Purpose == "drawing" {
		return false
	}
	if row.Purpose == "compact" {
		return true
	}
	if row.TaskID == s.view.TreeID {
		return !call.generateImage && (s.workflow != nil || !s.steerMedia)
	}
	if s.workflow != nil {
		node, ok := s.workflow.Graph.Node(s.workflow.InFlight)
		need, err := node.MediaRequirements()
		return ok && err == nil && need.Input == "" && need.Output == ""
	}
	return true
}

// Only the frozen quote participates in replay. The provider adapters split
// inclusive prompts before storage. PromptTokens adds those parts back once.
func (s modelSample) estimateUSD() *int64 {
	u, p := s.usage, s.price
	if p == nil || u.Cost.Currency != "" || !u.Has(providerapi.UsageInput) || !u.Has(providerapi.UsageOutput) {
		return nil
	}
	prompt, output, reasoning := u.PromptTokens(), u.OutputTokens, u.ReasoningTokens
	if p.Gemini {
		// Candidates exclude thoughts. Require the independent total to
		// rule out unaccounted tokens, e.g. tool-use prompt tokens.
		if !u.Has(providerapi.UsageTotal) || output > math.MaxInt64-reasoning {
			return nil
		}
		output += reasoning
	}
	if reasoning > output || prompt > math.MaxInt64-output || u.Has(providerapi.UsageTotal) && u.TotalTokens != prompt+output {
		return nil
	}
	rates := p.Rates
	for _, tier := range p.Tiers {
		if int64(prompt) <= tier.OverTokens {
			break
		}
		rates = tier.Rates
	}

	// For an exclusive input, a missing cache counter may hide additional
	// tokens. An inclusive count can use a flat price but cannot be split
	// across different rates without a breakdown.
	if !s.inclusive && (!u.Has(providerapi.UsageCacheRead) || !u.Has(providerapi.UsageCacheWrite)) {
		return nil
	}
	if u.InputTokens > 0 && (!u.Has(providerapi.UsageCacheRead) && differentRate(rates.Input, rates.CacheRead) ||
		!u.Has(providerapi.UsageCacheWrite) && differentRate(rates.Input, rates.CacheWrite)) {
		return nil
	}
	if !p.Gemini && output > 0 && !u.Has(providerapi.UsageReasoning) && differentRate(rates.Output, rates.Reasoning) {
		return nil
	}
	if rates.Reasoning == "" {
		rates.Reasoning = rates.Output
	}

	// USD per million tokens is also microdollars per token. Round the
	// complete, exact sum just once, including explicitly free calls.
	var sum big.Rat
	for _, part := range [...]struct {
		tokens providerapi.TokenCount
		rate   json.Number
	}{
		{u.InputTokens, rates.Input},
		{u.CacheReadTokens, rates.CacheRead},
		{u.CacheWriteTokens, rates.CacheWrite},
		{output - reasoning, rates.Output},
		{reasoning, rates.Reasoning},
	} {
		if part.tokens == 0 {
			continue
		}
		rate, ok := new(big.Rat).SetString(string(part.rate))
		if !ok {
			return nil
		}
		sum.Add(&sum, rate.Mul(rate, big.NewRat(int64(part.tokens), 1)))
	}
	sum.Add(&sum, big.NewRat(1, 2))
	micros := new(big.Int).Quo(sum.Num(), sum.Denom())
	if !micros.IsInt64() {
		return nil
	}
	return new(micros.Int64())
}

func differentRate(base, part json.Number) bool {
	if part == "" {
		return false
	}
	a, _ := new(big.Rat).SetString(string(base))
	b, _ := new(big.Rat).SetString(string(part))
	return a.Cmp(b) != 0
}
