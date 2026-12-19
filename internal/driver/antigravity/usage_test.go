package antigravity

import (
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestModelAndUsageQueriesPreserveAuthenticationAndPermissionFailures(t *testing.T) {
	for _, tc := range []struct{ raw, code string }{
		{`{"status":"UNAUTHENTICATED","error":"private-marker"}`, "not_authenticated"},
		{`{"status":"FAILED","error":"Permission denied: private-marker"}`, "permission_denied"},
	} {
		_, modelErr := parseModelList([]byte(tc.raw))
		_, usageErr := parseUsage([]byte(tc.raw))
		for query, err := range map[string]error{"models": modelErr, "usage": usageErr} {
			if got := providerapi.FailureOf(err); got == nil || got.Source != ID || got.Code != tc.code || err.Error() != tc.code {
				t.Errorf("%s failure = %+v, want %s with no raw message", query, got, tc.code)
			}
		}
	}
}

func TestUsageGroupsAndUTCReset(t *testing.T) {
	report, err := parseUsage([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Fast","buckets":[{"id":"fast","name":"Fast","window":"daily","remaining_fraction":0,"reset_time":"2026-12-17T01:02:03+08:00"}]},
		{"name":"Pro","buckets":[{"id":"pro","name":"Pro","window":"weekly","remaining_fraction":0.125}]}
	]}}}`))
	if err != nil || len(report.Groups) != 2 || report.Groups[0].Name != "Fast" || report.Groups[1].Name != "Pro" ||
		len(report.Groups[0].Buckets) != 1 || len(report.Groups[1].Buckets) != 1 {
		t.Fatalf("usage groups: %+v, %v", report, err)
	}
	a, b := report.Groups[0].Buckets[0], report.Groups[1].Buckets[0]
	if a.RemainingPercent == nil || *a.RemainingPercent != 0 || a.ResetTime == nil || *a.ResetTime != time.Date(2026, 12, 16, 17, 2, 3, 0, time.UTC) ||
		b.RemainingPercent == nil || *b.RemainingPercent != 12.5 || b.ResetTime != nil {
		t.Fatalf("quota windows: %+v, %+v", a, b)
	}
}

func TestUsageInvalidReadingsStayUnknown(t *testing.T) {
	for _, raw := range []string{"-0.1", "1.01", `"0"`, "null"} {
		report, err := parseUsage([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Pro","buckets":[
			{"id":"pro","name":"Pro","window":"daily","remaining_fraction":` + raw + `,"reset_time":"2026-12-17T01:02:03+24:00"}
		]}]}}}`))
		if err != nil || len(report.Groups) != 1 || len(report.Groups[0].Buckets) != 1 {
			t.Fatalf("invalid reading %s lost group: %+v, %v", raw, report, err)
		}
		if b := report.Groups[0].Buckets[0]; b.RemainingPercent != nil || b.ResetTime != nil {
			t.Fatalf("invalid reading %s became a known value: %+v", raw, b)
		}
	}
}
