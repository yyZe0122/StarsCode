package localipc

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errTaskHistoryPage = errors.New("localipc: invalid task history page")

func (f *PlanetFailure) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var v PlanetFailure
	var output, reasoning *wireSequence
	if err != nil || o.decode(map[string]any{
		"version": &v.Version, "reason": &v.Reason, "check_tool_effects": &v.CheckToolEffects,
	}, map[string]any{
		"call_seq": (*wireSequence)(&v.CallSeq), "max_output_tokens": (*wireSequence)(&v.MaxOutputTokens),
		"output_tokens": &output, "reasoning_tokens": &reasoning,
	}) != nil || o["call_seq"] != nil && v.CallSeq == 0 || o["max_output_tokens"] != nil && v.MaxOutputTokens == 0 {
		return errTaskHistoryPage
	}
	v.OutputTokens, v.ReasoningTokens = (*int64)(output), (*int64)(reasoning)
	if !v.valid() {
		return errTaskHistoryPage
	}
	*f = v
	return nil
}

func (f PlanetFailure) valid() bool {
	if f.Version != 1 || f.CallSeq < 0 {
		return false
	}
	if f.Reason == string(driver.OutputTruncated) {
		return f.CallSeq > 0 && f.MaxOutputTokens >= 0 && (f.OutputTokens == nil || *f.OutputTokens >= 0) &&
			(f.ReasoningTokens == nil || *f.ReasoningTokens >= 0)
	}
	return f.MaxOutputTokens == 0 && f.OutputTokens == nil && f.ReasoningTokens == nil &&
		(f.Reason == "workflow_output_invalid" || f.Reason == string(driver.TaskBudgetExceeded) && f.CallSeq == 0)
}

// ValidFor is shared by the terminal tree event and its authorized history row.
func (f PlanetFailure) ValidFor(admission, end int64, failure *providerapi.Failure) bool {
	if !f.valid() || failure == nil || admission < 1 || admission >= end || f.CallSeq != 0 && (f.CallSeq <= admission || f.CallSeq >= end) {
		return false
	}
	if f.Reason == string(driver.TaskBudgetExceeded) {
		return failure.Code == "turn_unknown" || failure.Code == "driver_unknown"
	}
	return failure.Code == "response_invalid"
}

func (p TaskHistoryPage) MarshalJSON() ([]byte, error) {
	if p.Records == nil {
		p.Records = []TaskHistoryRecord{}
	}
	type page TaskHistoryPage
	return json.Marshal(page(p))
}

func (p *TaskHistoryPage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return errTaskHistoryPage
	}
	var page TaskHistoryPage
	var admission *wireSequence
	if o.decode(map[string]any{
		"tree_id": &page.TreeID, "task_id": &page.TaskID, "head_seq": (*wireSequence)(&page.HeadSeq),
		"records": &page.Records, "has_more": &page.HasMore,
	}, map[string]any{
		"admission_seq": &admission, "next_before_seq": (*wireSequence)(&page.NextBeforeSeq),
		"next_after_seq": (*wireSequence)(&page.NextAfterSeq),
	}) != nil || o["next_before_seq"] != nil && page.NextBeforeSeq == 0 ||
		o["next_after_seq"] != nil && page.NextAfterSeq == 0 {
		return errTaskHistoryPage
	}
	page.AdmissionSeq = (*int64)(admission)
	if err := page.validate(); err != nil {
		return err
	}
	*p = page
	return nil
}

func (r *TaskHistoryRecord) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return errTaskHistoryPage
	}
	*r = TaskHistoryRecord{}
	if o.take("type", &r.Type) != nil {
		return errTaskHistoryPage
	}
	required := map[string]any{
		"seq": (*wireSequence)(&r.Seq), "at": &r.At, "run_id": &r.RunID,
		"admission_seq": (*wireSequence)(&r.AdmissionSeq),
	}
	optional := historyDisplayFields(r.Type, &r.Text, &r.Tool, &r.ToolCallSeq)
	switch r.Type {
	case "run.started", "task.admitted":
		required["input"] = &r.Input
		optional = map[string]any{"candidate": &r.Candidate}
		if r.Type == "run.started" {
			optional["steered"] = &r.Steered
		}
	case SteerApplied:
		required["steer_id"] = &r.SteerID
		required["input"] = &r.Input
	case CandidateSwitched:
		required["candidate"] = &r.Candidate
	case "child.admitted":
		required["child"] = &r.Child
	case "run.finished", "task_end":
		optional = map[string]any{"candidate": &r.Candidate}
		if o.takeTurnFailure(&r.Failure, r.Type == "run.finished") != nil {
			return errTaskHistoryPage
		}
		if r.Type == "task_end" {
			optional["planet_failure"] = &r.PlanetFailure
		}
		required["state"] = &r.State
	case "task.state":
		required["state"] = &r.State
		optional = map[string]any{"reason": &r.Reason, "failure": &r.Failure}
	case "task.cancel_requested":
		required["reason"] = &r.Reason
	}
	if o.decode(required, optional) != nil || r.Failure != nil && r.State != "failed" || o["steered"] != nil && !r.Steered || r.Type == "task.state" && o["reason"] != nil &&
		(r.State != "failed" || !driver.ValidTaskStartReason(r.Reason)) {
		return errTaskHistoryPage
	}
	return nil
}

func (p TaskHistoryPage) validate() error {
	if !hexIDPattern.MatchString(p.TreeID) || !hexIDPattern.MatchString(p.TaskID) || p.HeadSeq < 1 ||
		p.AdmissionSeq != nil && (*p.AdmissionSeq < 1 || *p.AdmissionSeq > p.HeadSeq) ||
		!validHistoryRange(p.HeadSeq, p.NextBeforeSeq, p.NextAfterSeq, p.HasMore, len(p.Records)) {
		return errTaskHistoryPage
	}
	var previous TaskHistoryRecord
	var chain candidateChain
	tools := make(toolCallPage)
	for _, r := range p.Records {
		if r.Seq < p.NextBeforeSeq || r.Seq > p.NextAfterSeq || r.Seq <= previous.Seq ||
			!validTimestamp(r.At) || !hexIDPattern.MatchString(r.RunID) ||
			r.AdmissionSeq < 1 || r.AdmissionSeq > r.Seq ||
			p.AdmissionSeq != nil && r.AdmissionSeq != *p.AdmissionSeq {
			return errTaskHistoryPage
		}
		// A node cannot have two concurrent calls. Within a page a change
		// of invocation must start with the new admission itself.
		if previous.Seq != 0 && r.AdmissionSeq != r.Seq &&
			(r.AdmissionSeq != previous.AdmissionSeq || r.RunID != previous.RunID) {
			return errTaskHistoryPage
		}
		if err := r.validateContent(p); err != nil {
			return err
		}
		if !tools.accept(r.RunID, r.Type, r.Tool, r.Seq, r.ToolCallSeq, r.AdmissionSeq, p.NextBeforeSeq) ||
			!chain.accept(r.RunID, r.Seq, r.Candidate, p.NextBeforeSeq) {
			return errTaskHistoryPage
		}
		previous = r
	}
	return nil
}

func (r TaskHistoryRecord) validateContent(p TaskHistoryPage) error {
	if r.PlanetFailure != nil && (r.Type != "task_end" || r.State != "failed" || r.Candidate != nil ||
		!r.PlanetFailure.ValidFor(r.AdmissionSeq, r.Seq, r.Failure)) {
		return errTaskHistoryPage
	}
	if r.Failure != nil && (r.State != "failed" || !r.Failure.Valid() || r.Type != "run.finished" && r.Type != "task_end" && r.Type != "task.state") {
		return errTaskHistoryPage
	}
	root := p.TaskID == p.TreeID
	if !r.Candidate.valid(r.Type, r.Seq, r.State, !root) || r.Candidate != nil && r.Candidate.AdmissionSeq != r.AdmissionSeq {
		return errTaskHistoryPage
	}
	if r.Steered && r.Type != "run.started" || r.Type != SteerApplied && r.SteerID != "" {
		return errTaskHistoryPage
	}
	if r.Type == SteerApplied {
		if !root || r.AdmissionSeq == r.Seq || !validRequestID(r.SteerID) || r.Input == nil || r.Input.Kind != "user" ||
			r.Input.Bytes > HistoryInputInlineBytes || r.Child != nil || r.Text != "" || r.Tool != "" || r.State != "" || r.Reason != "" {
			return errTaskHistoryPage
		}
		return r.Input.validate()
	}
	if r.AdmissionSeq == r.Seq {
		if r.Input == nil || r.Child != nil || r.Text != "" || r.Tool != "" || r.State != "" || r.Reason != "" ||
			root && (r.Type != "run.started" || r.Input.Kind != "user") ||
			!root && (r.Type != "task.admitted" || r.Input.Kind != "delegation") {
			return errTaskHistoryPage
		}
		return r.Input.validate()
	}
	if r.Input != nil || r.Child != nil && r.Type != "child.admitted" ||
		r.Reason != "" && r.Type != "task.cancel_requested" && r.Type != "task.state" ||
		r.State != "" && r.Type != "task.state" && r.Type != "run.finished" && r.Type != "task_end" {
		return errTaskHistoryPage
	}
	var valid bool
	switch r.Type {
	case CandidateSwitched:
		valid = true
	case "child.admitted":
		valid = r.Child != nil && r.Child.AdmissionSeq == r.Seq && hexIDPattern.MatchString(r.Child.TaskID) &&
			r.Child.TaskID != p.TaskID && r.Child.TaskID != p.TreeID
	case "run.finished", "task_end":
		valid = root == (r.Type == "run.finished") && driver.TaskTerminal(r.State).Valid()
	case "task_start":
		valid = !root
	case "task.state":
		valid = r.State == "running" || r.State == "waiting" || !root && (r.State == "failed" || r.State == "cancelled")
		if r.Reason != "" {
			valid = !root && r.State == "failed" && driver.ValidTaskStartReason(r.Reason)
		}
	case "task.cancel_requested":
		switch r.Reason {
		case "cancel_run", "core_closing":
			valid = root
		case "cancel_subtree", "deadline", "failed", "backend_interrupted":
			valid = true
		}
	default:
		return validateHistoryDisplay(r.Type, r.Text, r.Tool)
	}
	if !valid || r.Text != "" || r.Tool != "" {
		return errTaskHistoryPage
	}
	return nil
}

func (v TaskHistoryResult) matchesNotices(p TaskHistoryParams) bool {
	return !slices.ContainsFunc(v.TaskHistory.Records, func(r TaskHistoryRecord) bool {
		return !p.Steering && (r.Type == SteerApplied || r.Steered) || r.Type == driver.ModelFallback && !p.ModelFallbackNotice ||
			r.Candidate != nil && !p.ProfileModelCandidates || r.ToolCallSeq != 0 && !p.ToolCalls ||
			r.PlanetFailure != nil && !(p.IncludePlanetFailure && p.AllowWorkflows)
	})
}

func (p TaskHistoryParams) matches(value any) bool {
	result, ok := value.(TaskHistoryResult)
	return ok && result.Matches(p)
}

// Matches checks the requested node, invocation filter, notices and exclusive cursors.
func (v TaskHistoryResult) Matches(p TaskHistoryParams) bool {
	page := v.TaskHistory
	if page.TreeID != p.TreeID || page.TaskID != p.TaskID || page.HeadSeq != p.HeadSeq ||
		!v.matchesNotices(p) ||
		p.BeforeSeq != nil && *p.BeforeSeq > p.HeadSeq ||
		(page.AdmissionSeq == nil) != (p.AdmissionSeq == nil) ||
		p.AdmissionSeq != nil && *page.AdmissionSeq != *p.AdmissionSeq {
		return false
	}
	if page.NextBeforeSeq == 0 {
		return p.BeforeSeq != nil && *p.BeforeSeq <= 1 || p.AfterSeq != nil && *p.AfterSeq == p.HeadSeq
	}
	if p.AfterSeq != nil {
		return page.NextBeforeSeq-1 == *p.AfterSeq && page.HasMore == (page.NextAfterSeq < p.HeadSeq)
	}
	end := p.HeadSeq
	if p.BeforeSeq != nil {
		end = *p.BeforeSeq - 1
	}
	return page.NextAfterSeq == end && page.HasMore == (page.NextBeforeSeq > 1)
}
