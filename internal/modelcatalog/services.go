package modelcatalog

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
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

// A base-only snapshot uses the bundled index. Neither source supplies
// request addresses or changes the capabilities of a model.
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

func (c *index) aliases(model string) []service {
	if c.services != nil {
		return c.services[model]
	}
	return services()[model]
}

// Use the same literal HTTPS subset as the offline projection. Templates,
// credentials, queries and escaped lookalikes never identify a service.
var publicEndpoint = regexp.MustCompile(`^(?i:https)://([a-zA-Z0-9.-]+)(?::([0-9]{1,5}))?(/[a-zA-Z0-9._~/-]*)?$`)

func endpoint(base string) string {
	m := publicEndpoint.FindStringSubmatch(base)
	if m == nil {
		return ""
	}
	host := toLower(m[1])
	if m[2] != "" && m[2] != "443" {
		port, err := strconv.ParseUint(m[2], 10, 16)
		if err != nil || port == 0 {
			return ""
		}
		host += ":" + m[2]
	}
	path := strings.TrimRight(m[3], "/")
	if path == "/v1" {
		path = ""
	}
	return "https://" + host + path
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
