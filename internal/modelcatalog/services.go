package modelcatalog

import (
	"encoding/json"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
)

type serviceLimits struct {
	Limits
	CanonicalID string `json:"canonical_id"`
}

type service struct {
	api, provider string
	serviceLimits
}

// Services are bundled metadata only. They never provide request addresses.
var services = sync.OnceValue(func() map[string][]service {
	var providers map[string]struct {
		API    string
		Models map[string]serviceLimits
	}
	if err := json.Unmarshal(embeddedServices, &providers); err != nil {
		return nil
	}
	byModel := make(map[string][]service)
	for _, id := range slices.Sorted(maps.Keys(providers)) {
		p := providers[id]
		for model, limits := range p.Models {
			byModel[model] = append(byModel[model], service{p.API, id, limits})
		}
	}
	return byModel
})

func endpoint(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(base, "?#") {
		return ""
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	if path == "/v1" {
		path = ""
	}
	return "https://" + strings.TrimSuffix(toLower(u.Host), ":443") + path
}

// An endpoint match can use its own limits. Outside that endpoint only a
// verified canonical alias is meaningful; resolve it against this snapshot.
func (c *index) serviceMatches(rows []service, api, model string) ([]Candidate, bool) {
	var choices []Candidate
	unique := api != "" || len(fold(lastSegment(model))) >= MinFoldedContains
	var first serviceLimits
	for _, row := range rows {
		basis := "endpoint"
		if api != "" && row.api != api {
			continue
		}
		if c.byID[trimLower(row.CanonicalID)].limits.Context <= 0 {
			row.CanonicalID = ""
		}
		if api == "" {
			basis = "alias"
			if row.CanonicalID == "" {
				unique = false
				continue
			}
		}
		if len(choices) == 0 {
			first = row.serviceLimits
		} else if first != row.serviceLimits {
			unique = false
		}
		if len(choices) < MaxCandidates {
			choices = append(choices, Candidate{basis, row.provider, model, row.CanonicalID, row.Limits})
		}
	}
	if len(choices) == 0 || !unique {
		return choices, false
	}
	if api == "" {
		choices[0].Limits = c.byID[trimLower(first.CanonicalID)].limits
	}
	return choices[:1], true
}
