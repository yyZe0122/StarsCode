package antigravity

import (
	"encoding/json"
	"math"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Only DONE agent_response carries a per-step charge. The result covers
// the entire conversation, including turns dispatched by other clients.
func responseUsage(fields providerconfig.Fields) *providerapi.Usage {
	var u providerapi.Usage
	for _, f := range [...]struct {
		key  string
		flag providerapi.UsageFields
		dst  *providerapi.TokenCount
	}{
		{"input_tokens", providerapi.UsageInput, &u.InputTokens},
		{"output_tokens", providerapi.UsageOutput, &u.OutputTokens},
		{"total_tokens", providerapi.UsageTotal, &u.TotalTokens},
		{"cache_read_tokens", providerapi.UsageCacheRead, &u.CacheReadTokens},
		{"thinking_tokens", providerapi.UsageReasoning, &u.ReasoningTokens},
	} {
		value, present := fields[f.key]
		if !present && f.flag == providerapi.UsageReasoning {
			continue
		}
		number, _ := value.(json.Number)
		n, err := number.Int64()
		if err != nil || n < 0 {
			return nil
		}
		*f.dst = providerapi.TokenCount(n)
		u.Reported |= f.flag
	}
	if u.TotalTokens-u.InputTokens != u.OutputTokens || u.ReasoningTokens > u.OutputTokens ||
		u.CacheReadTokens > math.MaxInt64-u.TotalTokens {
		return nil
	}
	u.TotalTokens += u.CacheReadTokens
	return &u
}

// Establish ownership before considering usage or progress, including
// when publication is withheld pending the handoff receipt.
func (p *streamProjection) observe(step stepUpdate, seen bool) {
	switch {
	case len(p.steps) == 0:
		p.unowned = step.kind != "user_input" || !step.done ||
			!p.resumed && step.index != 0 || p.resumed && step.index <= p.priorStep
	case seen:
		if step.index != p.current {
			p.unowned = true
		}
	case step.kind == "user_input" || !p.steps[p.current].done || step.index != p.current+1:
		p.unowned = true
	}
	p.current = step.index
	switch step.kind {
	case "user_input":
	case "system_message":
		if !step.done || p.responses != 0 {
			p.complex = true
		}
	case "agent_response":
		if !step.done {
			return
		}
		p.responses++
		if p.responses == 1 {
			p.usage = step.usage
			return
		}
		// Each counter is bounded by its step total. One missing step
		// makes the whole charge unknown, never a smaller partial bill.
		u, next := p.usage, step.usage
		if u == nil || next == nil || next.TotalTokens > math.MaxInt64-u.TotalTokens {
			p.usage = nil
			return
		}
		u.InputTokens += next.InputTokens
		u.OutputTokens += next.OutputTokens
		u.CacheReadTokens += next.CacheReadTokens
		u.TotalTokens += next.TotalTokens
		u.Reported &= next.Reported
		if u.Reported&providerapi.UsageReasoning == 0 {
			u.ReasoningTokens = 0
		} else {
			u.ReasoningTokens += next.ReasoningTokens
		}
	default:
		p.complex = true
	}
}
