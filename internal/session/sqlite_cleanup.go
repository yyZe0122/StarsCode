package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

type PendingDelete struct {
	TreeID      string
	WorkspaceID string
	HeadSeq     int64
}

type treeCleanup struct {
	PendingDelete
	Native        []nativeDeleteTarget
	Inputs, Media []string
}

var errDeleteManifest = errors.New("invalid tree cleanup or private files")

func (s *SQLiteStore) inspectInputs(ctx context.Context, id string) ([]string, error) {
	if !treeIDPattern.MatchString(id) {
		return nil, ErrInvalidTreeInput
	}
	v2 := filepath.Dir(s.dir)
	for _, dir := range []string{filepath.Dir(filepath.Dir(v2)), filepath.Dir(v2), v2, s.dir, filepath.Join(s.dir, id)} {
		if err := checkTreeInputDir(dir, false); errors.Is(err, os.ErrNotExist) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(filepath.Join(s.dir, id))
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	if len(entries) != 1 || entries[0].Name() != "inputs" {
		return nil, errDeleteManifest
	}
	return inspectDeleteCopies(ctx, filepath.Join(s.dir, id, "inputs"), treeInputSHA256.MatchString)
}

// Capture exactly the files authorized under the Core tree lock. A failed
// preflight leaves the visible tree and all external objects untouched.
func (s *SQLiteStore) PrepareCleanup(ctx context.Context, target PendingDelete, refs []NativeDeleteRef, check NativeWorkspaceCheck) ([]byte, error) {
	m := treeCleanup{PendingDelete: target}
	if s.Persistent() {
		var err error
		if m.Inputs, err = s.inspectInputs(ctx, target.TreeID); err != nil {
			return nil, err
		}
		if _, m.Media, err = s.inspectDeleteMedia(ctx, target.WorkspaceID, target.TreeID); err != nil {
			return nil, err
		}
		if m.Native, err = s.preflightNativeDelete(ctx, refs, check); err != nil {
			return nil, err
		}
	}
	return json.Marshal(m)
}

// Called only after a successful FULL checkpoint of the deletion marker.
// The SQLite row remains authoritative through all interrupted cleanups.
func (s *SQLiteStore) CleanupCopies(ctx context.Context, row TreeRow, verifiedCleanup []byte, check NativeWorkspaceCheck) error {
	var m treeCleanup
	if row.DeletingAt == "" || json.Unmarshal(row.Cleanup, &m) != nil || m.TreeID != row.TreeID || m.WorkspaceID != row.WorkspaceID || m.HeadSeq != row.HeadSeq {
		return errDeleteManifest
	}
	if !s.Persistent() {
		s.objects.Delete(m.TreeID)
		return nil
	}
	inputs, err := s.inspectInputs(ctx, row.TreeID)
	if err != nil || !verifiedDeleteCopies(inputs, m.Inputs) {
		return errors.Join(errDeleteManifest, err)
	}
	mediaDir, media, err := s.inspectDeleteMedia(ctx, row.WorkspaceID, row.TreeID)
	if err != nil || !verifiedDeleteCopies(media, m.Media) {
		return errors.Join(errDeleteManifest, err)
	}
	// The caller holds the same tree lock from ownership verification through
	// marking and purge. A retry has no verified copy and checks each owner anew.
	if verifiedCleanup != nil {
		if !bytes.Equal(verifiedCleanup, row.Cleanup) {
			return errDeleteManifest
		}
	} else {
		for _, n := range m.Native {
			owner, err := s.NativeOwner(ctx, n.Ref.ID)
			if err != nil || owner != row.TreeID {
				return errors.Join(errNativeDelete, err)
			}
		}
	}
	if media != nil {
		if err := removeDeleteCopies(ctx, mediaDir, media); err != nil {
			return err
		}
		if err := s.syncDirectory(filepath.Dir(mediaDir)); err != nil {
			return err
		}
	}
	dir := filepath.Join(s.dir, row.TreeID)
	if err := removeDeleteCopies(ctx, filepath.Join(dir, "inputs"), inputs); err != nil {
		return err
	}
	if err := os.Remove(dir); err == nil {
		if err := s.syncDirectory(s.dir); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(m.Native) > 0 {
		if err := privateDir(s.dir); err != nil {
			return err
		}
		pending := filepath.Join(s.dir, ".native-"+row.TreeID)
		if err := privateDir(pending); err != nil {
			return err
		}
		if err := s.cleanupNativeDelete(ctx, row.TreeID, pending, m.Native, check); err != nil {
			return err
		}
		if err := os.Remove(pending); err != nil {
			return err
		}
		return s.syncDirectory(s.dir)
	}
	return nil
}

func (l *SQLiteStore) inspectDeleteMedia(ctx context.Context, workspaceID, treeID string) (string, []string, error) {
	dir := filepath.Dir(l.dir)
	for _, name := range []string{"media", treeInputDigest([]byte(workspaceID)), treeID} {
		dir = filepath.Join(dir, name)
		err := checkTreeInputDir(dir, true)
		if errors.Is(err, os.ErrNotExist) {
			if name == treeID {
				return dir, nil, nil // A retry may still need to sync this parent.
			}
			return "", nil, nil
		}
		if err != nil {
			return "", nil, err
		}
	}
	names, err := inspectDeleteCopies(ctx, dir, treeIDPattern.MatchString)
	return dir, names, err
}

func inspectDeleteCopies(ctx context.Context, dir string, valid func(string) bool) ([]string, error) {
	if err := checkTreeInputDir(dir, true); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if err := ioContextErr(ctx); err != nil {
			return nil, err
		}
		if !valid(entry.Name()) {
			return nil, errDeleteManifest
		}
		file, err := openTreeInputFile(filepath.Join(dir, entry.Name()), false)
		if err != nil {
			return nil, err
		}
		if err := file.Close(); err != nil {
			return nil, err
		}
		names = append(names, entry.Name())
	}
	return names, nil
}

// Removal iterates only the current verified directory listing. A retry may
// see fewer entries but can never acquire authority over new ones.
func verifiedDeleteCopies(current, original []string) bool {
	if original == nil {
		return current == nil
	}
	for _, name := range current {
		if _, ok := slices.BinarySearch(original, name); !ok {
			return false
		}
	}
	return true
}

func removeDeleteCopies(ctx context.Context, dir string, names []string) error {
	for _, name := range names {
		if err := ioContextErr(ctx); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	if names != nil {
		return os.Remove(dir)
	}
	return nil
}
