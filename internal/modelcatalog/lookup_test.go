package modelcatalog

import (
	"slices"
	"testing"
)

func TestLookupExactAndFolded(t *testing.T) {
	c, err := parse([]byte(`{
  "deepseek/deepseek-v4-pro": {"id":"deepseek/deepseek-v4-pro","limit":{"context":1000000,"output":384000}},
  "deepseek/deepseek-v4-flash": {"id":"deepseek/deepseek-v4-flash","limit":{"context":1000000,"output":384000}},
  "deepseek/deepseek-v4-flash-0731": {"id":"deepseek/deepseek-v4-flash-0731","limit":{"context":1000000,"output":384000}},
  "openai/gpt-5.6-sol": {"id":"openai/gpt-5.6-sol","limit":{"context":1050000,"output":128000}},
  "anthropic/claude-sonnet-5": {"id":"anthropic/claude-sonnet-5","limit":{"context":1000000,"output":128000}}
}`))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		q      string
		want   int64
		wantOK bool
	}{
		{"deepseek-v4-pro", 384000, true},
		{"DeepSeekV4Pro", 384000, true},
		{"deepseekv4pro", 384000, true},
		{"deepseek/deepseek-v4-pro", 384000, true},
		{"deepseek2/deepseek/deepseek-v4-pro", 384000, true},
		{"gpt-5.6-sol", 128000, true},
		{"claude-sonnet-5", 128000, true},
		{"flash", 0, false},
		{"pro", 0, false},
		{"gpt", 0, false},
		{"unknown-model-xyz", 0, false},
		{"", 0, false},
	}
	for _, test := range tests {
		lim, ok := lookup(c, test.q)
		if ok != test.wantOK {
			t.Fatalf("%q ok=%v want %v lim=%+v", test.q, ok, test.wantOK, lim)
		}
		if test.wantOK && lim.Output != test.want {
			t.Fatalf("%q output=%d want %d", test.q, lim.Output, test.want)
		}
	}
	miss := (Catalog{index: c}).Lookup("not-a-real-model")
	if miss.Context != DefaultContextWindow || miss.Output != DefaultMaxOutput {
		t.Fatalf("default = %+v", miss)
	}
}

func TestLookupAmbiguousDatedPrefix(t *testing.T) {
	c, err := parse([]byte(`{
  "deepseek/deepseek-v4-flash": {"id":"deepseek/deepseek-v4-flash","limit":{"context":1,"output":1}},
  "deepseek/deepseek-v4-flash-0731": {"id":"deepseek/deepseek-v4-flash-0731","limit":{"context":2,"output":2}},
  "deepseek/deepseek-v4-flash-preview": {"id":"deepseek/deepseek-v4-flash-preview","limit":{"context":3,"output":3}}
}`))
	if err != nil {
		t.Fatal(err)
	}
	if lim, ok := lookup(c, "deepseek-v4-flash"); !ok || lim.Context != 1 {
		t.Fatalf("exact segment should win: ok=%v lim=%+v", ok, lim)
	}
	if _, ok := lookup(c, "deepseek-v4-fla"); ok {
		t.Fatal("short prefix must miss")
	}
}

func TestLookupDatedSuffixOnly(t *testing.T) {
	c, err := parse([]byte(`{
  "lab/only-dated-0731": {"id":"lab/only-dated-0731","limit":{"context":9,"output":9}}
}`))
	if err != nil {
		t.Fatal(err)
	}
	lim, ok := lookup(c, "only-dated")
	if !ok || lim.Context != 9 {
		t.Fatalf("dated suffix lim=%+v ok=%v", lim, ok)
	}
	c, err = parse([]byte(`{
  "lab/only-dated-0731": {"id":"lab/only-dated-0731","limit":{"context":9000}},
  "lab/only-dated-0812": {"id":"lab/only-dated-0812","limit":{"context":8000}}
}`))
	catalog := Catalog{index: c}
	rows := catalog.Candidates("", "only-dated")
	if _, ok := catalog.MatchService("", "only-dated"); err != nil || ok || len(rows) != 2 || rows[0].Basis != "date" || rows[0].Context != 9000 {
		t.Fatalf("conflicting dates = %+v, %v", rows, err)
	}
}

func TestServiceIdentityAndSuggestions(t *testing.T) {
	c := Catalog{}
	const model = "deepseek-flash"
	for _, url := range []string{"https://proxy.invalid", "http://api.deepseek.com", "https://api.deepseek.com.evil.invalid",
		"https://u@api.deepseek.com", "https://api.deepseek.com?service", "https://api.deepseek.com/v2", "https://api.deepseek.com:4430"} {
		rows := c.Candidates(url, model)
		if _, ok := c.MatchService(url, model); ok || len(rows) != 5 {
			t.Fatalf("%s guessed a service: %+v", url, rows)
		}
		for i, provider := range []string{"302ai", "deepseek", "dothoosh", "ruapi", "sensenova"} {
			if r := rows[i]; r.Basis != "alias" || r.ProviderID != provider || r.ModelID != model || r.CanonicalID == "" {
				t.Fatalf("unexpected alias %+v", r)
			}
		}
	}
	for path, want := range map[string]int64{"/inference/openai/v1": 512000, "/inference/go/openai/v1/": 1000000} {
		limits, ok := c.MatchService("https://opencode.ai"+path, "minimax-m3")
		if !ok || limits.Context != want {
			t.Fatalf("wrong service at %s: %+v", path, limits)
		}
	}
	for _, query := range []string{"flash", "deepseekv4"} {
		rows := c.Candidates("", query)
		if _, ok := c.MatchService("", query); ok || len(rows) != MaxCandidates || !slices.Equal(rows, c.Candidates("", query)) {
			t.Fatalf("%q must produce stable bounded suggestions: %+v", query, rows)
		}
	}
	if _, ok := c.MatchService("", "beam"); ok || len(c.Candidates("", "beam")) != 2 {
		t.Fatal("a short keyword alone must not select a service")
	}
	if rows := c.Candidates("", "gemini-3-flash"); len(rows) != 1 || rows[0].Basis != "alias" ||
		rows[0].CanonicalID != "google/gemini-3-flash-preview" {
		t.Fatalf("unambiguous alias = %+v", rows)
	}
}

func TestLookupEmbeddedLimits(t *testing.T) {
	if got := len(embedded().all); got != 734 || embedCount() != got {
		t.Fatalf("embedded model count = %d, cached count = %d; want 734", got, embedCount())
	}
	zero := 0
	for _, m := range embedded().all {
		if m.limits.Context == 0 {
			zero++
		}
	}
	if zero != 16 {
		t.Fatalf("expected 16 zero windows, got %d", zero)
	}
	for _, test := range []struct {
		query string
		want  Limits
	}{
		{"deepseek-v4-flash", Limits{Context: 1_000_000, Output: 384_000}},
		{"deepseek-chat", Limits{Context: 1_000_000, Output: 384_000}},
		{"openai/gpt-5.6-sol", Limits{Context: 1_050_000, Output: 128_000}},
		{"claude-sonnet-5", Limits{Context: 1_000_000, Output: 128_000}},
		{"trendyol/asure-12b", Limits{Context: 131_072, Output: 0}},
		{"openai/gpt-image-1", Limits{Context: DefaultContextWindow, Output: DefaultMaxOutput}},
	} {
		if got := (Catalog{}).Lookup(test.query); got != test.want {
			t.Errorf("%s limits = %+v, want %+v", test.query, got, test.want)
		}
	}
}
