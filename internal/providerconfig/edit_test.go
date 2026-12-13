package providerconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const managedFixture = `{"$schema":"./agent.schema.json","model":"router/vendor/a","roles":["reviewer"],"models":{"web":"work/known","compact":"router/vendor/a"},
"provider":{"router":{"protocol":"openai-chat","options":{"baseURL":"https://user:sentinel@api.example.invalid/private?token=sentinel","apiKey":"{env:EDIT_KEY}","headers":{"Authorization":"literal-sentinel","Other":"{file:path-sentinel}"}},"models":{"vendor/a":{"temperature":1.25,"maxTokens":554,"limit":{"context":32000,"output":321}}}},
"work":{"driver":"codex","executable":"codex"}},"chat":{"task":{"enabled":false},"web":{"enabled":false,"tavily_key":"web-sentinel"}},"mcp":{"enabled":false,"servers":{"a":{"env":{"A":"mcp-sentinel"}}}}}`

func managedHome(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "config")
	if err := CreateHome(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func managedFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func managedInputs(t *testing.T, dir string) Inputs {
	t.Helper()
	in, err := ReadInputs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func TestTargetedEditsBindFinalCandidateAndPreserveSecrets(t *testing.T) {
	dir := managedHome(t)
	managedFile(t, dir, Filename, "base untouched")
	managedFile(t, dir, LocalFilename, managedFixture)
	auth := filepath.Join(dir, "platform", "v2", "auth", "codex", "work")
	if err := os.MkdirAll(auth, 0700); err != nil {
		t.Fatal(err)
	}
	managedFile(t, auth, "marker", "untouched")
	in := managedInputs(t, dir)
	view := in.Inspect("router", "vendor/a")
	if view.State != "editable" || view.Model.MaxTokens != 554 || view.Provider.Options.BaseURL != "https://api.example.invalid" ||
		view.Provider.Options.Headers["Other"].Source != "file" || view.Provider.Options.Headers["Authorization"].Source != "literal" {
		t.Fatal("invalid safe projection")
	}
	raw, _ := json.Marshal(view)
	if bytes.Contains(raw, []byte("sentinel")) {
		t.Fatal("management disclosed credentials")
	}
	drop := Operation{Op: "delete_model", ProviderID: "router", ModelKey: "vendor/a"}
	official := Operation{Op: "delete_provider", ProviderID: "work"}
	for _, op := range []Operation{drop, official, {Op: "delete_provider", ProviderID: "router"}} {
		if _, err := in.Apply([]Operation{op}); !errors.Is(err, ErrInUse) {
			t.Fatalf("%s in-use error = %v", op.Op, err)
		}
	}
	for _, fields := range []Fields{
		{"options": Fields{"apiKey": "sentinel"}}, {"options": Fields{"apiKey": "{file:sentinel}"}},
		{"options": Fields{"headers": Fields{"New": "sentinel"}}}, {"options": Fields{"APIKEY": "sentinel"}},
		{"options": Fields{"baseURL": "https://secret@host"}}, {"driver": "codex", "executable": "codex"}, {"protocol": "bad"},
	} {
		if _, err := in.Apply([]Operation{{Op: "put_provider", ProviderID: "router", Fields: fields}}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("unsafe patch = %v", err)
		}
	}
	in, err := in.Apply([]Operation{
		{Op: "put_model", ProviderID: "router", ModelKey: "vendor/a", Fields: Fields{"name": "Edited", "limit": Fields{"output": 777}}},
		{Op: "put_provider", ProviderID: "router", Fields: Fields{"options": Fields{"headers": Fields{"New": "{env:NEW_KEY}"}}}},
		official, {Op: "set_binding", Slot: RoleWeb, Ref: new("")},
	})
	if err != nil {
		t.Fatal(err)
	}
	original, _, _ := decodeObject([]byte(managedFixture))
	doc, _, err := decodeObject(in.config)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"$schema", "chat", "roles", "mcp"} {
		a, _ := json.Marshal(original[field])
		b, _ := json.Marshal(doc[field])
		if !bytes.Equal(a, b) {
			t.Fatalf("changed %s", field)
		}
	}
	for _, value := range []string{"{env:EDIT_KEY}", "{file:path-sentinel}", "literal-sentinel", "{env:NEW_KEY}", "?token=sentinel", `"temperature":1.25`, `"context":32000`, `"output":777`, `"maxTokens":554`} {
		if !bytes.Contains(in.config, []byte(value)) {
			t.Fatal("untouched field lost")
		}
	}
	if _, err := in.Apply([]Operation{{Op: "set_binding", Slot: RoleMain, Ref: new("")}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("cleared main: %v", err)
	}
	in, err = in.Apply([]Operation{drop, {Op: "put_model", ProviderID: "router", ModelKey: "vendor/b", Fields: Fields{}},
		{Op: "set_binding", Slot: RoleMain, Ref: new("router/vendor/b")}, {Op: "set_binding", Slot: RoleCompact, Ref: new("")}})
	if err != nil || in.Inspect("router", "vendor/b").Main != "router/vendor/b" {
		t.Fatalf("batch rebind: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(auth, "marker")); err != nil || string(data) != "untouched" {
		t.Fatal("auth marker changed")
	}
	if data, err := os.ReadFile(filepath.Join(dir, Filename)); err != nil || string(data) != "base untouched" {
		t.Fatal("base config changed")
	}
}

func TestRepairableFieldsAndAmbiguousJSON(t *testing.T) {
	dir := managedHome(t)
	managedFile(t, dir, Filename, managedFixture)
	for _, bad := range []string{"{", `{} {}`, `{"provider":{"x":{"options":{"apiKey":"a","\u0061piKey":"b"}}}}`, `{"a":[{"x":0,"x":1}]}`, "[]", "\xff"} {
		managedFile(t, dir, LocalFilename, bad)
		in := managedInputs(t, dir)
		v := in.Inspect("", "")
		if v.State != "invalid" || v.Diagnostic.File != LocalFilename || v.Diagnostic.Offset < 1 {
			t.Fatalf("bad diagnostic %v", v.Diagnostic)
		}
		if _, err := in.Snapshot(); err == nil {
			t.Fatal("bad local fell back to base")
		}
		if _, err := in.Apply([]Operation{{Op: "set_binding", Slot: RoleMain, Ref: new("router/vendor/a")}}); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		if string(managedInputs(t, dir).config) != bad {
			t.Fatal("ambiguous input changed")
		}
	}
	managedFile(t, dir, LocalFilename, strings.Replace(managedFixture, "1.25", "12", 1))
	in := managedInputs(t, dir)
	if in.Inspect("router", "vendor/a").State != "invalid" {
		t.Fatal("missed invalid field")
	}
	in, err := in.Apply([]Operation{{Op: "put_model", ProviderID: "router", ModelKey: "vendor/a", Fields: Fields{"temperature": 1}}})
	if err != nil || in.Inspect("router", "vendor/a").State != "editable" {
		t.Fatalf("repair: %v", err)
	}
	managedFile(t, dir, LocalFilename, "{}"+strings.Repeat(" ", maxConfigBytes))
	if _, err := ReadInputs(dir); !errors.Is(err, ErrInvalid) {
		t.Fatalf("file size check = %v", err)
	}
}

func TestManagedHeadersRejectCaseCollisionsAndAllowExactRemoval(t *testing.T) {
	dir := managedHome(t)
	conflict := Fields{"Authorization": "{env:KEEP}", "authorization": "{env:OTHER}"}
	provider := NewProvider{ID: "router", Fields: Fields{"options": Fields{"baseURL": "https://example.invalid", "headers": conflict}}}
	if _, err := managedInputs(t, dir).Init(provider, "router/m"); !errors.Is(err, ErrInvalid) || managedInputs(t, dir).Active != "" {
		t.Fatalf("ambiguous initialization: %v", err)
	}
	put := func(headers Fields) Operation {
		return Operation{Op: "put_provider", ProviderID: "router", Fields: Fields{"options": Fields{"headers": headers}}}
	}
	const original = `{"model":"router/m","provider":{"router":{"options":{"baseURL":"https://example.invalid","headers":{"Authorization":"{env:KEEP}","Other":"{file:keep}"}}}}}`
	managedFile(t, dir, Filename, original)
	managedFile(t, dir, EnvFilename, "KEEP=old\nOTHER=old\n")
	in := managedInputs(t, dir)
	for _, headers := range []Fields{conflict, {"authorization": "{env:OTHER}"}} {
		if _, err := in.Apply([]Operation{put(headers)}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ambiguous header edit: %v", err)
		}
	}
	if string(managedInputs(t, dir).config) != original {
		t.Fatal("rejected header edit changed the original")
	}
	managedFile(t, dir, Filename, strings.Replace(original, `"Other":`, `"authorization":"{env:OTHER}","Other":`, 1))
	in = managedInputs(t, dir)
	target := CredentialTarget{ProviderID: "router", Field: "headers", Header: "Authorization"}
	for _, value := range []*string{nil, new("replacement")} {
		if _, err := in.Credential(target, "KEEP", value); !errors.Is(err, ErrInvalid) {
			t.Fatalf("ambiguous credential target: %v", err)
		}
	}
	if after := managedInputs(t, dir); !bytes.Equal(after.env, in.env) || !bytes.Equal(after.config, in.config) {
		t.Fatal("ambiguous credentials changed files")
	}
	next, err := in.Apply([]Operation{put(Fields{"authorization": ""})})
	if err != nil {
		t.Fatal(err)
	}
	headers := next.Inspect("router", "").Provider.Options.Headers
	if len(headers) != 2 || headers["Authorization"].Key != "KEEP" || !bytes.Contains(next.config, []byte("{file:keep}")) {
		t.Fatal("repair removed or rewrote another header")
	}
}

func TestDeleteModelProtectsSelectedKeyBeforeEdits(t *testing.T) {
	const both = `{"model":"router/m","provider":{"router":{"options":{"baseURL":"https://example.invalid"},"models":{"m":{"id":"exact"},"router/m":{"id":"alias"}}}}}`
	const disabled = `{"model":"work/main","provider":{"work":{"driver":"codex","executable":"codex"},"router":{"options":{"baseURL":"https://example.invalid"},"models":{"m":{},"router/m":{}}}},"models":{"web":"router/m"},"chat":{"web":{"enabled":false}}}`
	drop := Operation{Op: "delete_model", ProviderID: "router", ModelKey: "m"}
	alias := Operation{Op: "delete_model", ProviderID: "router", ModelKey: "router/m"}
	add := Operation{Op: "put_model", ProviderID: "router", ModelKey: "m", Fields: Fields{}}
	rebind := Operation{Op: "set_binding", Slot: RoleMain, Ref: new("router/router/m")}
	bindMain := Operation{Op: "set_binding", Slot: RoleMain, Ref: new("router/m")}
	clearWeb := Operation{Op: "set_binding", Slot: RoleWeb, Ref: new("")}
	onlyAlias := strings.Replace(both, `"m":{"id":"exact"},`, "", 1)
	for _, tc := range []struct {
		name, config string
		ops          []Operation
		wantMain     string
	}{
		{"exact before alias", both, []Operation{drop}, ""},
		{"unused alias", both, []Operation{alias}, "router/m"},
		{"empty catalog", onlyAlias, []Operation{alias}, ""},
		{"shadowed alias", onlyAlias, []Operation{add, alias}, ""},
		{"explicit nested rebind", both, []Operation{drop, rebind}, "router/router/m"},
		{"disabled web", disabled, []Operation{drop}, ""},
		{"cleared before deletion", disabled, []Operation{clearWeb, drop}, "work/main"},
		{"new slot selects remaining alias", disabled, []Operation{drop, clearWeb, bindMain}, "router/m"},
		{"new slot cannot use removed key", disabled, []Operation{drop, alias, clearWeb, bindMain}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := managedHome(t)
			managedFile(t, dir, Filename, tc.config)
			_, err := managedInputs(t, dir).Apply(tc.ops)
			saved := managedInputs(t, dir)
			if tc.wantMain == "" {
				if !errors.Is(err, ErrInUse) || string(saved.config) != tc.config {
					t.Fatalf("expected unchanged file and config_in_use, got %v", err)
				}
				return
			}
			for _, op := range tc.ops {
				if op.Op == "delete_model" && saved.Inspect("router", op.ModelKey).Model != nil {
					t.Fatalf("deleted model %q still present", op.ModelKey)
				}
			}
			view := saved.Inspect("", "")
			if err != nil || view.State != "editable" || view.Main != tc.wantMain || view.Models[RoleWeb] != "" {
				t.Fatalf("unexpected final bindings %q %v: %v", view.Main, view.Models, err)
			}
		})
	}
}

func TestManagedSlotDriverRestrictions(t *testing.T) {
	dir := managedHome(t)
	program, err := json.Marshal(filepath.Join(dir, "kimi-code.exe"))
	if err != nil {
		t.Fatal(err)
	}
	managedFile(t, dir, Filename, `{"model":"native/m","provider":{
		"native":{"options":{"baseURL":"https://example.invalid"}},
		"codex":{"driver":"codex","executable":"codex"},"claude":{"driver":"claude","executable":"claude"},
		"acp":{"driver":"acp","acp_profile":"kimi-code","executable":`+string(program)+`}},
		"chat":{"task":{"enabled":false},"web":{"enabled":false},"compaction":{"enabled":false}}}`)
	in := managedInputs(t, dir)
	for _, tc := range []struct {
		ref            string
		child, compact bool
	}{
		{"codex/m", true, false},
		{"claude/m", true, false},
		{"acp/m", false, false},
		{"native/m", true, true},
	} {
		for _, slot := range []string{RoleMain, RoleSubagent, RoleWeb, RoleCompact} {
			next, err := in.Apply([]Operation{{Op: "set_binding", Slot: slot, Ref: &tc.ref}})
			if (slot == RoleSubagent || slot == RoleWeb) && !tc.child || slot == RoleCompact && !tc.compact {
				if !errors.Is(err, ErrInvalid) || !bytes.Equal(managedInputs(t, dir).config, in.config) {
					t.Fatalf("invalid binding %s = %s: %v", slot, tc.ref, err)
				}
			} else if err != nil {
				t.Fatalf("valid binding %s = %s: %v", slot, tc.ref, err)
			}
			in = next
		}
	}
}

func TestModelResponseFormatClearsOverrideOnDisk(t *testing.T) {
	const raw = `{"model":"router/vendor/m","provider":{"router":{"options":{"baseURL":"https://example.invalid","responseFormat":"json_schema"},"models":{"vendor/m":{"responseFormat":"json_object","reasoningEffort":""}}}}}`
	clear := Fields{"responseFormat": ""}
	for _, op := range []Operation{
		{Op: "put_model", ProviderID: "router", ModelKey: "vendor/m", Fields: clear},
		{Op: "put_provider", ProviderID: "router", Fields: Fields{"models": Fields{"vendor/m": clear}}},
	} {
		t.Run(op.Op, func(t *testing.T) {
			dir := managedHome(t)
			managedFile(t, dir, Filename, raw)
			if _, err := managedInputs(t, dir).Apply([]Operation{op}); err != nil {
				t.Fatal(err)
			}
			saved := managedInputs(t, dir)
			doc, _, err := decodeObject(saved.config)
			if err != nil {
				t.Fatal(err)
			}
			model := doc["provider"].(Fields)["router"].(Fields)["models"].(Fields)["vendor/m"].(Fields)
			if _, present := model["responseFormat"]; present || model["reasoningEffort"] != "" {
				t.Fatal("empty enum persisted or ordinary string lost")
			}
			snapshot, err := saved.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := snapshot.Resolve(snapshot.Main)
			if err != nil || resolved.ResponseFormat != "json_schema" {
				t.Fatalf("provider format not inherited: %v", err)
			}
		})
	}
	dir := managedHome(t)
	managedFile(t, dir, Filename, strings.Replace(raw, "json_object", "", 1))
	in := managedInputs(t, dir)
	if _, err := in.Apply([]Operation{{Op: "put_model", ProviderID: "router", ModelKey: "vendor/m", Fields: Fields{"name": "unrelated"}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("retained invalid empty enum: %v", err)
	}
	repair := Fields{"options": Fields{"responseFormat": ""}, "models": Fields{"vendor/m": clear}}
	next, err := in.Apply([]Operation{{Op: "put_provider", ProviderID: "router", Fields: repair}})
	if err != nil || !bytes.Contains(next.config, []byte(`"responseFormat":""`)) || next.Inspect("", "").State != "editable" {
		t.Fatalf("repair must preserve provider-level empty string: %v", err)
	}
}

func TestPrivateCredentialRoundTripAndSharedKeys(t *testing.T) {
	dir := managedHome(t)
	fixture := strings.Replace(managedFixture, "literal-sentinel", "{env:AUTH_HEADER}", 1)
	managedFile(t, dir, Filename, fixture)
	original := "# keep\r\n  export EDIT_KEY=old\r\nA='x # y'\nEDIT_KEY=second\nedit_key=lower\r\n# last"
	managedFile(t, dir, EnvFilename, original)
	target := CredentialTarget{ProviderID: "router", Field: "apiKey"}
	in := managedInputs(t, dir)
	t.Setenv("EDIT_KEY", "process-sentinel")
	for _, v := range []string{"", "x\ry", "\ny", "x\x00", " x", "x ", "\xff", strings.Repeat("x", 1<<20)} {
		if _, err := in.Credential(target, "EDIT_KEY", &v); !errors.Is(err, ErrCredential) {
			t.Fatalf("invalid value: %v", err)
		}
	}
	for _, key := range []string{"1BAD", "A=B", "EDIT KEY", "MISSING", ""} {
		if _, err := in.Credential(target, key, new("x")); !errors.Is(err, ErrCredential) {
			t.Fatal("accepted invalid key")
		}
	}
	if string(managedInputs(t, dir).env) != original {
		t.Fatal("rejected input modified env")
	}
	const secret = `"synthetic=#'key"`
	next, err := in.Credential(target, "EDIT_KEY", new(secret))
	if err != nil {
		t.Fatal(err)
	}
	checkPrivateFile(t, filepath.Join(dir, EnvFilename))
	loaded, err := LoadEnvFromConfigDir(dir)
	if err != nil || loaded["EDIT_KEY"] != secret {
		t.Fatal("round trip failed")
	}
	want := "# keep\r\nEDIT_KEY=\"" + secret + "\"\r\nA='x # y'\n"
	lower := "edit_key=lower\r\n"
	if runtime.GOOS == "windows" {
		lower = ""
	}
	if string(next.env) != want+lower+"# last" {
		t.Fatal("line preservation or duplicate cleanup failed")
	}
	meta := next.Inspect("router", "").Provider.Options.APIKey
	if !meta.LocalSet || !meta.ProcessOverride || os.Getenv("EDIT_KEY") != "process-sentinel" {
		t.Fatal("process priority changed")
	}
	next, err = next.Credential(target, "EDIT_KEY", nil)
	if err != nil || string(next.env) != "# keep\r\nA='x # y'\n"+lower+"# last" {
		t.Fatal("delete left duplicates or changed unrelated lines")
	}
	header := CredentialTarget{ProviderID: "router", Field: "headers", Header: "Authorization"}
	if _, err := next.Credential(header, "AUTH_HEADER", new("'quoted'")); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"mcp-sentinel", "web-sentinel", "{env:AUTH_HEADER}"} {
		ref := "{env:EDIT_KEY}"
		if runtime.GOOS == "windows" {
			ref = "{env:edit_key}"
		}
		managedFile(t, dir, Filename, strings.Replace(fixture, field, ref, 1))
		for _, v := range []*string{nil, new("x")} {
			if _, err := managedInputs(t, dir).Credential(target, "EDIT_KEY", v); !errors.Is(err, ErrShared) {
				t.Fatalf("shared key: %v", err)
			}
		}
	}
}

func TestPublicationFailsBeforeReplacement(t *testing.T) {
	dir := managedHome(t)
	managedFile(t, dir, Filename, managedFixture)
	managedFile(t, dir, EnvFilename, "EDIT_KEY=old\n")
	in := managedInputs(t, dir)
	target := CredentialTarget{ProviderID: "router", Field: "apiKey"}
	if err := os.Link(filepath.Join(dir, EnvFilename), filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := in.Credential(target, "EDIT_KEY", new("synthetic")); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("hard link: %v", err)
	}
	if !bytes.Equal(managedInputs(t, dir).env, in.env) {
		t.Fatal("failed replacement changed original")
	}
	if paths, _ := filepath.Glob(filepath.Join(dir, ".config-*")); len(paths) != 0 {
		t.Fatal("left temp files")
	}
	managedFile(t, dir, LocalFilename, managedFixture)
	if _, err := in.Apply([]Operation{{Op: "set_binding", Slot: RoleWeb, Ref: new("")}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("active file changed: %v", err)
	}
	file, err := privateTemp(dir)
	if err != nil {
		t.Fatal(err)
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	checkPrivateFile(t, name)
}
