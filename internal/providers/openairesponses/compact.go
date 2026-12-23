package openairesponses

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Compact returns the entire canonical window, never just its encrypted item.
func (p *Provider) Compact(ctx context.Context, request providerapi.CompletionRequest, instructions string) (*providerapi.Replay, providerapi.Usage, error) {
	if request.WriteImage != nil || providerhttp.HasMedia(request.Messages) {
		return nil, providerapi.Usage{}, errors.New("native compaction cannot include media")
	}
	raw, err := p.requestBody(request)
	if err != nil {
		return nil, providerapi.Usage{}, err
	}
	var body map[string]json.RawMessage
	if err = json.Unmarshal(raw, &body); err != nil {
		return nil, providerapi.Usage{}, err
	}
	payload := map[string]any{"model": request.Model, "input": body["input"]}
	if strings.TrimSpace(instructions) != "" {
		payload["instructions"] = instructions
	}
	raw, err = json.Marshal(payload)
	if err != nil {
		return nil, providerapi.Usage{}, err
	}
	endpoint, err := url.Parse(p.responsesPath)
	if err != nil {
		return nil, providerapi.Usage{}, err
	}
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/compact"
	response, err := p.do(ctx, http.MethodPost, endpoint.String(), raw, request.SingleAttempt)
	if err != nil {
		return nil, providerapi.Usage{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, providerapi.Usage{}, p.statusError(response, p.redactErrors)
	}
	raw, err = providerhttp.ReadLimited(response.Body, p.maxBodyBytes)
	if err != nil {
		return nil, providerapi.Usage{}, err
	}
	var compacted map[string]json.RawMessage
	if err = json.Unmarshal(raw, &compacted); err != nil {
		return nil, providerapi.Usage{}, providerhttp.Protocol(p.name, err)
	}
	var usage responsesUsage
	if rawUsage, ok := compacted["usage"]; ok {
		if err := json.Unmarshal(rawUsage, &usage); err != nil {
			return nil, providerapi.Usage{}, providerhttp.Protocol(p.name, err)
		}
	}
	receipt := usage.counts(response).InclusivePromptUsage()
	providerhttp.ReportUsage(ctx, receipt)
	output := compacted["output"]
	var items []json.RawMessage
	if !utf8.Valid(output) || json.Unmarshal(output, &items) != nil || len(items) == 0 {
		return nil, providerapi.Usage{}, providerhttp.Protocol(p.name, errors.New("compacted output must be a non-empty UTF-8 JSON array"))
	}
	for i, item := range items {
		if containsMedia(item) {
			return nil, providerapi.Usage{}, providerhttp.Protocol(p.name, errUnexpectedMedia)
		}
		var fields map[string]json.RawMessage
		var itemType string
		if json.Unmarshal(item, &fields) != nil || json.Unmarshal(fields["type"], &itemType) != nil || strings.TrimSpace(itemType) == "" {
			return nil, providerapi.Usage{}, providerhttp.Protocol(p.name, fmt.Errorf("compacted output item %d must be an object with a non-blank type", i))
		}
	}
	return &providerapi.Replay{Provider: p.name + "/openai-responses", Model: request.Model, Data: output, Canonical: true}, receipt, nil
}
