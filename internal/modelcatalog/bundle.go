package modelcatalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Only these fields from catalog.json are needed on disk. In particular,
// never retain or apply provider headers, request bodies or capabilities.
type bundle struct {
	Models    map[string]catalogModel `json:"models"`
	Providers map[string]provider     `json:"providers"`
}

type provider struct {
	ID     string              `json:"id"`
	API    catalogAPI          `json:"api,omitzero"`
	Models map[string]offering `json:"models"`
}

type offering struct {
	catalogModel
	CanonicalID string `json:"canonical_model_id,omitempty"`
	Provider    struct {
		API catalogAPI `json:"api,omitzero"`
	} `json:"provider,omitzero"`
	Cost *costFields `json:"cost,omitempty"`
}

// Keep the same public identifier subset as the model suggestion wire view.
// A vendor extension outside that subset is not a catalog-wide failure.
var providerID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var modelID = regexp.MustCompile(`^[@~]?[A-Za-z0-9][A-Za-z0-9._~:@/-]*$`)
var privateID = regexp.MustCompile(`(?i)\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-|[sr]k_live_|authorization:|cookie:|api[-_]?key:|access[-_]?token:|bearer:)`)

func publicModel(id string) bool {
	return len(id) <= 128 && modelID.MatchString(id) && !strings.Contains(id, "//") && !privateID.MatchString(id)
}

type catalogAPI struct {
	value string
	set   bool
}

func (a *catalogAPI) UnmarshalJSON(data []byte) error {
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*a = catalogAPI{value: endpoint(raw), set: true}
	return nil
}

func (a catalogAPI) MarshalJSON() ([]byte, error) { return json.Marshal(a.value) }

// The three native presets may have no api in the public directory. An
// explicit (even unusable) override must never inherit a different endpoint.
func (p provider) endpoint() string {
	if p.API.set {
		return p.API.value
	}
	switch p.ID {
	case "openai":
		return "https://api.openai.com"
	case "anthropic":
		return "https://api.anthropic.com"
	case "google":
		return "https://generativelanguage.googleapis.com"
	}
	return ""
}

// Project a freshly decoded bundle in place before either publishing or
// building a snapshot. A lab model can have no limit at all in catalog.json.
func (b bundle) project() (*index, error) {
	for key, m := range b.Models {
		if key == "" || m.ID != key {
			return nil, errors.New("invalid catalog model")
		}
		if !publicModel(key) || m.Limit == nil {
			delete(b.Models, key)
		}
	}
	c, err := baseIndex(b.Models)
	if err != nil {
		return nil, err
	}
	c.services = make(map[string][]service)
	c.prices = make(map[priceKey]Price)
	for _, id := range slices.Sorted(maps.Keys(b.Providers)) {
		p := b.Providers[id]
		if strings.TrimSpace(id) == "" || p.ID != id || p.Models == nil {
			return nil, errors.New("invalid catalog provider")
		}
		if !providerID.MatchString(id) || privateID.MatchString(id) {
			delete(b.Providers, id)
			continue
		}
		base := p.endpoint()
		for model, row := range p.Models {
			if model == "" || model != row.ID {
				return nil, errors.New("invalid service model")
			}
			if !publicModel(model) {
				delete(p.Models, model)
				continue
			}
			if !row.valid() {
				return nil, errors.New("invalid service limits")
			}
			api := base
			if row.Provider.API.set {
				api = row.Provider.API.value
			}
			if api != "" {
				key := priceKey{api, model}
				// Count unpriced competitors too. A missing rate must never
				// masquerade as a free offer or disambiguate two services.
				var price Price
				if row.Cost != nil {
					if len(row.Cost.Tiers) != 0 {
						row.Cost.Over200K = nil
					}
					var valid bool
					price, valid = parsePrice(row.Cost)
					if !valid {
						return nil, errors.New("invalid model price")
					}
				}
				if _, seen := c.prices[key]; seen {
					price = Price{}
				}
				c.prices[key] = price
			} else {
				row.Cost = nil
			}
			target := row.CanonicalID
			if m, ok := b.Models[target]; !ok || m.ID != target || *m.Limit.Context == 0 {
				target = ""
			}
			row.CanonicalID = target
			p.Models[model] = row
			if *row.Limit.Context == 0 || api == "" && target == "" {
				continue
			}
			limits := Limits{Context: *row.Limit.Context, Output: row.Limit.Output}
			c.services[model] = append(c.services[model], service{api, id, serviceLimits{limits, target}})
		}
	}
	if len(c.services) != 0 {
		for _, p := range c.prices {
			if p.Valid() {
				return c, nil
			}
		}
	}
	return nil, errEmptyCatalog
}

func decodeBundle(raw []byte) (bundle, error) {
	var b bundle
	if !utf8.Valid(raw) || json.Unmarshal(raw, &b) != nil {
		return bundle{}, errors.New("invalid model catalog")
	}
	return b, nil
}

// Reject duplicate keys before a second provider, model or rate can silently
// replace the first one in encoding/json. Skip scalar values without parsing
// them as floating point.
func uniqueKeys(d *json.Decoder) bool {
	t, err := d.Token()
	if err != nil {
		return false
	}
	if t != json.Delim('{') && t != json.Delim('[') {
		return true
	}
	seen := make(map[json.Token]bool)
	for d.More() {
		if t == json.Delim('{') {
			key, err := d.Token()
			if err != nil || seen[key] {
				return false
			}
			seen[key] = true
		}
		if !uniqueKeys(d) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

func projectBundle(raw []byte) ([]byte, int, error) {
	b, err := decodeBundle(raw)
	if err != nil {
		return nil, 0, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !uniqueKeys(d) {
		return nil, 0, errors.New("duplicate catalog field")
	}
	c, err := b.project()
	if err != nil {
		return nil, 0, err
	}
	data, err := json.Marshal(b)
	return data, len(c.all), err
}
