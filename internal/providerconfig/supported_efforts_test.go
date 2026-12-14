package providerconfig

import (
	"errors"
	"slices"
	"testing"
)

func TestSupportedEffortsMatchOnlyDeclaredInstanceAndKey(t *testing.T) {
	dir := managedHome(t)
	managedFile(t, dir, Filename, `{"model":"local/main","provider":{
		"local":{"protocol":"openai-chat","options":{"baseURL":"http://127.0.0.1"},
			"models":{"main":{"reasoningEffort":"high"},"vendor/m":{"id":"wire-id"}},
			"supported_efforts":{"vendor/m":["custom","low"]}},
		"other":{"protocol":"openai-responses","options":{"baseURL":"http://127.0.0.1"},
			"models":{"vendor/m":{}},"supported_efforts":{"vendor/m":["medium"]}},
		"work":{"driver":"codex","executable":"codex","model_ids":["vendor/m","another"],
			"model_efforts":{"another":"high"},"supported_efforts":{"vendor/m":["minimal","high"]}},
		"review":{"driver":"claude","executable":"claude","model_ids":["m"],"supported_efforts":{"m":["max"]}}
	}}`)
	s, err := LoadSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string][]string{
		"local/vendor/m": {"custom", "low"}, "other/vendor/m": {"medium"},
		"work/vendor/m": {"minimal", "high"}, "review/m": {"max"},
		"local/main": nil, "local/wire-id": nil, "local/m": nil, "work/another": nil, "missing/vendor/m": nil,
	} {
		got := s.SupportedEfforts(ref)
		if !slices.Equal(got, want) {
			t.Errorf("supported efforts of %s = %v, want %v", ref, got, want)
		}
		if len(got) > 0 {
			got[0] = "changed"
			if !slices.Equal(s.SupportedEfforts(ref), want) {
				t.Errorf("caller changed snapshot efforts for %s", ref)
			}
		}
	}
	in, err := managedInputs(t, dir).Apply([]Operation{
		{Op: "delete_model", ProviderID: "local", ModelKey: "vendor/m"},
		{Op: "put_provider", ProviderID: "work", Fields: Fields{"model_ids": []any{"another"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"local", "work"} {
		view := in.Inspect(id, "")
		if view.Provider == nil || len(view.Provider.SupportedEfforts) != 0 {
			t.Fatalf("removed key retained efforts for %s", id)
		}
	}
	if !slices.Equal(s.SupportedEfforts("work/vendor/m"), []string{"minimal", "high"}) {
		t.Fatal("saved edit changed a running snapshot")
	}
}

func TestSupportedEffortsRejectUnlistedAndInvalidLevels(t *testing.T) {
	const native = `"protocol":"openai-chat","options":{"baseURL":"http://127.0.0.1"},"models":{"m":{}},`
	for _, declaration := range []string{
		native + `"supported_efforts":{"other":["low"]}`,
		native + `"supported_efforts":{"m":["low","low"]}`,
		native + `"supported_efforts":{"m":[""]}`,
		native + `"supported_efforts":{"m":null}`,
		`"protocol":"anthropic-messages","options":{"baseURL":"http://127.0.0.1"},"models":{"m":{}},"supported_efforts":{"m":["low"]}`,
		`"driver":"codex","executable":"codex","model_ids":["m"],"supported_efforts":{"other":["low"]}`,
		`"driver":"codex","executable":"codex","model_ids":["m"],"supported_efforts":{"m":["custom"]}`,
		`"driver":"claude","executable":"claude","model_ids":["m"],"supported_efforts":{"m":["minimal"]}`,
	} {
		dir := t.TempDir()
		writeOfficialConfig(t, dir, `{"model":"work/m","provider":{"work":{`+declaration+`}}}`)
		if _, err := LoadSnapshot(dir); !errors.Is(err, ConfigError) {
			t.Errorf("invalid supported efforts accepted for %s: %v", declaration, err)
		}
	}
}
