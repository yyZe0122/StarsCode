package agentprofile

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// Consume escaped backslashes and complete surrogate pairs before matching
// lone surrogates. encoding/json would silently replace the latter with U+FFFD.
var unicodeEscapes = regexp.MustCompile(`(?i)\\\\|\\u(?:d[89ab][0-9a-f]{2}\\ud[c-f][0-9a-f]{2}|d[89a-f][0-9a-f]{2})`)

// Decode checks the entire file, including surrounding whitespace, before
// decoding. Use this entry point when the bytes come from standalone storage.
func Decode(raw []byte) (ProfileV1, error) {
	if len(raw) > MaxProfileBytes {
		return ProfileV1{}, errors.New("profile: JSON exceeds 128 KiB")
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return ProfileV1{}, errors.New("profile: expected one UTF-8 JSON object")
	}
	for _, escape := range unicodeEscapes.FindAll(raw, -1) {
		if len(escape) == len(`\ud800`) {
			return ProfileV1{}, errors.New("profile: invalid Unicode escape")
		}
	}
	var p ProfileV1
	fields := map[string]any{
		"schema_version": &p.SchemaVersion, "profile_id": &p.ProfileID, "display_name": &p.DisplayName,
		"state": &p.State, "kind": &p.Kind, "role": &p.Role, "initial_prompt": &p.InitialPrompt,
		"binding": &p.Binding, "fallbacks": &p.Fallbacks, "mode": &p.Mode, "permission_ceiling": &p.PermissionCeiling,
		"worktree": &p.Worktree, "input_modalities": &p.InputModalities, "output_modalities": &p.OutputModalities,
	}
	if err := decodeFields(raw, fields); err != nil {
		return ProfileV1{}, err
	}
	delete(fields, "fallbacks")
	delete(fields, "input_modalities")
	delete(fields, "output_modalities")
	for name := range fields {
		return ProfileV1{}, fmt.Errorf("profile: missing %s", name)
	}
	normalized, _, err := p.canonical()
	return normalized, err
}

func (b *Binding) UnmarshalJSON(raw []byte) error {
	var next Binding
	if err := decodeFields(raw, map[string]any{
		"driver": &next.Driver, "model": &next.Model, "effort": &next.Effort, "slot": &next.Slot,
	}); err != nil {
		return err
	}
	if !next.Valid() {
		return errors.New("profile: invalid binding")
	}
	*b = next
	return nil
}

// raw is one syntactically valid JSON value. Consume only exact field names,
// leaving the missing names in fields for the caller to check.
func decodeFields(raw []byte, fields map[string]any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return errors.New("profile: expected an object")
	}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return err
		}
		name := token.(string)
		dst, ok := fields[name]
		if !ok {
			return errors.New("profile: unknown or repeated field")
		}
		delete(fields, name)
		var value json.RawMessage
		// An empty binding field must never collapse into an omitted field.
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) ||
			name != "initial_prompt" && bytes.Equal(value, []byte(`""`)) || json.Unmarshal(value, dst) != nil {
			return fmt.Errorf("profile: invalid %s", name)
		}
	}
	return nil
}

func (p *ProfileV1) UnmarshalJSON(raw []byte) error {
	next, err := Decode(raw)
	if err != nil {
		return err
	}
	*p = next
	return nil
}

func (p ProfileV1) canonical() (ProfileV1, []byte, error) {
	normalized, err := p.normalize()
	if err != nil {
		return ProfileV1{}, nil, err
	}
	type wire ProfileV1
	raw, err := json.Marshal(wire(normalized))
	if err != nil {
		return ProfileV1{}, nil, err
	}
	if len(raw) > MaxProfileBytes {
		return ProfileV1{}, nil, errors.New("profile: normalized JSON exceeds 128 KiB")
	}
	return normalized, raw, nil
}

// MarshalJSON returns the exact compact bytes covered by the revision.
func (p ProfileV1) MarshalJSON() ([]byte, error) {
	_, raw, err := p.canonical()
	return raw, err
}

func (p ProfileV1) Ref(scope driver.Scope) (driver.ProfileRef, error) {
	if !scope.Valid() {
		return driver.ProfileRef{}, driver.InvalidSelection
	}
	raw, err := p.MarshalJSON()
	if err != nil {
		return driver.ProfileRef{}, err
	}
	return profileRef(scope, p.ProfileID, raw), nil
}

func profileRef(scope driver.Scope, id string, raw []byte) driver.ProfileRef {
	return driver.ProfileRef{Scope: scope, ProfileID: id, Revision: fmt.Sprintf("%x", sha256.Sum256(raw))}
}
