package modelcatalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	// DefaultContextWindow is used when the user did not set contextWindow and catalog lookup misses.
	DefaultContextWindow int64 = 262_144
	// DefaultMaxOutput is the fallback for providers that require an output limit, such as Anthropic.
	DefaultMaxOutput int64 = 65_536
	// MinFoldedContains is the minimum folded query length for unique-substring match.
	MinFoldedContains = 8
	CacheFilename     = "models.dev.json"
	CacheDirName      = "cache"
	SourceURL         = "https://models.dev/models.json"
	maxCatalogBytes   = 2 << 20
	fullSourceURL     = "https://models.dev/catalog.json"
	maxFullBytes      = 32 << 20
)

// Limits is context length and output cap from models.dev (or defaults).
type Limits struct {
	Context int64
	Output  int64
}

type catalogModel struct {
	ID    string `json:"id"`
	Limit *struct {
		Context *int64 `json:"context"`
		Output  int64  `json:"output,omitempty"`
	} `json:"limit"`
}

func (m catalogModel) valid() bool {
	return strings.TrimSpace(m.ID) != "" && m.Limit != nil && m.Limit.Context != nil && *m.Limit.Context >= 0 && m.Limit.Output >= 0
}

type entry struct {
	id      string
	segment string
	folded  string
	limits  Limits
}

// Catalog is an immutable model index. Its zero value uses the embedded models.
type Catalog struct {
	index *index
}

type index struct {
	byID      map[string]entry
	bySegment map[string][]entry
	byFolded  map[string][]entry
	all       []entry
	services  map[string][]service
	prices    map[priceKey]Price
}

var embedded = sync.OnceValue(func() *index {
	c, _ := parse(embeddedModels)
	return c
})

func parse(raw []byte) (*index, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || !utf8.Valid(raw) {
		return nil, errEmptyCatalog
	}
	var doc map[string]catalogModel
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return baseIndex(doc)
}

func baseIndex(doc map[string]catalogModel) (*index, error) {
	c := &index{
		byID:      make(map[string]entry, len(doc)),
		bySegment: make(map[string][]entry, len(doc)),
		byFolded:  make(map[string][]entry, len(doc)),
		all:       make([]entry, 0, len(doc)),
	}
	hasWindow := false
	for key, m := range doc {
		if strings.TrimSpace(key) == "" || !m.valid() {
			return nil, errors.New("invalid model catalog entry")
		}
		if !publicModel(m.ID) {
			continue
		}
		id := trimLower(m.ID)
		seg := lastSegment(id)
		e := entry{
			id:      m.ID,
			segment: seg,
			folded:  fold(seg),
			limits:  Limits{Context: *m.Limit.Context, Output: m.Limit.Output},
		}
		hasWindow = hasWindow || e.limits.Context > 0
		if old, ok := c.byID[id]; ok {
			if old.limits != e.limits {
				return nil, errors.New("conflicting model catalog limits")
			}
			e.id = min(old.id, e.id)
		}
		c.byID[id] = e
	}
	if !hasWindow {
		return nil, errEmptyCatalog
	}
	// Rank and deduplicate the full set before limiting display results.
	for _, id := range slices.Sorted(maps.Keys(c.byID)) {
		e := c.byID[id]
		c.bySegment[e.segment] = append(c.bySegment[e.segment], e)
		if e.folded != "" {
			c.byFolded[e.folded] = append(c.byFolded[e.folded], e)
		}
		c.all = append(c.all, e)
	}
	return c, nil
}

func lastSegment(id string) string {
	id = trimLower(id)
	if i := lastSlash(id); i >= 0 && i+1 < len(id) {
		return id[i+1:]
	}
	return id
}

func lastSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return i
		}
	}
	return -1
}

func trimLower(s string) string {
	return toLower(trimSpace(s))
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && s[start] <= ' ' {
		start++
	}
	for end > start && s[end-1] <= ' ' {
		end--
	}
	return s[start:end]
}

func toLower(s string) string {
	need := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			need = true
			break
		}
	}
	if !need {
		return s
	}
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}

func fold(s string) string {
	if s == "" {
		return ""
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b = append(b, c)
		}
	}
	return string(b)
}
