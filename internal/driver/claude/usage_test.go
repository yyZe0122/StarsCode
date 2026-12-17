package claude

import (
	"encoding/json"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestRateLimitNoticeOnlyReportsRejection(t *testing.T) {
	const details = `,"rateLimitType":"seven_day","utilization":0.92,"resetsAt":1777000000,"reason":"private"}`
	if n := rateLimitNotice(json.RawMessage(`{"status":"allowed_warning"`+details), promptlang.EN); n != nil {
		t.Fatalf("warning became a rejection: %+v", n)
	}
	n := rateLimitNotice(json.RawMessage(`{"status":"rejected"`+details), promptlang.EN)
	if n == nil || *n != (driver.Notification{Level: "error", Message: "Claude Code request rate limited"}) {
		t.Fatalf("unexpected public notification: %+v", n)
	}
}

func TestResultUsageOutputOnly(t *testing.T) {
	h := Handle{resuming: true, priorCost: providerapi.Cost{Currency: "USD", Micros: 125000}}
	u, err := h.resultUsage(streamFrame{
		Usage:        json.RawMessage(`{"output_tokens":7}`),
		TotalCostUSD: json.RawMessage(`0.125001`),
		ModelUsage:   json.RawMessage(`{"other":{"inputTokens":1000,"outputTokens":500}}`),
	})
	want := providerapi.Usage{Reported: providerapi.UsageOutput, OutputTokens: 7, Cost: providerapi.Cost{Currency: "USD", Micros: 1}}
	if err != nil || u == nil || *u != want || h.UsageSnapshot().Models["other"].Usage.InputTokens != 1000 {
		t.Fatalf("output-only turn: %+v, %v", u, err)
	}
}
