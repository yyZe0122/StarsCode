package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const TurnUsageLimit = 64

var errTurnUsage = errors.New("localipc: invalid turn usage")

type turnUsageHost interface {
	TurnUsage(context.Context, TurnUsageParams) (TurnUsageResult, error)
}

func decodeTurnUsageParams(o object) (TurnUsageParams, error) {
	var p TurnUsageParams
	if o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "run_id": &p.RunID, "head_seq": (*wireSequence)(&p.HeadSeq),
	}, map[string]any{"offset": (*wireSequence)(&p.Offset)}) != nil ||
		p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) || !hexIDPattern.MatchString(p.RunID) {
		return TurnUsageParams{}, errTurnUsage
	}
	return p, nil
}

func (c *serverConn) dispatchTurnUsage(ctx context.Context, id string, raw json.RawMessage) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	p, err := decodeTurnUsageParams(o)
	if err != nil {
		return err
	}
	c.readHistory(ctx, id, p.TreeID, func(ctx context.Context) (any, error) {
		result, err := c.server.host.(turnUsageHost).TurnUsage(ctx, p)
		if err == nil && !result.Matches(p) {
			return nil, CommandError("invalid_result")
		}
		return result, historyError(err)
	})
	return nil
}

func (c *Client) TurnUsage(id string, p TurnUsageParams) error {
	return c.Send(id, TurnUsage, p)
}

func (p TurnUsageParams) matches(value any) bool {
	result, ok := value.(TurnUsageResult)
	return ok && result.Matches(p)
}

func (v TurnUsageResult) Matches(p TurnUsageParams) bool {
	page := v.TurnUsage
	return page.TreeID == p.TreeID && page.RunID == p.RunID && page.HeadSeq == p.HeadSeq && page.Offset == p.Offset
}

func (p *TurnUsagePage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var page TurnUsagePage
	if err != nil || o.decode(map[string]any{
		"tree_id": &page.TreeID, "run_id": &page.RunID, "head_seq": (*wireSequence)(&page.HeadSeq), "start_seq": (*wireSequence)(&page.StartSeq),
		"state": &page.State, "selection": &page.Selection, "summary": &page.Summary, "rows": &page.Rows, "offset": (*wireSequence)(&page.Offset),
	}, map[string]any{"handoff_state": &page.HandoffState, "next_offset": (*wireSequence)(&page.NextOffset)}) != nil ||
		o["next_offset"] != nil && page.NextOffset == 0 || o["handoff_state"] != nil && page.HandoffState == "" {
		return errTurnUsage
	}
	*p = page
	return page.validate()
}

func (s *TurnUsageSelection) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var v TurnUsageSelection
	if err != nil || o.decode(map[string]any{
		"driver": &v.Driver, "provider_id": (*unicodeText)(&v.ProviderID), "model_ref": (*unicodeText)(&v.ModelRef), "role": (*unicodeText)(&v.Role),
	}, map[string]any{"effort": (*unicodeText)(&v.Effort)}) != nil || o["effort"] != nil && v.Effort == "" {
		return errTurnUsage
	}
	*s = v
	return nil
}

func (s TurnUsageSelection) valid() bool {
	provider, _, ok := driver.SplitModelRef(s.ModelRef)
	if !ok || s.ProviderID != provider || !driver.ValidRole(s.Role) || sensitiveCandidate.MatchString(s.Role) {
		return false
	}
	target := CandidateStep{Driver: s.Driver, Model: s.ModelRef, Effort: s.Effort}
	if s.Effort == "" {
		return target.validTarget(false)
	}
	return target.ValidTurnTarget()
}

func (r *TurnUsageRow) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var row TurnUsageRow
	var call json.RawMessage
	if err != nil || o.decode(map[string]any{
		"task_id": &row.TaskID, "admission_seq": (*wireSequence)(&row.AdmissionSeq), "scope": &row.Scope, "summary": &row.Summary,
	}, map[string]any{
		"parent_task_id": &row.ParentTaskID, "parent_admission_seq": (*wireSequence)(&row.ParentAdmissionSeq),
		"start_seq": (*wireSequence)(&row.StartSeq), "selection": &row.Selection, "call": &call, "first_call_seq": (*wireSequence)(&row.FirstCallSeq),
	}) != nil || o["start_seq"] != nil && row.StartSeq == 0 || o["first_call_seq"] != nil && row.FirstCallSeq == 0 ||
		o["parent_task_id"] != nil && row.ParentTaskID == "" || o["parent_admission_seq"] != nil && row.ParentAdmissionSeq == 0 {
		return errTurnUsage
	}
	if call != nil {
		fields, err := parseObject(call)
		var k ModelUsageKey
		if err != nil || fields.decode(map[string]any{
			"provider_id": (*unicodeText)(&k.ProviderID), "model_ref": (*unicodeText)(&k.ModelRef),
			"model_id": (*unicodeText)(&k.ModelID), "purpose": &k.Purpose,
		}, nil) != nil {
			return errTurnUsage
		}
		row.Call = &k
	}
	*r = row
	return nil
}

type tokenSubtotal struct {
	name  string
	value **int64
	calls *int64
}

func (s *TurnUsageSummary) subtotals() [6]tokenSubtotal {
	return [6]tokenSubtotal{
		{"uncached_input_tokens", &s.UncachedInputTokens, &s.UncachedInputTokensCalls},
		{"cache_read_tokens", &s.CacheReadTokens, &s.CacheReadTokensCalls},
		{"cache_write_tokens", &s.CacheWriteTokens, &s.CacheWriteTokensCalls},
		{"output_tokens", &s.OutputTokens, &s.OutputTokensCalls},
		{"reasoning_tokens", &s.ReasoningTokens, &s.ReasoningTokensCalls},
		{"total_tokens", &s.TotalTokens, &s.TotalTokensCalls},
	}
}

func (s *TurnUsageSummary) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return errTurnUsage
	}
	var v TurnUsageSummary
	v.CostsMicros, err = takeUsageCosts(o, false, &v.ReportedCostCalls, &v.EstimatedCostCalls, &v.EstimatedUSDMicros)
	if err != nil {
		return errTurnUsage
	}
	for _, t := range v.subtotals() {
		if o.take(t.name+"_calls", (*wireSequence)(t.calls)) != nil {
			return errTurnUsage
		}
		if string(o[t.name]) == "null" {
			delete(o, t.name)
			continue
		}
		var n wireSequence
		if o.take(t.name, &n) != nil {
			return errTurnUsage
		}
		*t.value = new(int64(n))
	}
	if o.decode(map[string]any{
		"calls": (*wireSequence)(&v.Calls), "usage_reported_calls": (*wireSequence)(&v.UsageReportedCalls),
		"cache_sample_calls": (*wireSequence)(&v.CacheSampleCalls), "cache_sample_read_tokens": (*wireSequence)(&v.CacheSampleReadTokens),
		"cache_sample_denominator_tokens": (*wireSequence)(&v.CacheSampleDenominatorTokens), "unsplit_prompt_calls": (*wireSequence)(&v.UnsplitPromptCalls),
	}, nil) != nil {
		return errTurnUsage
	}
	*s = v
	return nil
}

func (s TurnUsageSummary) valid() bool {
	for _, t := range s.subtotals() {
		if *t.calls < 0 || *t.calls > s.UsageReportedCalls || (*t.value == nil) != (*t.calls == 0) || *t.value != nil && **t.value < 0 {
			return false
		}
	}
	return s.UsageReportedCalls <= s.Calls && s.UnsplitPromptCalls >= 0 &&
		validUsageCosts(s.CostsMicros, s.ReportedCostCalls, s.EstimatedCostCalls, s.UsageReportedCalls) &&
		s.EstimatedCostCalls <= s.OutputTokensCalls && s.EstimatedCostCalls-s.UnsplitPromptCalls <= s.UncachedInputTokensCalls &&
		s.UnsplitPromptCalls <= s.UsageReportedCalls-max(s.UncachedInputTokensCalls, s.CacheReadTokensCalls) &&
		s.CacheSampleCalls >= 0 && s.CacheSampleCalls <= min(s.UncachedInputTokensCalls, s.CacheReadTokensCalls) &&
		s.CacheSampleCalls <= s.CacheSampleDenominatorTokens && (s.CacheSampleCalls == 0) == (s.CacheSampleDenominatorTokens == 0) &&
		s.CacheSampleReadTokens >= 0 && s.CacheSampleReadTokens <= s.CacheSampleDenominatorTokens &&
		(s.CacheSampleCalls == 0 || s.CacheSampleReadTokens <= *s.CacheReadTokens)
}

func (p TurnUsagePage) validate() error {
	if !hexIDPattern.MatchString(p.TreeID) || !hexIDPattern.MatchString(p.RunID) || p.StartSeq < 1 || p.StartSeq > p.HeadSeq ||
		p.State != "running" && !driver.TaskTerminal(p.State).Valid() || !p.Selection.valid() || !p.Summary.valid() ||
		len(p.Rows) == 0 || len(p.Rows) > TurnUsageLimit || p.Offset < 0 || p.Offset > math.MaxInt64-int64(len(p.Rows)) ||
		p.NextOffset != 0 && p.NextOffset != p.Offset+int64(len(p.Rows)) {
		return errTurnUsage
	}
	switch p.HandoffState {
	case "", HandoffApplied:
	case HandoffPending:
		if p.State != "running" {
			return errTurnUsage
		}
	case HandoffUnconfirmed:
		if p.State != "failed" && p.State != "cancelled" {
			return errTurnUsage
		}
	default:
		return errTurnUsage
	}
	if p.Offset == 0 && (p.Rows[0].TaskID != p.TreeID || p.Rows[0].StartSeq != p.StartSeq) {
		return errTurnUsage
	}
	var last TurnUsageRow
	for _, r := range p.Rows {
		if !r.valid(p.TreeID, p.StartSeq, p.HeadSeq) || r.Summary.Calls > p.Summary.Calls || r.AdmissionSeq < last.AdmissionSeq ||
			r.AdmissionSeq == last.AdmissionSeq && (r.TaskID != last.TaskID || r.StartSeq < last.StartSeq ||
				r.StartSeq == last.StartSeq && r.FirstCallSeq <= last.FirstCallSeq) {
			return errTurnUsage
		}
		last = r
	}
	return nil
}

func (r TurnUsageRow) valid(tree string, start, head int64) bool {
	root := r.TaskID == tree
	if r.AdmissionSeq < start || r.AdmissionSeq > head || r.StartSeq > head || !r.Summary.valid() {
		return false
	}
	if root {
		if r.ParentTaskID != "" || r.ParentAdmissionSeq != 0 || r.AdmissionSeq != start || r.StartSeq < start {
			return false
		}
	} else if !hexIDPattern.MatchString(r.TaskID) || !hexIDPattern.MatchString(r.ParentTaskID) || r.ParentTaskID == r.TaskID ||
		(r.ParentTaskID == tree) != (r.ParentAdmissionSeq == start) || r.ParentAdmissionSeq < start ||
		r.ParentAdmissionSeq >= r.AdmissionSeq || r.StartSeq != 0 && r.StartSeq <= r.AdmissionSeq {
		return false
	}
	if r.Scope == "auxiliary" {
		if r.Selection != nil || r.Call == nil {
			return false
		}
	} else if r.Selection == nil || !r.Selection.valid() || r.Scope != "primary" && r.Scope != "official" ||
		(r.Scope == "primary") != (r.Selection.Driver == driver.NativeID) {
		return false
	}
	k := r.Call
	if k == nil {
		return r.Summary.Calls == 0 && r.FirstCallSeq == 0
	}
	if r.StartSeq == 0 || r.Summary.Calls < 1 || r.FirstCallSeq > head || !k.Valid() ||
		r.Summary.EstimatedCostCalls > 0 && (r.Scope == "official" || k.Purpose == "drawing") ||
		!ValidSessionModel(k.ModelRef) || !ValidSessionModel(k.ProviderID+"/"+k.ModelID) {
		return false
	}
	if k.Purpose == "routing" {
		return root && r.Scope == "auxiliary" && r.StartSeq == start && r.FirstCallSeq == start && r.Summary.Calls == 1
	}
	if r.FirstCallSeq <= r.StartSeq {
		return false
	}
	if r.Scope == "auxiliary" {
		return k.Purpose == "compact" || root && (k.Purpose == "handoff" || k.Purpose == "drawing" || k.Purpose == "workflow")
	}
	return k.ModelRef == r.Selection.ModelRef && k.Purpose != "handoff" && k.Purpose != "compact"
}
