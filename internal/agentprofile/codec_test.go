package agentprofile

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const minimal = `{"schema_version":1,"profile_id":"review","display_name":"Review","state":"active","kind":"planet","role":"reviewer","initial_prompt":"","binding":{"slot":"default"},"mode":"plan","permission_ceiling":[],"worktree":"inherit"}`

func TestProfileCanonicalRevision(t *testing.T) {
	const input = `{
		"binding":{"model":"router/vendor/model","driver":"custom"},
		"initial_prompt":"审查\r\n\ud83c\udf1f","display_name":"Review",
		"schema_version":1,"state":"active","profile_id":"review","kind":"planet","role":"reviewer",
		"mode":"agent","worktree":"inherit","permission_ceiling":["task","shell","file_write","mcp"],
		"output_modalities":["video","text","image"],"input_modalities":["text","image"]
	}`
	const want = `{"schema_version":1,"profile_id":"review","display_name":"Review","state":"active","kind":"planet","role":"reviewer","initial_prompt":"审查\n🌟","binding":{"driver":"custom","model":"router/vendor/model"},"mode":"agent","permission_ceiling":["file_write","mcp","shell","task"],"worktree":"inherit","input_modalities":["image","text"],"output_modalities":["image","text","video"]}`
	p, err := Decode([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	if p.InitialPrompt != "审查\n🌟" || p.Permissions() != driver.AllEffects || p.Binding.Model != "router/vendor/model" {
		t.Fatalf("decoded profile = %+v", p)
	}
	raw, err := json.Marshal(p)
	if err != nil || string(raw) != want {
		t.Fatalf("canonical bytes = %s, %v", raw, err)
	}
	ref, err := p.Ref(driver.WorkspaceScope)
	if err != nil || !ref.Valid() || ref.ProfileID != p.ProfileID || ref.Scope != driver.WorkspaceScope ||
		ref.Revision != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) {
		t.Fatalf("ref = %+v, %v", ref, err)
	}
	slices.Reverse(p.PermissionCeiling)
	slices.Reverse(p.OutputModalities)
	other, err := p.Ref(driver.ProjectScope)
	if err != nil || other.Revision != ref.Revision || p.PermissionCeiling[0] != "task" || p.OutputModalities[0] != Video {
		t.Fatalf("order or scope changed the hash, or caller was mutated: %+v, %v", other, err)
	}
	if _, err := p.Ref("unknown"); !errors.Is(err, driver.InvalidSelection) {
		t.Fatalf("bad scope: %v", err)
	}
}

func TestProfileExampleAndModalityDefaults(t *testing.T) {
	raw, err := os.ReadFile("../../configs/agent-profile.json.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{raw, []byte(minimal)} {
		p, err := Decode(data)
		if err != nil || p.Permissions() != 0 || p.PermissionCeiling == nil || p.Binding != (Binding{Slot: DefaultSlot}) ||
			!slices.Equal(p.InputModalities, []string{Text}) || !slices.Equal(p.OutputModalities, []string{Text}) || p.CheckModalities() != nil {
			t.Fatalf("decoded = %+v, %v", p, err)
		}
	}
	for _, field := range []string{"input_modalities", "output_modalities"} {
		for _, modality := range []string{Image, Video} {
			data := fmt.Sprintf(`{"%s":["%s"],%s`, field, modality, minimal[1:])
			p, err := Decode([]byte(data))
			if err != nil || !errors.Is(p.CheckModalities(), driver.ModalityUnsupported) {
				t.Errorf("%s %s: %+v, %v", field, modality, p, err)
			}
		}
	}
}

func TestProfileStrictObject(t *testing.T) {
	replace := func(old, next string) string { return strings.Replace(minimal, old, next, 1) }
	add := func(field string) string { return "{" + field + "," + minimal[1:] }
	binding := func(fields string) string { return replace(`"slot":"default"`, fields) }
	original := strings.Replace(replace("review", "../a"), "reviewer", "Reviewer", 1)
	if p, err := Decode([]byte(original)); err != nil || p.ProfileID != "../a" || p.Role != "Reviewer" {
		t.Fatalf("changed profile ID or role: %+v, %v", p, err)
	}
	for name, raw := range map[string]string{
		"not object": `[]`, "trailing": minimal + `{}`, "incomplete": minimal[:len(minimal)-1],
		"utf8": replace("Review", "\xff"), "surrogate": replace("Review", `\ud800`),
		"version": replace("1", "2"), "missing prompt": replace(`"initial_prompt":"",`, ""),
		"null prompt": replace(`""`, "null"), "empty name": replace("Review", " "),
		"extra scope": add(`"scope":"project"`), "extra revision": add(`"revision":"absent"`),
		"duplicate escaped key": add(`"\u0072ole":"general"`), "case alias": replace("role", "Role"),
		"credential": add(`"apiKey":"secret"`), "env": add(`"env":{}`),
		"id": replace("review", `../a\u0000`), "kind": replace("planet", "child"), "role": replace("reviewer", `\u3000`),
		"state": replace("active", "disabled"), "mode": replace("plan", "read"), "worktree": replace("inherit", "shared"),
		"missing permissions": replace(`"permission_ceiling":[],`, ""), "null permissions": replace("[]", "null"),
		"permission": replace("[]", `["write"]`), "repeated permission": replace("[]", `["task","task"]`),
		"null item": replace("[]", `[null]`), "null modalities": add(`"input_modalities":null`),
		"empty modalities": add(`"input_modalities":[]`), "bad modality": add(`"output_modalities":["audio"]`),
		"repeat modality": add(`"input_modalities":["image","image"]`),
		"empty binding":   binding(""), "unknown slot": binding(`"slot":"web"`),
		"mixed binding":          binding(`"slot":"default","driver":"native","model":"provider/model"`),
		"empty driver in slot":   binding(`"slot":"default","driver":""`),
		"empty slot in explicit": binding(`"driver":"native","model":"p/m","slot":""`),
		"nested extra":           binding(`"slot":"default","executable":"tool"`),
		"nested duplicate":       binding(`"slot":"default","sl\u006ft":"default"`),
		"incomplete binding":     binding(`"driver":"native"`), "missing instance": binding(`"driver":"native","model":"/m"`),
		"missing model": binding(`"driver":"native","model":"p/"`), "bare model": binding(`"driver":"native","model":"m"`),
		"driver spaces": binding(`"driver":"native ","model":"p/m"`),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Decode([]byte(raw)); err == nil {
				t.Fatal("accepted invalid template")
			}
		})
	}
}

func TestProfileSizeLimits(t *testing.T) {
	padded := minimal + strings.Repeat(" ", MaxProfileBytes-len(minimal))
	p, err := Decode([]byte(padded))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode([]byte(padded + " ")); err == nil {
		t.Fatal("ignored oversized input whitespace")
	}
	expanded := strings.Replace(minimal, `""`, `"`+strings.Repeat("x", MaxProfileBytes-len(minimal))+`"`, 1)
	if _, err := Decode([]byte(expanded)); err == nil {
		t.Fatal("modality defaults overflowed canonical size")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	p.InitialPrompt = strings.Repeat("x", MaxProfileBytes-len(raw))
	if raw, err = json.Marshal(p); err != nil || len(raw) != MaxProfileBytes {
		t.Fatalf("canonical boundary = %d bytes, %v", len(raw), err)
	}
	p.InitialPrompt += "x"
	if _, err := p.Ref(driver.GlobalScope); err == nil {
		t.Fatal("signed oversized template")
	}
}
