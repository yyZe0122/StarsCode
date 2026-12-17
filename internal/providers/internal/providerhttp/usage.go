package providerhttp

import (
	"cmp"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// TokenCounts keeps an explicit zero distinct from a missing counter. Stream
// frames report cumulative counts, so only replace fields present in a frame.
type TokenCounts struct {
	Input, Output, Total, CacheRead, CacheWrite, Reasoning *int64
}

func (c *TokenCounts) Merge(next TokenCounts) {
	c.Input = cmp.Or(next.Input, c.Input)
	c.Output = cmp.Or(next.Output, c.Output)
	c.Total = cmp.Or(next.Total, c.Total)
	c.CacheRead = cmp.Or(next.CacheRead, c.CacheRead)
	c.CacheWrite = cmp.Or(next.CacheWrite, c.CacheWrite)
	c.Reasoning = cmp.Or(next.Reasoning, c.Reasoning)
}

func (c TokenCounts) Usage() providerapi.Usage {
	var u providerapi.Usage
	set := func(field providerapi.UsageFields, dst *providerapi.TokenCount, src *int64) {
		if src != nil {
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
	return SplitInclusivePrompt(c.Usage())
}

// Keep the inclusive count for context packing even if the breakdown is
// impossible. Without a reported cache read it cannot form a hit-rate sample.
func SplitInclusivePrompt(u providerapi.Usage) providerapi.Usage {
	if u.CacheReadTokens < 0 || u.CacheReadTokens > u.InputTokens {
		u.CacheReadTokens = 0
		u.Reported &^= providerapi.UsageCacheRead
	} else {
		u.InputTokens -= u.CacheReadTokens
	}
	return u
}
