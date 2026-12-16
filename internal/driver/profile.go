package driver

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"unicode"
	"unicode/utf8"
)

type Scope string

const (
	GlobalScope    Scope = "global"
	WorkspaceScope Scope = "workspace"
	ProjectScope   Scope = "project"

	ProfileConflict     SelectionError = "profile_conflict"
	ModalityUnsupported SelectionError = "modality_unsupported"
)

func (s Scope) Valid() bool {
	return s == GlobalScope || s == WorkspaceScope || s == ProjectScope
}

// ProfileRef identifies one host-resolved version without carrying its prompt.
type ProfileRef struct {
	Scope     Scope  `json:"scope"`
	ProfileID string `json:"profile_id"`
	Revision  string `json:"revision"`
}

var profileRevision = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Consume escaped backslashes and paired surrogates before matching lone
// surrogates. encoding/json would silently convert the latter to U+FFFD.
var unicodeEscapes = regexp.MustCompile(`(?i)\\\\|\\u(?:d[89ab][0-9a-f]{2}\\ud[c-f][0-9a-f]{2}|d[89a-f][0-9a-f]{2})`)

// ValidJSONUnicode checks the encoding of a JSON value before decoding it.
func ValidJSONUnicode(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	if bytes.Contains(raw, []byte(`\u`)) {
		for _, escape := range unicodeEscapes.FindAll(raw, -1) {
			if len(escape) == 6 {
				return false
			}
		}
	}
	return true
}

// ValidProfileID checks user-defined identifiers without changing their spelling.
func ValidProfileID(id string) bool {
	if len(id) > 64*utf8.UTFMax || !utf8.ValidString(id) {
		return false
	}
	nonSpace, count := false, 0
	for _, r := range id {
		count++
		if count > 64 || unicode.IsControl(r) {
			return false
		}
		nonSpace = nonSpace || !unicode.IsSpace(r)
	}
	return nonSpace
}

// TemplateFileID maps a validated ID to a single case-safe filename component.
// The underscore prefix is disjoint from all literal filenames.
func TemplateFileID(id string) string {
	if rolePattern.MatchString(id) {
		return id
	}
	return fmt.Sprintf("_%x", sha256.Sum256([]byte(id)))
}

func ProfileFileName(id string) string { return "profile-" + TemplateFileID(id) + ".json" }

func ValidProfileRevision(rev string) bool { return profileRevision.MatchString(rev) }

func (r ProfileRef) Valid() bool {
	return r.Scope.Valid() && ValidProfileID(r.ProfileID) && ValidProfileRevision(r.Revision)
}

// Task arguments and history records must agree on exactly one reference.
func (r *ProfileRef) UnmarshalJSON(raw []byte) error {
	var ref ProfileRef
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') || !json.Valid(raw) || !ValidJSONUnicode(raw) {
		return InvalidSelection
	}
	fields := map[string]any{"scope": &ref.Scope, "profile_id": &ref.ProfileID, "revision": &ref.Revision}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return InvalidSelection
		}
		dst, ok := fields[key.(string)]
		if !ok || d.Decode(dst) != nil {
			return InvalidSelection
		}
		delete(fields, key.(string))
	}
	if !ref.Valid() {
		return InvalidSelection
	}
	*r = ref
	return nil
}
