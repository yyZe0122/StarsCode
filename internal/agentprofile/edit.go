package agentprofile

import (
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
)

const Absent = "absent"

// Receipt identifies the published physical change. A deletion has revision
// Absent and no state, and cannot be mistaken for an execution reference.
type Receipt struct {
	Scope     driver.Scope
	ProfileID string
	Revision  string
	State     State
}

type operation uint8

const (
	save operation = iota
	archive
	remove
)

func (s Store) Save(scope driver.Scope, id, expected string, p ProfileV1) (Receipt, error) {
	if p.ProfileID != id {
		return Receipt{}, ErrInvalid
	}
	return s.mutate(scope, id, expected, save, p)
}

func (s Store) Archive(scope driver.Scope, id, expected string) (Receipt, error) {
	return s.mutate(scope, id, expected, archive, ProfileV1{})
}

func (s Store) Delete(scope driver.Scope, id, expected string) (Receipt, error) {
	return s.mutate(scope, id, expected, remove, ProfileV1{})
}

func (s Store) mutate(scope driver.Scope, id, expected string, op operation, next ProfileV1) (Receipt, error) {
	if !driver.ValidProfileRevision(expected) && !(expected == Absent && op == save) {
		return Receipt{}, driver.InvalidSelection
	}
	// Validate project data before creating a directory or persistent lock.
	if scope == driver.ProjectScope && (op == save && !s.shareable(next) ||
		op != save && templatestore.PrivateName(id, s.checks.Withhold)) {
		return Receipt{}, ErrInvalid
	}
	receipt := Receipt{Scope: scope, ProfileID: id}
	err := s.files.Mutate(scope, id, func(raw []byte, exists bool) (templatestore.Change, error) {
		if exists && expected == Absent || !exists && expected != Absent {
			return templatestore.Change{}, driver.ProfileConflict
		}
		var current ProfileV1
		if exists {
			var err error
			current, err = s.decode(scope, id, raw)
			if err != nil {
				return templatestore.Change{}, err
			}
			ref, err := current.Ref(scope)
			if err != nil {
				return templatestore.Change{}, ErrInvalid
			}
			if ref.Revision != expected {
				return templatestore.Change{}, driver.ProfileConflict
			}
		}

		// Withdrawal affects only this file. It neither resolves a replacement
		// nor depends on the availability of an old binding.
		var data []byte
		var err error
		switch op {
		case remove:
			receipt.Revision = Absent
			return templatestore.Change{Delete: true}, nil
		case archive:
			current.State = Archived
			data, err = current.MarshalJSON()
			if err != nil {
				return templatestore.Change{}, ErrInvalid
			}
			receipt.State = Archived
		case save:
			// The client hashes the complete replacement. Never silently add
			// or drop a declaration when editing an existing physical file.
			if exists && current.WorkflowPreset != next.WorkflowPreset {
				return templatestore.Change{}, ErrInvalid
			}
			// A full replacement can remove fields absent from the request.
			if s.NoModelCandidates && (current.UsesModelCandidates() || next.UsesModelCandidates()) {
				return templatestore.Change{}, ErrModelCandidates
			}
			data, err = s.encodeSave(scope, next)
			if err != nil {
				return templatestore.Change{}, err
			}
			receipt.State = next.State
		}
		receipt.Revision = profileRef(scope, id, data).Revision
		return templatestore.Change{Data: data}, nil
	})
	if err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}

func (s Store) encodeSave(scope driver.Scope, p ProfileV1) ([]byte, error) {
	p, data, err := p.canonical()
	if err != nil {
		return nil, ErrInvalid
	}
	if err := s.validate(scope, p); err != nil {
		return nil, err
	}
	if scope == driver.ProjectScope && p.State == Active {
		l, err := s.hostLayers(p.ProfileID)
		if err != nil {
			return nil, err
		}
		l.Project = &p
		if _, _, err := l.Resolve(p.ProfileID, nil); err != nil {
			return nil, err
		}
	}
	if p.Binding.Slot == "" {
		if s.checks.CheckInstance == nil {
			return nil, driver.BindingMismatch
		}
		// A saved instance has one driver, even when several candidates
		// select different models or efforts on it.
		checked := make(map[string]string)
		for _, b := range p.Bindings() {
			instance, _, _ := driver.SplitModelRef(b.Model)
			if b.Driver == driver.NativeID && b.Effort != "" {
				if s.checks.CheckNativeEffort == nil {
					return nil, driver.BindingMismatch
				}
				if err := s.checks.CheckNativeEffort(instance); err != nil {
					return nil, err
				}
			}
			if id, ok := checked[instance]; ok {
				if id != b.Driver {
					return nil, driver.BindingMismatch
				}
				continue
			}
			if err := s.checks.CheckInstance(b.Driver, instance); err != nil {
				return nil, err
			}
			checked[instance] = b.Driver
		}
	}
	return data, nil
}
