package agentprofile

import (
	"errors"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// FrozenStore belongs to one Core. A revision covers the entire template,
// including its ID, but the admitting scope lives only in the reference.
type FrozenStore struct {
	configDir string
	memory    *sync.Map // revision -> immutable canonical JSON string
}

// NewPersistentFrozenStore takes the Core's canonical config root. Construction
// performs no I/O, so inspecting cold history needs no snapshot directory.
func NewPersistentFrozenStore(configDir string) *FrozenStore {
	return &FrozenStore{configDir: configDir}
}

func NewMemoryFrozenStore() *FrozenStore {
	return &FrozenStore{memory: new(sync.Map)}
}

var errFrozenProfile = errors.New("profile: missing, unsafe or damaged snapshot")

// Freeze an already resolved active template before committing its first
// admission. Resume must use Read, never resolve or republish a template.
func (s *FrozenStore) Freeze(ref driver.ProfileRef, p ProfileV1) error {
	if !ref.Valid() || p.State != Active || p.ProfileID != ref.ProfileID {
		return driver.InvalidSelection
	}
	raw, err := p.MarshalJSON()
	if err != nil || profileRef(ref.Scope, p.ProfileID, raw) != ref {
		return driver.InvalidSelection
	}
	if s.memory != nil {
		s.memory.LoadOrStore(ref.Revision, string(raw))
		return nil
	}
	return session.WriteProfileSnapshot(s.configDir, raw)
}

// Read returns an independent template for a committed reference. The file
// digest covers the original bytes. Recomputing the canonical reference also
// rejects noncanonical JSON stored under a digest of its own.
func (s *FrozenStore) Read(ref driver.ProfileRef) (ProfileV1, error) {
	if !ref.Valid() {
		return ProfileV1{}, driver.InvalidSelection
	}
	var raw []byte
	if s.memory != nil {
		value, ok := s.memory.Load(ref.Revision)
		if !ok {
			return ProfileV1{}, errFrozenProfile
		}
		raw = []byte(value.(string))
	} else {
		var err error
		raw, err = session.ReadProfileSnapshot(s.configDir, ref.Revision, MaxProfileBytes)
		if err != nil {
			return ProfileV1{}, errFrozenProfile
		}
	}
	p, err := Decode(raw)
	if err != nil || p.State != Active {
		return ProfileV1{}, errFrozenProfile
	}
	got, err := p.Ref(ref.Scope)
	if err != nil || got != ref {
		return ProfileV1{}, errFrozenProfile
	}
	return p, nil
}
