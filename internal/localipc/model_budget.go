package localipc

import (
	"errors"
	"regexp"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
)

// Validate the recorded facts without consulting a catalog or applying the
// current policy to a historical request.
func (b ModelBudget) Valid() bool {
	if b.MaxTokens <= 0 || b.MaxTokens >= b.ContextWindow {
		return false
	}
	switch b.ContextSource {
	case "explicit", "limit":
	case "catalog":
		if !b.CatalogMatched {
			return false
		}
	case "fallback":
		if b.CatalogMatched {
			return false
		}
	default:
		return false
	}
	switch b.OutputSource {
	case "explicit", "limit":
		return b.ClippedBy == ""
	case "catalog":
		return b.CatalogMatched && (b.ClippedBy == "" || b.ClippedBy == "window")
	case "fallback":
		return b.ClippedBy == "" || b.ClippedBy == "window"
	}
	return false
}

func (b *ModelBudget) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var v ModelBudget
	if err != nil || o.decode(map[string]any{
		"context_window": (*wireSequence)(&v.ContextWindow), "max_tokens": (*wireSequence)(&v.MaxTokens),
		"context_source": &v.ContextSource, "output_source": &v.OutputSource, "catalog_matched": &v.CatalogMatched,
	}, map[string]any{"clipped_by": &v.ClippedBy}) != nil || o["clipped_by"] != nil && v.ClippedBy == "" || !v.Valid() {
		return errors.New("localipc: invalid model budget")
	}
	*b = v
	return nil
}

var catalogProvider = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var catalogModel = regexp.MustCompile(`^[@~]?[A-Za-z0-9][A-Za-z0-9._~:@/-]*$`)
var privateCatalogID = regexp.MustCompile(`(?i)\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-|[sr]k_live_|authorization:|cookie:|api[-_]?key:|access[-_]?token:|bearer:)`)

func publicCatalogID(id string) bool {
	return len(id) <= 128 && catalogModel.MatchString(id) && !strings.Contains(id, "//") && !privateCatalogID.MatchString(id)
}

func (c ModelLimitCandidate) Valid() bool {
	if !publicCatalogID(c.ModelID) || c.MaxTokens <= 0 || c.MaxTokens >= c.ContextWindow {
		return false
	}
	switch c.Basis {
	case "endpoint", "alias":
		return catalogProvider.MatchString(c.ProviderID) && !privateCatalogID.MatchString(c.ProviderID) &&
			(c.CanonicalID == "" && c.Basis == "endpoint" || publicCatalogID(c.CanonicalID))
	case "exact", "segment", "date", "folded", "substring", "keyword":
		return c.ProviderID == "" && c.CanonicalID == ""
	}
	return false
}

func (c *ModelLimitCandidate) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var v ModelLimitCandidate
	if err != nil || o.decode(map[string]any{
		"basis": &v.Basis, "model_id": &v.ModelID, "context_window": (*wireSequence)(&v.ContextWindow), "max_tokens": (*wireSequence)(&v.MaxTokens),
	}, map[string]any{"provider_id": &v.ProviderID, "canonical_id": &v.CanonicalID}) != nil ||
		o["provider_id"] != nil && v.ProviderID == "" || o["canonical_id"] != nil && v.CanonicalID == "" || !v.Valid() {
		return errConfigParams
	}
	*c = v
	return nil
}

func (v ConfigView) validCandidates() bool {
	if v.Candidates == nil {
		return true
	}
	b := v.Budget
	n := len(v.Candidates)
	if b == nil || n == 0 || n > modelcatalog.MaxCandidates || b.CatalogMatched && n != 1 {
		return false
	}
	seen := make(map[[2]string]bool, n)
	for _, c := range v.Candidates {
		key := [2]string{c.ProviderID, c.ModelID}
		if seen[key] || b.CatalogMatched && c.Basis == "keyword" ||
			(b.CatalogMatched || b.ContextSource != "fallback") && c.ContextWindow != b.ContextWindow ||
			(b.CatalogMatched || b.OutputSource != "fallback") && c.MaxTokens != b.MaxTokens ||
			(b.OutputSource == "fallback" || b.OutputSource == "catalog") && c.MaxTokens > max(1, c.ContextWindow/2) {
			return false
		}
		seen[key] = true
	}
	return true
}
