package localipc

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type modelUsageHost interface {
	ModelUsage(context.Context, ModelUsageParams) (ModelUsagePage, error)
}

func modelPurpose(p string) bool {
	switch p {
	case "chat", "role", "subtask", "workflow", "compact", "handoff", "drawing", "routing":
		return true
	}
	return false
}
func modelValue(s string) bool {
	return driver.SelectionValue(s) && len(s) <= 4096 && !strings.ContainsFunc(s, unicode.IsControl)
}
func (k ModelUsageKey) Valid() bool {
	provider, _, ok := driver.SplitModelRef(k.ModelRef)
	return ok && provider == k.ProviderID && modelValue(provider) && modelValue(k.ModelRef) && modelValue(k.ModelID) && modelPurpose(k.Purpose)
}

var modelCursor = regexp.MustCompile(`^[rt][0-9a-f]{32}$`)

func (p ModelUsageParams) Valid() bool {
	for _, date := range []string{p.DateFrom, p.DateTo} {
		if date != "" {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return false
			}
		}
	}
	return (p.DateTo == "" || p.DateFrom <= p.DateTo) && (p.WorkspaceID == "" || workspaceKeyPattern.MatchString(p.WorkspaceID)) &&
		(p.ProviderID == "" || modelValue(p.ProviderID) && !strings.Contains(p.ProviderID, "/")) && (p.ModelID == "" || modelValue(p.ModelID)) &&
		(p.Purpose == "" || modelPurpose(p.Purpose)) && (p.AfterID == "" || modelCursor.MatchString(p.AfterID)) && p.Limit >= 0 && p.Limit <= WorkspaceIndexLimit
}
func (p ModelUsageParams) Matches(k ModelUsageKey) bool {
	return (p.ProviderID == "" || k.ProviderID == p.ProviderID) && (p.ModelID == "" || k.ModelID == p.ModelID) && (p.Purpose == "" || k.Purpose == p.Purpose)
}
func decodeModelUsageParams(o object) (ModelUsageParams, error) {
	p := ModelUsageParams{Limit: WorkspaceIndexLimit}
	if o.decode(nil, map[string]any{"date_from": &p.DateFrom, "date_to": &p.DateTo, "workspace_id": &p.WorkspaceID, "provider_id": (*unicodeText)(&p.ProviderID),
		"model_id": (*unicodeText)(&p.ModelID), "purpose": &p.Purpose, "after_id": &p.AfterID, "limit": &p.Limit}) != nil || p.Limit < 1 || !p.Valid() {
		return p, errIndexParams
	}
	for field, value := range map[string]string{"date_from": p.DateFrom, "date_to": p.DateTo, "workspace_id": p.WorkspaceID, "provider_id": p.ProviderID, "model_id": p.ModelID, "purpose": p.Purpose, "after_id": p.AfterID} {
		if o[field] != nil && value == "" {
			return p, errIndexParams
		}
	}
	return p, nil
}

func (r *ModelUsageSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return errIndexPage
	}
	costs, err := parseObject(o["costs_micros"])
	if err != nil {
		return errIndexPage
	}
	delete(o, "costs_micros")
	r.CostsMicros = make(map[string]string, len(costs))
	for currency, v := range costs {
		var n wireSequence
		if json.Unmarshal(v, &n) != nil || currency == "" || !(providerapi.Cost{Currency: currency}).Valid() {
			return errIndexPage
		}
		r.CostsMicros[currency] = strconv.FormatInt(int64(n), 10)
	}
	reported := len(costs) > 0
	for field, dst := range map[string]**int64{
		"uncached_input_tokens": &r.UncachedInputTokens, "cache_read_tokens": &r.CacheReadTokens, "cache_write_tokens": &r.CacheWriteTokens,
		"output_tokens": &r.OutputTokens, "reasoning_tokens": &r.ReasoningTokens, "total_tokens": &r.TotalTokens,
	} {
		if string(o[field]) == "null" {
			delete(o, field)
			*dst = nil
			continue
		}
		var n wireSequence
		if o.take(field, &n) != nil {
			return errIndexPage
		}
		*dst = new(int64(n))
		reported = true
	}
	if o.decode(map[string]any{
		"provider_id": (*unicodeText)(&r.ProviderID), "model_ref": (*unicodeText)(&r.ModelRef), "model_id": (*unicodeText)(&r.ModelID), "purpose": &r.Purpose,
		"calls": (*wireSequence)(&r.Calls), "usage_reported_calls": (*wireSequence)(&r.UsageReportedCalls), "cache_sample_calls": (*wireSequence)(&r.CacheSampleCalls),
		"cache_sample_read_tokens": (*wireSequence)(&r.CacheSampleReadTokens), "cache_sample_denominator_tokens": (*wireSequence)(&r.CacheSampleDenominatorTokens),
	}, nil) != nil || !r.ModelUsageKey.Valid() || r.Calls == 0 || r.UsageReportedCalls > r.Calls || reported && r.UsageReportedCalls == 0 ||
		r.CacheSampleCalls > r.UsageReportedCalls || r.CacheSampleReadTokens > r.CacheSampleDenominatorTokens || r.CacheSampleCalls > r.CacheSampleDenominatorTokens ||
		(r.CacheSampleCalls == 0) != (r.CacheSampleDenominatorTokens == 0) || r.CacheSampleCalls > 0 && (r.UncachedInputTokens == nil || r.CacheReadTokens == nil || r.CacheSampleReadTokens > *r.CacheReadTokens) {
		return errIndexPage
	}
	return nil
}
func (p ModelUsageParams) indexReply() executionIndexReply {
	return executionIndexReply{method: ModelUsage, after: p.AfterID, filter: p}
}
func decodeModelPage(o object, partial bool, next string) (any, error) {
	page := ModelUsagePage{Partial: partial, NextAfterID: next}
	hasKeys := o["workspace_keys"] != nil
	if next != "" && !modelCursor.MatchString(next) || o.decode(map[string]any{"model_usage": &page.ModelUsage}, map[string]any{"workspace_keys": &page.WorkspaceKeys}) != nil || page.ModelUsage == nil {
		return nil, errIndexPage
	}
	if hasKeys && len(page.WorkspaceKeys) == 0 {
		return nil, errIndexPage
	}
	for i, key := range page.WorkspaceKeys {
		if !workspaceKeyPattern.MatchString(key) || i > 0 && key <= page.WorkspaceKeys[i-1] {
			return nil, errIndexPage
		}
	}
	seen := make(map[ModelUsageKey]bool)
	for _, row := range page.ModelUsage {
		if seen[row.ModelUsageKey] {
			return nil, errIndexPage
		}
		seen[row.ModelUsageKey] = true
	}
	return page, nil
}
