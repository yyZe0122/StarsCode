package providers

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	maxModelPages   = 16
	maxModelIDs     = 1024
	maxModelIDBytes = 256
)

type modelPage struct {
	failure   *providerapi.Failure
	received  bool
	ids       []string
	next      string
	truncated bool
}

var nextModelLink = regexp.MustCompile(`(?i);\s*rel\s*=\s*("[^"]*\bnext\b[^"]*"|next\b)`)

func (page *modelPage) decode(protocol string, raw []byte, links []string) ModelListError {
	var list struct {
		Error json.RawMessage `json:"error"`
		Data  []struct {
			ID *string `json:"id"`
		} `json:"data"`
		HasMore     bool            `json:"has_more"`
		LastID      string          `json:"last_id"`
		Next        json.RawMessage `json:"next"`
		NextPage    json.RawMessage `json:"next_page"`
		NextURL     string          `json:"next_url"`
		NextPageURL string          `json:"next_page_url"`
		NextCursor  string          `json:"next_cursor"`
		NextToken   string          `json:"next_page_token"`
		Models      []struct {
			Name    *string  `json:"name"`
			Methods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
		NextPageToken string `json:"nextPageToken"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &list) != nil || list.Error != nil && string(list.Error) != "null" {
		return listInvalid
	}
	if protocol == providerconfig.ProtocolGeminiGenerate {
		if list.Models == nil {
			return listInvalid
		}
		for _, model := range list.Models {
			if model.Name == nil {
				return listInvalid
			}
			if slices.Contains(model.Methods, "generateContent") {
				page.ids = append(page.ids, strings.TrimPrefix(*model.Name, "models/"))
			}
		}
		page.next = list.NextPageToken
		if page.next != "" && strings.TrimSpace(page.next) == "" {
			return listInvalid
		}
		return ""
	}
	if list.Data == nil {
		return listInvalid
	}
	for _, model := range list.Data {
		if model.ID == nil {
			return listInvalid
		}
		page.ids = append(page.ids, *model.ID)
	}
	if protocol == providerconfig.ProtocolAnthropicMessages {
		if list.HasMore {
			if strings.TrimSpace(list.LastID) == "" {
				return listInvalid
			}
			page.next = list.LastID
		}
		return ""
	}
	// OpenAI has no standard continuation. Only record a gateway's hint.
	page.truncated = list.HasMore || list.NextURL != "" || list.NextPageURL != "" || list.NextCursor != "" ||
		list.NextPageToken != "" || list.NextToken != "" || nextModelLink.MatchString(strings.Join(links, ","))
	for _, hint := range []json.RawMessage{list.Next, list.NextPage} {
		switch string(hint) {
		case "", "null", "false", "0", `""`:
		default:
			page.truncated = true
		}
	}
	return ""
}

func (l *ModelList) candidate(id string) bool {
	if id == "" || len(id) > maxModelIDBytes || strings.Contains(id, "://") || strings.HasPrefix(id, "//") {
		return false
	}
	// Keep model tags such as name:latest while rejecting opaque URLs.
	if scheme, _, ok := strings.Cut(id, ":"); ok {
		switch strings.ToLower(scheme) {
		case "http", "https", "file", "ftp", "mailto", "data", "javascript":
			return false
		}
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return !l.echoesCredential(id)
}

func (l *ModelList) echoesCredential(value string) bool {
	return slices.ContainsFunc(l.secrets, func(secret string) bool {
		return secret != "" && strings.Contains(value, secret)
	})
}

// ModelDiscovery contains sorted, unique candidates. State is complete,
// truncated or unsupported. A failed discovery returns no partial result.
type ModelDiscovery struct {
	Failure *providerapi.Failure
	State   string
	IDs     []string
}

// Discover shares the caller's context across every page.
func (l *ModelList) Discover(ctx context.Context) (ModelDiscovery, error) {
	result := ModelDiscovery{State: "complete", IDs: []string{}}
	seen, cursors := map[string]bool{}, map[string]bool{}
	cursor := ""
	for n := 1; ; n++ {
		page, code := l.fetch(ctx, cursor)
		if code == listUnsupported {
			return ModelDiscovery{State: "unsupported", IDs: []string{}, Failure: page.failure}, nil
		}
		if code != "" {
			return ModelDiscovery{}, page.problem(code)
		}
		if cursors[page.next] {
			return ModelDiscovery{}, listInvalid
		}
		for _, id := range page.ids {
			if err := ctx.Err(); err != nil {
				return ModelDiscovery{}, listInterruption(err)
			}
			if seen[id] || !l.candidate(id) {
				continue
			}
			if len(result.IDs) == maxModelIDs {
				result.State = "truncated"
				break
			}
			seen[id] = true
			result.IDs = append(result.IDs, id)
		}
		if page.truncated || page.next != "" && (n == maxModelPages || len(result.IDs) == maxModelIDs) {
			result.State = "truncated"
		}
		if page.next == "" || result.State == "truncated" {
			break
		}
		// A cursor becomes a URL query parameter. Never put a reflected
		// credential in the next request URL.
		if l.echoesCredential(page.next) {
			return ModelDiscovery{}, listInvalid
		}
		cursor = page.next
		cursors[cursor] = true
	}
	if code := listInterruption(ctx.Err()); code != "" {
		return ModelDiscovery{}, code
	}
	slices.Sort(result.IDs)
	return result, nil
}
