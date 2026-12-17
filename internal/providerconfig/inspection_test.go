package providerconfig

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestInspectionTargetUsesSelectedSavedInputs(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("STARSCODE_INSPECT_MAIN", "")
	t.Setenv("STARSCODE_INSPECT_A", "")
	t.Setenv("STARSCODE_INSPECT_B", "process-b")
	managedFile(t, dir, Filename, `{"model":"base/m","provider":{"base":{"options":{"baseURL":"https://base.invalid"}}}}`)
	managedFile(t, dir, LocalFilename, `{"model":"main/m","provider":{
		"main":{"options":{"baseURL":"https://main.invalid","apiKey":"{env:STARSCODE_INSPECT_MAIN}"}},
		"a":{"type":"claude","options":{"baseURL":"https://a.invalid/gateway","apiKey":"{env:STARSCODE_INSPECT_A}",
			"headers":{"X-Token":"{file:header.txt}"},"anthropicVersion":"2023-06-01","completionPath":"/private"},
			"models":{"vendor/model":{"maxTokens":99}}},
		"b":{"protocol":"responses","options":{"baseURL":"https://b.invalid","apiKey":"{env:STARSCODE_INSPECT_B}"}},
		"public":{"type":"google","options":{"baseURL":"https://public.invalid"}}
	}}`)
	managedFile(t, dir, EnvFilename, "export STARSCODE_INSPECT_A='saved-a'\nSTARSCODE_INSPECT_B=local-b\n")
	managedFile(t, dir, "header.txt", "file-header\n")
	in := managedInputs(t, dir)
	revision := in.Revision([]byte("test"))

	// Replace both managed files after the read, before selecting any instance.
	const updated = `{"model":"a/m","provider":{"a":{"options":{"baseURL":"https://new.invalid","apiKey":"{env:STARSCODE_INSPECT_A}"}}}}`
	managedFile(t, dir, LocalFilename, updated)
	managedFile(t, dir, EnvFilename, "STARSCODE_INSPECT_A=new-a\n")
	check := func(inputs Inputs, id string, want Resolved) {
		t.Helper()
		got, err := inputs.InspectionTarget(id)
		if err != nil || !got.UsageAccess || got.Official != nil || !reflect.DeepEqual(got.HTTP, &want) {
			t.Fatalf("wrong HTTP inspection inputs for %s", id)
		}
		if raw, err := json.Marshal(got); err != nil || string(raw) != "{}" {
			t.Fatal("inspection inputs exposed in JSON")
		}
	}
	check(in, "a", Resolved{Protocol: ProtocolAnthropicMessages, BaseURL: "https://a.invalid/gateway", APIKey: "saved-a",
		Headers: map[string]string{"X-Token": "file-header"}, AnthropicVersion: "2023-06-01"})
	check(in, "b", Resolved{Protocol: ProtocolOpenAIResponses, BaseURL: "https://b.invalid", APIKey: "process-b"})
	check(in, "public", Resolved{Protocol: ProtocolGeminiGenerate, BaseURL: "https://public.invalid"})
	if _, err := in.InspectionTarget("base"); err != driver.UnknownProvider {
		t.Fatal("inspection inherited a provider from the inactive file")
	}
	next := managedInputs(t, dir)
	check(next, "a", Resolved{Protocol: ProtocolOpenAIChat, BaseURL: "https://new.invalid", APIKey: "new-a"})
	if in.Revision([]byte("test")) != revision || next.Revision([]byte("test")) == revision ||
		string(next.config) != updated || string(next.env) != "STARSCODE_INSPECT_A=new-a\n" || os.Getenv("STARSCODE_INSPECT_A") != "" {
		t.Fatal("inspection changed the inputs, managed files or process environment")
	}
}

func TestInspectionTargetOfficialDeclaration(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "not-installed.exe")
	raw, err := json.Marshal(program)
	if err != nil {
		t.Fatal(err)
	}
	managedFile(t, dir, Filename, `{"model":"main/m","provider":{
		"main":{"options":{"baseURL":"https://main.invalid","apiKey":"{file:missing}"}},
		"work":{"driver":"acp","acp_profile":"kimi-code","executable":`+string(raw)+`,"env":{"LANG":"{env:LANG}"}},
		"other":{"driver":"codex","executable":"codex"}
	}}`)
	got, err := managedInputs(t, dir).InspectionTarget("work")
	if err != nil || !got.UsageAccess || got.HTTP != nil || got.Official == nil || got.Official.ID() != "work" ||
		got.Official.Driver() != ACPDriver || got.Official.Executable() != program || got.Official.ACPProfile() != KimiCodeACPProfile {
		t.Fatal("wrong saved official declaration")
	}
	if locale, ok := got.Official.Locale("LANG"); !ok || locale != "{env:LANG}" {
		t.Fatal("official locale reference was changed")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != Filename {
		t.Fatal("official inspection changed the configuration directory")
	}
}

func TestInspectionTargetFixedErrors(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("STARSCODE_INSPECT_MISSING", "")
	check := func(want error) {
		t.Helper()
		got, err := managedInputs(t, dir).InspectionTarget("work")
		if !errors.Is(err, want) || got != (InspectionTarget{}) {
			t.Fatalf("expected only the fixed error %s, got %v", want, err)
		}
		if want != driver.UnknownProvider {
			f := providerapi.FailureOf(err)
			if f == nil || f.Category != "config" || err.Error() != f.Code ||
				(want == ErrCredentialUnavailable) != (f.Code == "credential_missing") {
				t.Fatalf("unexpected configuration failure: %+v", f)
			}
		}
	}
	check(driver.UnknownProvider)
	managedFile(t, dir, Filename, `{"model":"other/m","provider":{"other":{"driver":"claude","executable":"claude"}}}`)
	check(driver.UnknownProvider)
	for _, entry := range []string{
		`{"driver":"codex","executable":"./private-program"}`,
		`{"driver":"claude","executable":"claude","options":{"apiKey":"private"}}`,
		`{"protocol":"openai-chat","type":"claude","options":{"baseURL":"https://example.invalid"}}`,
		`{"options":{"baseURL":"https://user:private@example.invalid"}}`,
		`{"options":{"baseURL":"https://example.invalid","apiKey":"one","\u0061piKey":"two"}}`,
		`{"options":{"baseURL":"https://example.invalid","apiKey":null}}`,
		`{"options":{"baseURL":"https://example.invalid","unknown":"private"}}`,
		`{"options":{"baseURL":"https://example.invalid","headers":{"X-Key":"one","x-key":"two"}}}`,
	} {
		managedFile(t, dir, Filename, `{"model":"work/m","provider":{"work":`+entry+`}}`)
		check(ErrInvalid)
	}
	managedFile(t, dir, Filename, `{"model":"work/m","provider":{"work":{"options":{"baseURL":"https://example.invalid","apiKey":"{env:STARSCODE_INSPECT_MISSING}"}}}}`)
	check(ErrCredentialUnavailable)
	managedFile(t, dir, Filename, `{"model":"work/m","provider":{"work":{"options":{"baseURL":"https://example.invalid","apiKey":"private","headers":{"X-Token":"{file:private-path}"}}}}}`)
	check(ErrCredentialUnavailable)
	managedFile(t, dir, EnvFilename, "PRIVATE=invalid\x00value\n")
	check(ErrInvalid)
}

func TestInstanceMetadataAndDisabledAdmission(t *testing.T) {
	dir := managedHome(t)
	managedFile(t, dir, Filename, `{"model":"p/m","provider":{"p":{"options":{"baseURL":"https://example.invalid"}}}}`)
	in := managedInputs(t, dir)
	check := func(name string, enabled, usage bool) {
		t.Helper()
		catalog, err := in.Catalog()
		if err != nil || len(catalog.Instances) != 1 {
			t.Fatalf("catalog: %+v, %v", catalog, err)
		}
		p := catalog.Instances[0]
		if p.ID != "p" || p.DisplayName != name || p.Enabled != enabled || p.UsageAccess != usage {
			t.Fatalf("unexpected metadata: %+v", p)
		}
	}
	edit := func(fields Fields) {
		t.Helper()
		var err error
		in, err = in.Apply([]Operation{{Op: "put_provider", ProviderID: "p", Fields: fields}})
		if err != nil {
			t.Fatal(err)
		}
	}
	check("p", true, true)
	edit(Fields{"display_name": "Lab", "usage_access": true})
	edit(Fields{"enabled": false})
	check("Lab", false, true)
	_, inspectErr := in.InspectionTarget("p")
	_, snapshotErr := in.Snapshot()
	_, bindErr := in.Apply([]Operation{{Op: "set_binding", Slot: RoleMain, Ref: new("p/m")}})
	for _, err := range []error{inspectErr, snapshotErr, bindErr} {
		f := providerapi.FailureOf(err)
		if !errors.Is(err, ErrInstanceDisabled) || f == nil || f.Code != "instance_disabled" {
			t.Fatalf("disabled admission: %v, %+v", err, f)
		}
	}
	edit(Fields{"enabled": true, "usage_access": false})
	check("Lab", true, false)
	edit(Fields{"display_name": "Renamed"})
	in = managedInputs(t, dir)
	check("Renamed", true, false)
	if target, err := in.InspectionTarget("p"); err != nil || target.HTTP == nil || target.UsageAccess {
		t.Fatalf("re-enabled inspection: %+v, %v", target, err)
	}
}

func TestUsageAccessCreationAndRoundTrip(t *testing.T) {
	dir := managedHome(t)
	fields := Fields{"driver": "codex", "executable": "codex"}
	in, err := managedInputs(t, dir).Init(NewProvider{ID: "first", Fields: fields}, "first/m")
	if err != nil {
		t.Fatal(err)
	}
	in, err = in.Apply([]Operation{{Op: "put_provider", ProviderID: "second", Fields: fields}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		target, err := in.OfficialInspectionTarget(id)
		if err != nil || target.Official == nil || !target.UsageAccess {
			t.Fatalf("new provider %s did not default to enabled usage access: %v", id, err)
		}
	}
	raw, err := json.Marshal(Provider{UsageAccess: new(false)})
	if err != nil {
		t.Fatal(err)
	}
	var p Provider
	if err := json.Unmarshal(raw, &p); err != nil || p.IsUsageAccessEnabled() {
		t.Fatalf("explicit false lost in provider JSON: %s, %v", raw, err)
	}
}

func TestConfigFailureOriginalByteOffsets(t *testing.T) {
	const prefix = `{"model":"p/m", "provider":{"p":{"display_name":"测试", `
	for _, tc := range []struct{ key, suffix, code string }{
		{`"enabled":!`, `}}}`, "invalid_json"},
		{`"enabled":true, "\u0065nabled"`, `:false}}}`, "duplicate_key"},
		{`"usage_access"`, `:"false"}}}`, "invalid_fields"},
		{`"usage_access"`, `:null}}}`, "invalid_fields"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			dir := t.TempDir()
			managedFile(t, dir, LocalFilename, prefix+tc.key+tc.suffix)
			_, err := managedInputs(t, dir).InspectionTarget("p")
			f := providerapi.FailureOf(err)
			if !errors.Is(err, ErrInvalid) || f == nil || f.Code != tc.code || f.File != LocalFilename || f.Offset != int64(len(prefix+tc.key)) {
				t.Fatalf("failure = %+v, want original byte %d", f, len(prefix+tc.key))
			}
		})
	}
}
