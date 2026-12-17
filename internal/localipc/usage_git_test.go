package localipc

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestModelUsageTokenPresenceAndWorkspaceKeys(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	row := ModelUsageSummary{ModelUsageKey: ModelUsageKey{ProviderID: "p", ModelRef: "p/key", ModelID: "actual", Purpose: "chat"}, Calls: 1, CostsMicros: map[string]string{}}
	for _, literal := range []string{"null", `"0"`} {
		if literal != "null" {
			row.UsageReportedCalls = 1
			row.UncachedInputTokens, row.CacheReadTokens, row.CacheWriteTokens = new(int64), new(int64), new(int64)
			row.OutputTokens, row.ReasoningTokens, row.TotalTokens = new(int64), new(int64), new(int64)
		}
		frame := Result{"usage", ModelUsagePage{ModelUsage: []ModelUsageSummary{row}, WorkspaceKeys: []string{a, b}}}
		raw := mustEncode(t, frame)
		if got := mustRead(t, bytes.NewReader(raw)); !reflect.DeepEqual(got, frame) {
			t.Fatalf("usage round trip = %#v", got)
		}
		for _, field := range []string{"uncached_input_tokens", "cache_read_tokens", "cache_write_tokens", "output_tokens", "reasoning_tokens", "total_tokens"} {
			pair := []byte(`"` + field + `":` + literal + ",")
			if !bytes.Contains(raw, pair) {
				t.Fatalf("expected %s in %s", pair, raw)
			}
			if _, err := decodeFrame(bytes.Replace(raw[frameHeaderSize:], pair, nil, 1)); err == nil {
				t.Fatalf("accepted missing %s", field)
			}
		}
		for _, keys := range []string{a + `","` + a, b + `","` + a} {
			if _, err := decodeFrame(bytes.Replace(raw[frameHeaderSize:], []byte(a+`","`+b), []byte(keys), 1)); err == nil {
				t.Fatalf("accepted unsorted or duplicate keys %s", keys)
			}
		}
	}
}

func TestWorkspaceGitSummaryWire(t *testing.T) {
	page := WorkspaceGitSummaryPage{
		GitSummary: GitSummary{HeadState: "branch", Branch: "main", ShortSHA: "abcdef0", IncompleteReasons: []string{}},
		Subrepos:   []GitSubrepo{{Path: "child", GitSummary: GitSummary{HeadState: "unborn", Incomplete: true, IncompleteReasons: []string{"binary"}}}},
	}
	frame := Result{"git", WorkspaceGitSummaryResult{page}}
	raw := mustEncode(t, frame)
	if got := mustRead(t, bytes.NewReader(raw)); !reflect.DeepEqual(got, frame) {
		t.Fatalf("Git round trip = %#v", got)
	}
	for _, change := range [][2]string{{`"head_state":"branch"`, `"head_state":"detached"`}, {`"child"`, `"../outside"`}, {`"incomplete":true`, `"incomplete":false`}, {`"binary"`, `"subrepo_limit"`}} {
		if _, err := decodeFrame(bytes.Replace(raw[frameHeaderSize:], []byte(change[0]), []byte(change[1]), 1)); err == nil {
			t.Fatalf("accepted Git summary with %v", change)
		}
	}
}
