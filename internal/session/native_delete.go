package session

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// NativeWorkspaceCheck verifies both directories against the committed
// identity using Core's workspace resolver and SameFile.
type NativeWorkspaceCheck func(created, expected, workspaceID string) bool

var errNativeDelete = fmt.Errorf("%w: cannot verify Native session ownership", ErrTreeCorrupt)

// Only existing, verified objects belong in the caller's deletion manifest.
// Bind retries to the exact creation line, including its creation time.
type nativeDeleteTarget struct {
	Ref          NativeDeleteRef
	CreateSHA256 string
}

func (ref NativeDeleteRef) valid() bool {
	return treeIDPattern.MatchString(ref.ID) && ref.Kind != "" && filepath.IsAbs(ref.Workspace) &&
		(ref.ParentID == "" && !ref.AllowMissing || treeIDPattern.MatchString(ref.ParentID) && ref.ParentID != ref.ID) &&
		(ref.WorkspaceID != "" || ref.AllowMissing)
}

func (ref NativeDeleteRef) matches(h *sessionHeader, check NativeWorkspaceCheck) bool {
	return h.ID == ref.ID && h.ParentID == ref.ParentID && h.Kind == ref.Kind &&
		ref.WorkspaceID != "" && filepath.IsAbs(h.Workspace) && check != nil && check(h.Workspace, ref.Workspace, ref.WorkspaceID)
}

// Follow only the fixed storage components below the canonical config root.
func (l *SQLiteStore) nativeDeleteRoot() (string, error) {
	if !l.Persistent() {
		return "", ErrInvalidTreeInput
	}
	v2 := filepath.Dir(l.dir)
	platform := filepath.Dir(v2)
	for _, path := range []string{filepath.Dir(platform), platform, v2} {
		if err := checkTreeInputDir(path, false); err != nil {
			return "", err
		}
	}
	return filepath.Join(v2, "native-sessions"), nil
}

func nativeDirExists(dir string) (bool, error) {
	err := checkTreeInputDir(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// The caller owns the idle tree. Never acquire a Store lease here: Acquire
// repairs torn tails, and lockIO in writer mode can create a missing lock.
func (l *SQLiteStore) preflightNativeDelete(ctx context.Context, refs []NativeDeleteRef, check NativeWorkspaceCheck) ([]nativeDeleteTarget, error) {
	if len(refs) == 0 {
		return nil, ioContextErr(ctx)
	}
	root, err := l.nativeDeleteRoot()
	if err != nil {
		return nil, err
	}
	if _, err := nativeDirExists(root); err != nil {
		return nil, err
	}
	var targets []nativeDeleteTarget
	for _, ref := range refs {
		if err := ioContextErr(ctx); err != nil {
			return nil, err
		}
		if !ref.valid() {
			return nil, errNativeDelete
		}
		dir := filepath.Join(root, sessionKey(ref.ID))
		exists, err := nativeDirExists(dir)
		if err != nil {
			return nil, err
		}
		if !exists {
			if ref.AllowMissing {
				continue
			}
			return nil, errNativeDelete
		}
		err = ref.withNativeCreation(dir, false, check, func(sum string) error {
			targets = append(targets, nativeDeleteTarget{Ref: ref, CreateSHA256: sum})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if err := ioContextErr(ctx); err != nil {
		return nil, err
	}
	return targets, nil
}

// Check the entire flat directory before opening even the first lock. Once
// staged, an interruption can leave fewer files; remove the log last so every
// nonempty directory still has its authoritative creation record.
func (ref NativeDeleteRef) withNativeCreation(dir string, staged bool, check NativeWorkspaceCheck, verified func(string) error) (err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if staged && len(entries) == 0 {
		return nil
	}
	found := make(map[string]bool)
	for _, entry := range entries {
		name := entry.Name()
		switch name {
		case lockName, ioLockName, logName, metaName:
		default:
			return errNativeDelete
		}
		ok, err := isSingleLinkRegularFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if !ok {
			return errNativeDelete
		}
		found[name] = true
	}
	if !found[logName] || !staged && (!found[lockName] || !found[ioLockName]) {
		return errNativeDelete
	}
	for _, name := range []string{lockName, ioLockName} {
		if !found[name] {
			continue
		}
		file, lockErr := lockFile(filepath.Join(dir, name))
		if lockErr != nil {
			return lockErr
		}
		defer func() { err = errors.Join(err, unlockFile(file)) }()
	}
	log, err := openRead(filepath.Join(dir, logName))
	if err != nil {
		return err
	}
	// Model and workspace can come from separate, bounded tree records.
	line, readErr := bufio.NewReader(io.LimitReader(log, 2*treeMaxLineBytes)).ReadBytes('\n')
	if err := errors.Join(readErr, log.Close()); err != nil {
		return err
	}
	event, _, err := decodeEvent(line)
	if err != nil || event.Create == nil || event.Create.Title != "" {
		return errNativeDelete
	}
	// Create always emits a complete header. Reject missing or ambiguous
	// fields that ordinary JSON decoding would coerce to a matching value.
	encoded, _, err := encodeEvent(event)
	if err != nil || !bytes.Equal(encoded, line) || !ref.matches(event.Create, check) {
		return errNativeDelete
	}
	return verified(fmt.Sprintf("%x", sha256.Sum256(line)))
}

func (ref NativeDeleteRef) stageNativeDelete(src, dst string, check NativeWorkspaceCheck, confirm func(string) error) error {
	if runtime.GOOS == "windows" {
		// Windows refuses to move a directory with open files. The host
		// still owns the tree lease. Check the moved object again below.
		if err := ref.withNativeCreation(src, false, check, confirm); err != nil {
			return err
		}
		return renameDirExclusive(src, dst)
	}
	return ref.withNativeCreation(src, false, check, func(sum string) error {
		if err := confirm(sum); err != nil {
			return err
		}
		return renameDirExclusive(src, dst)
	})
}

// The caller confirms the manifest and removes the live tree first. pending
// is its private staging directory under trees, named .<prefix>-<treeID>.
func (l *SQLiteStore) cleanupNativeDelete(ctx context.Context, treeID, pending string, targets []nativeDeleteTarget, check NativeWorkspaceCheck) error {
	if len(targets) == 0 {
		return ioContextErr(ctx)
	}
	name := filepath.Base(pending)
	if !treeIDPattern.MatchString(treeID) || filepath.Clean(pending) != pending || filepath.Dir(pending) != l.dir ||
		!strings.HasPrefix(name, ".") || !strings.HasSuffix(name, "-"+treeID) {
		return ErrInvalidTreeInput
	}
	root, err := l.nativeDeleteRoot()
	if err != nil {
		return err
	}
	for _, dir := range []string{root, l.dir} {
		if err := checkTreeInputDir(dir, false); err != nil {
			return err
		}
	}
	if err := checkTreeInputDir(pending, true); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(l.dir, treeID)); !errors.Is(err, os.ErrNotExist) {
		return errNativeDelete
	}
	for _, target := range targets {
		if !target.Ref.valid() || target.Ref.WorkspaceID == "" || !treeInputSHA256.MatchString(target.CreateSHA256) {
			return errNativeDelete
		}
	}
	for _, target := range targets {
		if err := ioContextErr(ctx); err != nil {
			return err
		}
		key := sessionKey(target.Ref.ID)
		src, dst := filepath.Join(root, key), filepath.Join(pending, "native-"+key)
		live, err := nativeDirExists(src)
		if err != nil {
			return err
		}
		staged, err := nativeDirExists(dst)
		if err != nil {
			return err
		}
		if live && staged {
			return errNativeDelete
		}
		if !live && !staged {
			continue
		}
		confirm := func(sum string) error {
			if sum != target.CreateSHA256 {
				return errNativeDelete
			}
			return ioContextErr(ctx)
		}
		if live {
			if err := target.Ref.stageNativeDelete(src, dst, check, confirm); err != nil {
				return err
			}
		}
		if err := errors.Join(l.syncDirectory(pending), l.syncDirectory(root)); err != nil {
			return err
		}
		if err := target.Ref.withNativeCreation(dst, true, check, confirm); err != nil {
			return err
		}
		for _, name := range []string{metaName, ioLockName, lockName} {
			if err := os.Remove(filepath.Join(dst, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		// Persist the removal of every other entry before dropping the proof.
		if err := l.syncDirectory(dst); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(dst, logName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Remove(dst); err != nil {
			return err
		}
	}
	return l.syncDirectory(pending)
}

// DeleteMemoryNative runs removeTree only after verifying the whole batch
// under the Store lock. The callback must not reenter the Store. After that
// boundary there are no more fallible operations or cancellation points.
func (s *Store) DeleteMemoryNative(ctx context.Context, refs []NativeDeleteRef, check NativeWorkspaceCheck, removeTree func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.memory == nil || removeTree == nil {
		return ErrInvalidTreeInput
	}
	if err := s.ready(ctx); err != nil {
		return err
	}
	for _, ref := range refs {
		if !ref.valid() {
			return errNativeDelete
		}
		if _, busy := s.turns[ref.ID]; busy {
			return ErrBusy
		}
		m, ok := s.memory[ref.ID]
		if !ok && ref.AllowMissing {
			continue
		}
		// Before the first message Title still reflects Create. A normal
		// user message can set it later without changing the binding.
		if !ok || len(m.records) == 0 && m.item.Title != "" || !ref.matches(newCreateEvent(m.item).Create, check) {
			return errNativeDelete
		}
	}
	if err := s.ready(ctx); err != nil {
		return err
	}
	if err := removeTree(); err != nil {
		return err
	}
	for _, ref := range refs {
		delete(s.memory, ref.ID)
	}
	return nil
}
