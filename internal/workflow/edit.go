package workflow

import (
	"crypto/sha256"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/templatestore"
)

const Absent = "absent"

type Receipt struct {
	Scope      driver.Scope
	WorkflowID string
	Revision   string
	State      State
}

type operation uint8

const (
	save operation = iota
	archive
	remove
)

func (s Store) Save(scope driver.Scope, id, expected string, w WorkflowV1) (Receipt, error) {
	if w.WorkflowID != id {
		return Receipt{}, ErrInvalid
	}
	return s.mutate(scope, id, expected, save, w)
}

func (s Store) Archive(scope driver.Scope, id, expected string) (Receipt, error) {
	return s.mutate(scope, id, expected, archive, WorkflowV1{})
}

func (s Store) Delete(scope driver.Scope, id, expected string) (Receipt, error) {
	return s.mutate(scope, id, expected, remove, WorkflowV1{})
}

func (s Store) mutate(scope driver.Scope, id, expected string, op operation, next WorkflowV1) (Receipt, error) {
	if !driver.ValidProfileRevision(expected) && !(op == save && expected == Absent) {
		return Receipt{}, driver.InvalidSelection
	}
	// Validate project data before creating a directory or persistent lock.
	if scope == driver.ProjectScope && (op == save && !s.shareable(next) ||
		op != save && s.PrivateName(id)) {
		return Receipt{}, ErrInvalid
	}
	receipt := Receipt{Scope: scope, WorkflowID: id}
	err := s.files.Mutate(scope, id, func(raw []byte, exists bool) (templatestore.Change, error) {
		if exists && expected == Absent || !exists && expected != Absent {
			return templatestore.Change{}, ErrConflict
		}
		if exists {
			current, err := s.decode(scope, id, raw)
			if err != nil {
				return templatestore.Change{}, err
			}
			ref, err := current.Ref(scope)
			if err != nil {
				return templatestore.Change{}, err
			}
			if ref.Revision != expected {
				return templatestore.Change{}, ErrConflict
			}
			// Withdrawal needs only the physical version. Stale dependencies
			// and changed host constraints must not prevent it.
			switch op {
			case save:
				if current.WorkflowPreset != next.WorkflowPreset {
					return templatestore.Change{}, ErrInvalid
				}
			case remove:
				receipt.Revision = Absent
				return templatestore.Change{Delete: true}, nil
			case archive:
				next = current
				next.State = Archived
			}
		}
		w, data, err := next.canonical()
		if err != nil {
			return templatestore.Change{}, err
		}
		if op == save {
			if err := s.validateSave(scope, w); err != nil {
				return templatestore.Change{}, err
			}
		}
		receipt.State = w.State
		receipt.Revision = fmt.Sprintf("%x", sha256.Sum256(data))
		return templatestore.Change{Data: data}, nil
	})
	if err != nil {
		return Receipt{}, storageError(err)
	}
	return receipt, nil
}

func (s Store) validateSave(scope driver.Scope, w WorkflowV1) error {
	var host layers
	if scope == driver.ProjectScope && w.State == Active {
		var err error
		host, err = s.load(w.WorkflowID, driver.WorkspaceScope)
		if err != nil {
			return err
		}
	}
	if err := host.validate(scope, w); err != nil {
		return err
	}
	return s.validateProfiles(scope, w)
}
