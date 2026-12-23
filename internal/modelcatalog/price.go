package modelcatalog

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
)

// Rates are USD per million tokens. The empty string means that a rate was
// not reported. Only a number (including an explicit 0) is a known price.
type Rates struct {
	Input      json.Number `json:"input,omitempty"`
	Output     json.Number `json:"output,omitempty"`
	CacheRead  json.Number `json:"cache_read,omitempty"`
	CacheWrite json.Number `json:"cache_write,omitempty"`
	Reasoning  json.Number `json:"reasoning,omitempty"`
}

type PriceTier struct {
	OverTokens int64 `json:"over_tokens"`
	Rates
}

// Price is a detached quote for one exact offering. Use the last tier whose
// threshold is strictly exceeded. A tier has its own complete set of rates.
type Price struct {
	Rates
	Tiers []PriceTier `json:"tiers,omitempty"`
}

// Bound decimal work both when ingesting the directory and when reading a
// recorded quote. Never convert to floating point or round to zero.
var rateNumber = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?([Ee][+-]?[0-9]{1,2})?$`)

func (r Rates) valid() bool {
	if r.Input == "" || r.Output == "" {
		return false
	}
	for _, n := range [...]json.Number{r.Input, r.Output, r.CacheRead, r.CacheWrite, r.Reasoning} {
		if n != "" && (len(n) > 64 || !rateNumber.MatchString(string(n))) {
			return false
		}
	}
	return true
}

func (p Price) Valid() bool {
	if !p.Rates.valid() || len(p.Tiers) > 64 {
		return false
	}
	last := int64(-1)
	for _, tier := range p.Tiers {
		if tier.OverTokens <= last || !tier.Rates.valid() {
			return false
		}
		last = tier.OverTokens
	}
	return true
}

type priceKey struct{ api, model string }

// Price deliberately bypasses all limit aliases and fuzzy matching. Duplicate
// endpoints are ambiguous even when their prices happen to agree.
func (c Catalog) Price(baseURL, modelID string) (Price, bool) {
	if c.index == nil || c.index.prices == nil {
		return Price{}, false
	}
	p := c.index.prices[priceKey{endpoint(baseURL), modelID}]
	if !p.Valid() {
		return Price{}, false
	}
	p.Tiers = slices.Clone(p.Tiers)
	return p, true
}

// Keep only fields used by the estimator. Read actual JSON numbers only:
// json.Unmarshal into json.Number also accepts quoted numeric strings.
type rateFields struct {
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output"`
	CacheRead  json.RawMessage `json:"cache_read,omitempty"`
	CacheWrite json.RawMessage `json:"cache_write,omitempty"`
	Reasoning  json.RawMessage `json:"reasoning,omitempty"`
}

type costFields struct {
	rateFields
	Tiers []struct {
		rateFields
		Tier struct {
			Type string `json:"type"`
			Size *int64 `json:"size"`
		} `json:"tier"`
	} `json:"tiers,omitempty"`
	Over200K *rateFields `json:"context_over_200k,omitempty"`
}

func (f rateFields) rates() Rates {
	return Rates{
		Input: json.Number(f.Input), Output: json.Number(f.Output),
		CacheRead: json.Number(f.CacheRead), CacheWrite: json.Number(f.CacheWrite),
		Reasoning: json.Number(f.Reasoning),
	}
}

func parsePrice(cost *costFields) (Price, bool) {
	p := Price{Rates: cost.rates()}
	if len(cost.Tiers) > 64 {
		return Price{}, false
	}
	for _, row := range cost.Tiers {
		if row.Tier.Type != "context" || row.Tier.Size == nil {
			return Price{}, false
		}
		p.Tiers = append(p.Tiers, PriceTier{*row.Tier.Size, row.rates()})
	}
	slices.SortFunc(p.Tiers, func(a, b PriceTier) int { return cmp.Compare(a.OverTokens, b.OverTokens) })
	// The approximate 200k field must not override an exact threshold.
	if len(cost.Tiers) == 0 && cost.Over200K != nil {
		p.Tiers = []PriceTier{{200_000, cost.Over200K.rates()}}
	}
	return p, p.Valid()
}
