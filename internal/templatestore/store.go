// Package templatestore owns the physical files for agent profiles and workflows.
package templatestore

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	maxBytes = 128 << 10
	suffix   = ".json"
)

var (
	ErrReadOnly = errors.New("template store is read-only")
	ErrUnsafe   = errors.New("unsafe template location")
	ErrStorage  = errors.New("template storage failed")
	ErrTooLarge = errors.New("template exceeds 128 KiB")
)

type Store struct {
	config, workspace, key string
	writable               bool
	kind                   string
}

// New takes the host's canonical roots and the SHA-256 of the verified
// workspace identity. Omit both workspace arguments for global files only.
// It does not open or create any files.
func New(config, workspace, workspaceKey string, writable bool) (Store, error) {
	return newStore("profile", config, workspace, workspaceKey, writable)
}

// NewWorkflows shares the same root checks and publication protocol. Only
// these constructors choose the directory, filename and lock namespace.
func NewWorkflows(config, workspace, workspaceKey string, writable bool) (Store, error) {
	return newStore("workflow", config, workspace, workspaceKey, writable)
}

func newStore(kind, config, workspace, workspaceKey string, writable bool) (Store, error) {
	if !filepath.IsAbs(config) || filepath.Clean(config) != config {
		return Store{}, driver.InvalidSelection
	}
	if (workspace != "" || workspaceKey != "") && (!filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace ||
		!driver.ValidProfileRevision(workspaceKey)) {
		return Store{}, driver.InvalidSelection
	}
	return Store{config: config, workspace: workspace, key: workspaceKey, writable: writable, kind: kind}, nil
}

// List returns only canonical IDs in one physical layer, sorted by ID.
func (s Store) List(scope driver.Scope) ([]string, error) {
	dir, err := s.directory(scope, false)
	if err != nil || dir == "" {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, ErrStorage
	}
	var ids []string
	for _, entry := range entries {
		id, hasPrefix := strings.CutPrefix(entry.Name(), s.kind+"-")
		id, hasSuffix := strings.CutSuffix(id, suffix)
		if !hasPrefix || !hasSuffix || !driver.ValidProfileID(id) {
			continue
		}
		file, err := openRegular(filepath.Join(dir, entry.Name()), false)
		if err != nil {
			return nil, err
		}
		if file != nil {
			file.Close()
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// Read distinguishes an absent file from an empty or unreadable one.
func (s Store) Read(scope driver.Scope, id string) (raw []byte, exists bool, err error) {
	if !driver.ValidProfileID(id) {
		return nil, false, driver.InvalidSelection
	}
	dir, err := s.directory(scope, false)
	if err != nil || dir == "" {
		return nil, false, err
	}
	file, err := openRegular(filepath.Join(dir, s.kind+"-"+id+suffix), false)
	if err != nil || file == nil {
		return nil, false, err
	}
	defer file.Close()
	raw, err = io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, false, ErrStorage
	}
	if len(raw) > maxBytes {
		return nil, false, ErrTooLarge
	}
	return raw, true, nil
}

// Change specifies either a complete replacement or an explicit deletion.
type Change struct {
	Data   []byte
	Delete bool
}

// Mutate runs edit once under the target lock. The caller decodes the current
// file, checks its canonical revision and validates the new declaration there.
func (s Store) Mutate(scope driver.Scope, id string, edit func(raw []byte, exists bool) (Change, error)) error {
	if !s.writable {
		return ErrReadOnly
	}
	if !driver.ValidProfileID(id) {
		return driver.InvalidSelection
	}
	dir, err := s.directory(scope, true)
	if err != nil {
		return err
	}
	// The stable sibling stays in place across replacements, deletions and
	// process exits. Different configuration roots share a project's lock.
	lock, err := openRegular(filepath.Join(dir, "."+s.kind+"-"+id+".lock"), true)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := tryLock(lock); err != nil {
		return err
	}
	defer unlock(lock)

	before, exists, err := s.Read(scope, id)
	if err != nil {
		return err
	}
	change, err := edit(bytes.Clone(before), exists)
	if errors.Is(err, driver.ProfileConflict) {
		return driver.ProfileConflict
	}
	if err != nil {
		return rejected{err}
	}
	var tmp string
	if change.Delete {
		if change.Data != nil {
			return driver.InvalidSelection
		}
		if !exists {
			return driver.ProfileConflict
		}
	} else {
		if len(change.Data) == 0 {
			return driver.InvalidSelection
		}
		if len(change.Data) > maxBytes {
			return ErrTooLarge
		}
		current, err := s.directory(scope, false)
		if err == ErrStorage {
			return err
		}
		if err != nil || current != dir {
			return driver.ProfileConflict
		}
		tmp, err = s.stage(dir, change.Data)
		if err != nil {
			return err
		}
		defer os.Remove(tmp)
	}

	// Editors outside the lock protocol can change the file during validation
	// or staging. Compare the original bytes, including any formatting.
	current, found, err := s.Read(scope, id)
	if err == ErrTooLarge || err == ErrUnsafe {
		return driver.ProfileConflict
	}
	if err != nil {
		return err
	}
	if exists != found || !bytes.Equal(before, current) {
		return driver.ProfileConflict
	}
	path := filepath.Join(dir, s.kind+"-"+id+suffix)
	switch {
	case change.Delete:
		err = os.Remove(path)
	case exists:
		err = os.Rename(tmp, path)
	default:
		err = renameExclusive(tmp, path)
	}
	if errors.Is(err, os.ErrExist) || errors.Is(err, os.ErrNotExist) {
		return driver.ProfileConflict
	}
	if err != nil {
		return ErrStorage
	}
	return nil
}

// Preserve typed validation failures for errors.Is/As without rendering
// diagnostics supplied by a decoder or an external file reader.
type rejected struct{ cause error }

func (rejected) Error() string   { return "template change rejected" }
func (r rejected) Unwrap() error { return r.cause }
