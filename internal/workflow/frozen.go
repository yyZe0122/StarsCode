package workflow

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Each wrapper includes one ID (up to six JSON bytes per code point),
// a scope, a revision and fixed field names. Check the final encoded bytes.
const frozenWrapperBytes = 256 + 64*6
const maxFrozenBytes = MaxWorkflowBytes + frozenWrapperBytes + 64*(agentprofile.MaxProfileBytes+frozenWrapperBytes)

var errFrozenWorkflow = errors.New("workflow: missing, unsafe or damaged snapshot")

type frozenWorkflow struct {
	Ref      Ref             `json:"workflow_ref"`
	Workflow WorkflowV1      `json:"workflow"`
	Profiles []frozenProfile `json:"profiles"`
}

type frozenProfile struct {
	Ref     driver.ProfileRef      `json:"profile_ref"`
	Profile agentprofile.ProfileV1 `json:"profile"`
}

// FrozenStore belongs to one Core. Construction and cold history need no I/O.
type FrozenStore struct {
	configDir string
	memory    *sync.Map // digest -> immutable canonical JSON string
}

func NewPersistentFrozenStore(configDir string) *FrozenStore {
	return &FrozenStore{configDir: configDir}
}

func NewMemoryFrozenStore() *FrozenStore {
	return &FrozenStore{memory: new(sync.Map)}
}

// Freeze publishes only the effective templates already resolved at startup.
// The caller commits the returned digest with the first run.started.
func (s *FrozenStore) Freeze(ref Ref, w WorkflowV1, profiles map[driver.ProfileRef]agentprofile.ProfileV1) (string, error) {
	raw, err := frozenBytes(ref, w, profiles)
	if err != nil {
		return "", err
	}
	if s.memory == nil {
		return session.WriteWorkflowSnapshot(s.configDir, raw)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	s.memory.LoadOrStore(digest, string(raw))
	return digest, nil
}

func frozenBytes(ref Ref, w WorkflowV1, profiles map[driver.ProfileRef]agentprofile.ProfileV1) ([]byte, error) {
	graph, err := NewExecutionGraph(w, profiles)
	if err != nil {
		return nil, err
	}
	if got, err := w.Ref(ref.Scope); err != nil || got != ref {
		return nil, ErrConflict
	}
	snapshot := frozenWorkflow{Ref: ref, Workflow: w}
	for _, p := range graph.Profiles {
		snapshot.Profiles = append(snapshot.Profiles, frozenProfile{p.Ref, profiles[p.Ref]})
	}
	slices.SortFunc(snapshot.Profiles, func(a, b frozenProfile) int {
		return cmp.Or(cmp.Compare(a.Ref.Scope, b.Ref.Scope), cmp.Compare(a.Ref.ProfileID, b.Ref.ProfileID),
			cmp.Compare(a.Ref.Revision, b.Ref.Revision))
	})
	raw, err := json.Marshal(snapshot)
	if err != nil || len(raw) > maxFrozenBytes {
		return nil, errFrozenWorkflow
	}
	return raw, nil
}

// Read returns independent copies. Re-encoding also rejects noncanonical
// bytes, duplicate entries and unbound profiles even under their own digest.
func (s *FrozenStore) Read(ref Ref, digest string) (WorkflowV1, map[driver.ProfileRef]agentprofile.ProfileV1, error) {
	if !ref.Valid() || !driver.ValidProfileRevision(digest) {
		return WorkflowV1{}, nil, driver.InvalidSelection
	}
	raw, err := s.read(digest)
	var snapshot frozenWorkflow
	if err != nil || json.Unmarshal(raw, &snapshot) != nil || snapshot.Ref != ref || len(snapshot.Profiles) > len(snapshot.Workflow.Nodes) {
		return WorkflowV1{}, nil, errFrozenWorkflow
	}
	profiles := make(map[driver.ProfileRef]agentprofile.ProfileV1, len(snapshot.Profiles))
	for _, entry := range snapshot.Profiles {
		profiles[entry.Ref] = entry.Profile
	}
	canonical, err := frozenBytes(ref, snapshot.Workflow, profiles)
	if err != nil || !bytes.Equal(raw, canonical) {
		return WorkflowV1{}, nil, errFrozenWorkflow
	}
	return snapshot.Workflow, profiles, nil
}

func (s *FrozenStore) read(digest string) ([]byte, error) {
	if s.memory == nil {
		return session.ReadWorkflowSnapshot(s.configDir, digest, maxFrozenBytes)
	}
	value, ok := s.memory.Load(digest)
	if !ok {
		return nil, errFrozenWorkflow
	}
	raw := []byte(value.(string))
	if len(raw) > maxFrozenBytes || fmt.Sprintf("%x", sha256.Sum256(raw)) != digest {
		return nil, errFrozenWorkflow
	}
	return raw, nil
}
