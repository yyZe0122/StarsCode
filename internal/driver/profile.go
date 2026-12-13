package driver

import (
	"bytes"
	"encoding/json"
	"regexp"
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

func ValidProfileID(id string) bool        { return rolePattern.MatchString(id) }
func ValidProfileRevision(rev string) bool { return profileRevision.MatchString(rev) }

func (r ProfileRef) Valid() bool {
	return r.Scope.Valid() && ValidProfileID(r.ProfileID) && ValidProfileRevision(r.Revision)
}

// Task arguments and history records must agree on exactly one reference.
func (r *ProfileRef) UnmarshalJSON(raw []byte) error {
	var ref ProfileRef
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') || !json.Valid(raw) {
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
