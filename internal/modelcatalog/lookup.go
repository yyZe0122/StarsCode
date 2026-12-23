package modelcatalog

import (
	"slices"
	"strings"
)

const MaxCandidates = 8

// Candidate contains only public catalog identifiers and local limit metadata.
type Candidate struct {
	Basis, ProviderID, ModelID, CanonicalID string
	Limits
}

// Lookup is the base catalog lookup, including the standalone driver fallback.
func (c Catalog) Lookup(query string) Limits {
	if lim, ok := c.Match(query); ok {
		return lim
	}
	return Limits{Context: DefaultContextWindow, Output: DefaultMaxOutput}
}

func (c Catalog) models() *index {
	if c.index != nil {
		return c.index
	}
	return embedded()
}

func (c Catalog) Match(query string) (Limits, bool) {
	return lookup(c.models(), query)
}

func lookup(c *index, query string) (Limits, bool) {
	rows, ok := c.search(query, "", nil, false)
	if !ok {
		return Limits{}, false
	}
	return rows[0].Limits, true
}

// MatchService and Candidates use the same ranking and ambiguity decision.
// Only a requested detail view needs the additional keyword scan.
func (c Catalog) MatchService(base, model string) (Limits, bool) {
	index := c.models()
	rows, ok := index.search(model, base, index.aliases(model), false)
	if !ok {
		return Limits{}, false
	}
	return rows[0].Limits, true
}

func (c Catalog) Candidates(base, model string) []Candidate {
	index := c.models()
	rows, _ := index.search(model, base, index.aliases(model), true)
	return rows
}

func (c *index) search(model, base string, aliases []service, suggest bool) ([]Candidate, bool) {
	q := trimLower(model)
	if c == nil || q == "" {
		return nil, false
	}
	if len(aliases) > 0 {
		if api := endpoint(base); api != "" {
			if rows, ok := c.serviceMatches(aliases, api, model); len(rows) > 0 {
				return rows, ok
			}
		}
	}
	if e, found := c.byID[q]; found {
		return baseMatches([]entry{e}, "exact", true)
	}
	if _, rest, found := strings.Cut(q, "/"); found {
		if e, exists := c.byID[rest]; exists {
			return baseMatches([]entry{e}, "segment", true)
		}
		q = rest
	}
	seg := lastSegment(q)
	if hits := c.bySegment[seg]; len(hits) == 1 {
		return baseMatches(hits, "segment", true)
	}
	if len(aliases) > 0 {
		return c.serviceMatches(aliases, "", model)
	}
	if hits := c.bySegment[seg]; len(hits) > 1 {
		return baseMatches(hits, "segment", false)
	}
	folded := fold(seg)
	if folded == "" {
		return nil, false
	}
	var dated, contains []entry
	strong := len(folded) >= MinFoldedContains
	prefix := seg + "-"
	for _, e := range c.all {
		if suffix, ok := strings.CutPrefix(e.segment, prefix); ok && dateSuffix(suffix) {
			dated = append(dated, e)
		}
		if strong && strings.Contains(e.folded, folded) {
			contains = append(contains, e)
		}
	}
	if len(dated) > 0 {
		return baseMatches(dated, "date", strong)
	}
	if hits := c.byFolded[folded]; len(hits) != 0 {
		return baseMatches(hits, "folded", strong)
	}
	if len(contains) > 0 {
		return baseMatches(contains, "substring", true)
	}
	if suggest {
		return baseMatches(c.keywords(seg), "keyword", false)
	}
	return nil, false
}

func baseMatches(hits []entry, basis string, automatic bool) ([]Candidate, bool) {
	var rows []Candidate
	for _, e := range hits {
		if e.limits.Context > 0 {
			rows = append(rows, Candidate{Basis: basis, ModelID: e.id, Limits: e.limits})
			if len(rows) == MaxCandidates {
				break
			}
		}
	}
	return rows, automatic && len(hits) == 1 && len(rows) == 1
}

func dateSuffix(s string) bool {
	if len(s) < 4 {
		return false
	}
	for i := range 4 {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func (c *index) keywords(query string) []entry {
	split := func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') }
	parts := strings.FieldsFunc(query, split)
	if !slices.ContainsFunc(parts, func(part string) bool { return len(part) > 1 }) {
		return nil
	}
	var hits []entry
	for _, e := range c.all {
		words := strings.FieldsFunc(e.segment, split)
		if !slices.ContainsFunc(parts, func(part string) bool { return !slices.Contains(words, part) }) {
			hits = append(hits, e)
		}
	}
	return hits
}
