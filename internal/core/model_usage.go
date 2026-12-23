package core

import (
	"cmp"
	"context"
	"encoding/json"

	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type modelSample struct {
	key           localipc.ModelUsageKey
	at, workspace string
	inclusive     bool
	usage         providerapi.Usage
	price         *session.UsagePrice
}

func routeSample(r session.RoutingUsage) modelSample {
	return modelSample{
		key: localipc.ModelUsageKey{ProviderID: r.ProviderID, ModelRef: r.ModelRef, ModelID: r.ModelID, Purpose: r.Purpose},
		at:  r.At, workspace: r.WorkspaceKey, inclusive: r.Inclusive, usage: r.Usage, price: r.Price,
	}
}

func validRoute(r session.RoutingUsage) bool {
	_, ok := addBackendUsage(providerapi.Usage{}, &r.Usage)
	return ok && r.Valid() && ruleHashPattern.MatchString(r.WorkspaceKey) && routeSample(r).key.Valid()
}

// The sequence belongs to a single replayed prefix. Keep host calls separate
// even if they occur between two deltas of the same official turn.
type modelSamples map[int64]modelSample

func (m modelSamples) observe(s *treeState, event session.TreeEvent, record any) error {
	var seq int64
	var delta *providerapi.Usage
	switch r := record.(type) {
	case startRecord:
		if r.Route != nil {
			m[event.Seq] = routeSample(*r.Route)
		}
	case modelCallRecord:
		m[event.Seq] = modelSample{key: r.ModelUsageKey, at: event.At, workspace: workspaceKey(s.workspaceID), inclusive: r.Inclusive, price: r.Price}
	case modelMeasureRecord:
		seq, delta = r.CallSeq, (*providerapi.Usage)(&r.Usage)
	case outputRecord:
		if r.Event.Type != "usage" && !(r.Event.Type == "task_end" && r.BackendInterrupted) {
			return nil
		}
		call := s.calls[s.outputTaskID(r.Event)]
		delta = r.Event.Usage
		switch r.Event.Purpose {
		case "compact":
			seq = call.compactCall
		case "image":
			seq = call.drawingCall
		default:
			seq = call.mainCall
		}
	case finishRecord:
		if r.BackendInterrupted {
			seq, delta = s.calls[s.view.TreeID].mainCall, r.Usage
		}
	}
	if delta == nil {
		return nil
	}
	if seq == 0 {
		return errStorage
	}
	sample, ok := m[seq]
	if !ok {
		return errStorage
	}
	unsplit := sample.inclusive && (sample.usage.UnsplitPrompt() || delta.UnsplitPrompt())
	sample.usage, ok = addBackendUsage(sample.usage, delta)
	if !ok {
		return errStorage
	}
	if unsplit {
		sample.usage.DiscardCacheRead()
	}
	m[seq] = sample
	return nil
}

type modelTotals map[localipc.ModelUsageKey]localipc.ModelUsageSummary

func (s modelSample) summary() localipc.ModelUsageSummary {
	u := s.usage
	r := localipc.ModelUsageSummary{ModelUsageKey: s.key, Calls: 1, CostsMicros: map[string]string{}}
	if u != (providerapi.Usage{}) {
		r.UsageReportedCalls = 1
	}
	if u.Cost.Currency != "" {
		r.ReportedCostCalls = 1
		r.CostsMicros[u.Cost.Currency] = strconv.FormatInt(u.Cost.Micros, 10)
	} else if estimate := s.estimateUSD(); estimate != nil {
		r.EstimatedCostCalls, r.EstimatedUSDMicros = 1, estimate
	}
	field := func(flag providerapi.UsageFields, n providerapi.TokenCount) *int64 {
		if !u.Has(flag) {
			return nil
		}
		return new(int64(n))
	}
	r.CacheReadTokens = field(providerapi.UsageCacheRead, u.CacheReadTokens)
	r.CacheWriteTokens = field(providerapi.UsageCacheWrite, u.CacheWriteTokens)
	// An inclusive prompt with no cache breakdown is not an uncached
	// count. In inclusive protocols cache writes are part of the prompt.
	if !s.inclusive || r.CacheReadTokens != nil {
		r.UncachedInputTokens = field(providerapi.UsageInput, u.InputTokens)
	}
	r.OutputTokens = field(providerapi.UsageOutput, u.OutputTokens)
	r.ReasoningTokens = field(providerapi.UsageReasoning, u.ReasoningTokens)
	r.TotalTokens = field(providerapi.UsageTotal, u.TotalTokens)
	if r.UncachedInputTokens != nil && r.CacheReadTokens != nil && (s.inclusive || r.CacheWriteTokens != nil) && u.PromptTokens() > 0 {
		r.CacheSampleCalls = 1
		r.CacheSampleReadTokens = int64(u.CacheReadTokens)
		r.CacheSampleDenominatorTokens = int64(u.PromptTokens())
	}
	return r
}

func sumModelRows(a, b localipc.ModelUsageSummary) (localipc.ModelUsageSummary, bool) {
	if a.Calls == 0 {
		return b, true
	}
	for _, pair := range []struct {
		dst *int64
		n   int64
	}{
		{&a.Calls, b.Calls}, {&a.UsageReportedCalls, b.UsageReportedCalls}, {&a.CacheSampleCalls, b.CacheSampleCalls},
		{&a.CacheSampleReadTokens, b.CacheSampleReadTokens}, {&a.CacheSampleDenominatorTokens, b.CacheSampleDenominatorTokens},
		{&a.ReportedCostCalls, b.ReportedCostCalls}, {&a.EstimatedCostCalls, b.EstimatedCostCalls},
	} {
		if *pair.dst > math.MaxInt64-pair.n {
			return a, false
		}
		*pair.dst += pair.n
	}
	for _, pair := range []struct {
		dst **int64
		n   *int64
	}{
		{&a.UncachedInputTokens, b.UncachedInputTokens}, {&a.CacheReadTokens, b.CacheReadTokens}, {&a.CacheWriteTokens, b.CacheWriteTokens},
		{&a.OutputTokens, b.OutputTokens}, {&a.ReasoningTokens, b.ReasoningTokens}, {&a.TotalTokens, b.TotalTokens},
		{&a.EstimatedUSDMicros, b.EstimatedUSDMicros},
	} {
		if pair.n == nil {
			continue
		}
		var prev int64
		if *pair.dst != nil {
			prev = **pair.dst
		}
		if prev > math.MaxInt64-*pair.n {
			return a, false
		}
		*pair.dst = new(prev + *pair.n)
	}
	if len(b.CostsMicros) > 0 {
		a.CostsMicros = maps.Clone(a.CostsMicros)
		for currency, amount := range b.CostsMicros {
			n, _ := strconv.ParseInt(amount, 10, 64)
			prev, _ := strconv.ParseInt(a.CostsMicros[currency], 10, 64)
			if prev > math.MaxInt64-n {
				return a, false
			}
			a.CostsMicros[currency] = strconv.FormatInt(prev+n, 10)
		}
	}
	return a, true
}

// Stage a complete tree before modifying the page. An overflow across
// otherwise valid trees is a page boundary, just like the encoded byte cap.
func (totals modelTotals) merge(samples modelSamples, p localipc.ModelUsageParams, workspaces map[string]bool, used *int) bool {
	staged := make(modelTotals)
	var newKeys []string
	seenNew := make(map[string]bool)
	for _, s := range samples {
		date := s.at[:10]
		if !p.Matches(s.key) || p.WorkspaceID != "" && s.workspace != p.WorkspaceID || date < p.DateFrom || p.DateTo != "" && date > p.DateTo {
			continue
		}
		row, ok := sumModelRows(staged[s.key], s.summary())
		if !ok {
			return false
		}
		staged[s.key] = row
		if !workspaces[s.workspace] && !seenNew[s.workspace] {
			seenNew[s.workspace] = true
			newKeys = append(newKeys, s.workspace)
		}
	}
	size := *used
	if len(workspaces) == 0 && len(newKeys) > 0 {
		size += 20 // ,"workspace_keys":[]
	}
	for _, key := range newKeys {
		size += len(key) + 3
	}
	for key, row := range staged {
		if prev, exists := totals[key]; exists {
			before, _ := json.Marshal(prev)
			size -= len(before) + 1
			var ok bool
			row, ok = sumModelRows(prev, row)
			if !ok {
				return false
			}
			staged[key] = row
		}
		after, _ := json.Marshal(row)
		size += len(after) + 1
	}
	if size > localipc.MaxPayloadBytes {
		return false
	}
	maps.Copy(totals, staged)
	for _, key := range newKeys {
		workspaces[key] = true
	}
	*used = size
	return true
}

func (c *Core) ModelUsage(ctx context.Context, p localipc.ModelUsageParams) (localipc.ModelUsagePage, error) {
	page := localipc.ModelUsagePage{ModelUsage: []localipc.ModelUsageSummary{}}
	if !p.Valid() {
		return page, localipc.CommandError("protocol_error")
	}
	if !c.beginActivity() {
		return page, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()
	limit := cmp.Or(p.Limit, localipc.WorkspaceIndexLimit)
	// One ordered cursor ranges over disjoint routing and tree namespaces.
	heads := make([]executionHead, 0, limit+1)
	routes := make(map[string]session.RoutingUsage)
	if p.AfterID < "t" && (p.Purpose == "" || p.Purpose == "routing") {
		list, err := c.log.Database().ListRoutingUsage(ctx, strings.TrimPrefix(p.AfterID, "r"), limit+1)
		if err := c.indexPageError(ctx, err); err != nil {
			return page, err
		}
		for _, r := range list {
			routes[r.CallID] = r
			heads = append(heads, executionHead{session.TreeSummary{TreeID: "r" + r.CallID}, 1})
		}
	}
	if len(heads) <= limit {
		after := ""
		if strings.HasPrefix(p.AfterID, "t") {
			after = p.AfterID[1:]
		}
		trees, err := c.log.Database().ListAllTrees(ctx, after, limit+1-len(heads))
		if err := c.indexPageError(ctx, err); err != nil {
			return page, err
		}
		for _, r := range trees {
			heads = append(heads, executionHead{session.TreeSummary{TreeID: "t" + r.TreeID}, r.HeadSeq})
		}
	}
	totals := make(modelTotals)
	workspaces := make(map[string]bool)
	used := 512
	last := ""
	for i, h := range heads {
		if i == limit {
			page.NextAfterID = last
			break
		}
		cursor := h.TreeID
		h.TreeID = cursor[1:]
		samples := make(modelSamples)
		var err error
		if cursor[0] == 'r' {
			route := routes[h.TreeID]
			if err == nil && !validRoute(route) {
				err = errStorage
			}
			if err == nil {
				samples[1] = routeSample(route)
			}
		} else {
			_, err = c.replayExecution(ctx, h, samples.observe)
		}
		if err != nil {
			if cause := c.indexPageError(ctx, nil); cause != nil {
				return page, cause
			}
			page.Partial = true
		} else if !totals.merge(samples, p, workspaces, &used) {
			if last != "" {
				page.NextAfterID = last
				break
			}
			page.Partial = true
		}
		last = cursor
	}
	for _, row := range totals {
		page.ModelUsage = append(page.ModelUsage, row)
	}
	if len(workspaces) > 0 {
		page.WorkspaceKeys = slices.Sorted(maps.Keys(workspaces))
	}
	slices.SortFunc(page.ModelUsage, func(a, b localipc.ModelUsageSummary) int {
		return cmp.Or(cmp.Compare(a.ProviderID, b.ProviderID), cmp.Compare(a.ModelID, b.ModelID), cmp.Compare(a.ModelRef, b.ModelRef), cmp.Compare(a.Purpose, b.Purpose))
	})
	return page, c.indexPageError(ctx, nil)
}
