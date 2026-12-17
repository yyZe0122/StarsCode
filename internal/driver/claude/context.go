package claude

import (
	"encoding/json"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Limit context evidence to the latest top-level API response. A tool loop
// can issue several calls, each with a different prompt and cache footprint.
type contextReading struct {
	id, model string
	counts    resultCounts
	complete  bool
	report    *driver.ContextUsage
}

func (r *contextReading) start(raw json.RawMessage) {
	*r = contextReading{}
	var msg struct {
		ID    string
		Model string
		Usage resultCounts
	}
	if json.Unmarshal(raw, &msg) != nil || msg.ID == "" || msg.Model == "" {
		return
	}
	r.id, r.model, r.counts = msg.ID, msg.Model, msg.Usage
	// The initial output count is a placeholder, including in assistant
	// fragments. Only message_delta gives the actual response count.
	r.counts.Output, r.counts.Total = nil, nil
}

func (r *contextReading) update(raw json.RawMessage) {
	// Each reported counter replaces its previous value within this call.
	if r.complete || json.Unmarshal(raw, &r.counts) != nil {
		*r = contextReading{}
	}
}

func (r *contextReading) observeAssistant(id, model string, raw json.RawMessage) {
	if id != r.id || model != r.model || r.report != nil {
		*r = contextReading{}
	}
	if len(raw) == 0 {
		return
	}
	// /context has a structured SDK report. Do not parse the markdown.
	var report struct {
		Model  string                  `json:"model"`
		Used   *providerapi.TokenCount `json:"total_tokens"`
		Window providerapi.TokenCount  `json:"raw_max_tokens"`
	}
	*r = contextReading{}
	if json.Unmarshal(raw, &report) == nil && report.Used != nil && *report.Used >= 0 && report.Window > 0 {
		r.model = report.Model
		r.report = &driver.ContextUsage{UsedTokens: *report.Used, WindowTokens: report.Window}
	}
}

func (r contextReading) snapshot(model string, models map[string]ModelUsage) *driver.ContextUsage {
	if model == "" || model != r.model || len(models) != 1 {
		return nil
	}
	window := models[model].ContextWindow
	if window <= 0 {
		return nil
	}
	if r.report != nil && r.report.WindowTokens == window {
		return r.report
	}
	c := r.counts
	if !r.complete || c.Input == nil || c.Output == nil || c.CacheRead == nil || c.CacheWrite == nil {
		return nil
	}
	u, ok := c.usage()
	if !ok || u.TotalTokens > window {
		return nil
	}
	return &driver.ContextUsage{UsedTokens: u.TotalTokens, WindowTokens: window}
}
