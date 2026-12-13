package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// Validate only the committed prefix. An uncommitted tail is neither
// authority for deletion nor a reason to repair the original file.
func (m treeDeleteManifest) checkLog(ctx context.Context, dir string) (string, error) {
	file, err := openRead(filepath.Join(dir, logName))
	if err != nil {
		return "", err
	}
	defer file.Close()
	if _, err := scanTreePrefix(ctx, file, m.TreeID, m.Head, 0, nil); err != nil {
		return "", err
	}
	first, err := readTreeLine(newTreeLineReader(file, 0, m.Head.End))
	if err != nil {
		return "", err
	}
	return treeInputDigest(first), nil
}

func inspectDeleteTree(ctx context.Context, dir string) (map[string]bool, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	files := make(map[string]bool)
	var inputs []string
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dir, name)
		switch name {
		case treeCommitName, logName, ioLockName:
			ok, err := isSingleLinkRegularFile(path)
			if err != nil || !ok {
				return nil, nil, errors.Join(errDeleteManifest, err)
			}
		case "inputs":
			inputs, err = inspectDeleteCopies(ctx, path, treeInputSHA256.MatchString)
			if err != nil {
				return nil, nil, err
			}
		default:
			return nil, nil, errDeleteManifest
		}
		files[name] = true
	}
	return files, inputs, nil
}

func (l *TreeLog) inspectDeleteMedia(ctx context.Context, workspaceID, treeID string) (string, []string, error) {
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

// Without a staged log there is no authority to touch any outside object.
// Retire a leftover receipt only if the verified copies are already gone.
func (l *TreeLog) checkDeleteRemainder(ctx context.Context, m treeDeleteManifest) error {
	if m.Media != nil {
		_, media, err := l.inspectDeleteMedia(ctx, m.WorkspaceID, m.TreeID)
		if err != nil || media != nil {
			return errors.Join(errDeleteManifest, err)
		}
	}
	if len(m.Native) == 0 {
		return ioContextErr(ctx)
	}
	root := filepath.Join(filepath.Dir(l.dir), "native-sessions")
	if exists, err := nativeDirExists(root); err != nil || !exists {
		return err
	}
	for _, target := range m.Native {
		if err := ioContextErr(ctx); err != nil {
			return err
		}
		if exists, err := nativeDirExists(filepath.Join(root, sessionKey(target.Ref.ID))); err != nil || exists {
			return errors.Join(errDeleteManifest, err)
		}
	}
	return nil
}

func (l *TreeLog) cleanupDeleteFiles(ctx context.Context, pending string, m treeDeleteManifest, check NativeWorkspaceCheck) error {
	entries, err := os.ReadDir(pending)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return l.checkDeleteRemainder(ctx, m)
	}
	allowed := map[string]bool{m.stagedName: true}
	for _, target := range m.Native {
		allowed["native-"+sessionKey(target.Ref.ID)] = true
	}
	for _, entry := range entries {
		if !allowed[entry.Name()] {
			return errDeleteManifest
		}
	}
	dir := filepath.Join(pending, m.stagedName)
	if err := checkTreeInputDir(dir, false); err != nil {
		return err
	}
	files, inputs, err := inspectDeleteTree(ctx, dir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		if err := l.checkDeleteRemainder(ctx, m); err != nil {
			return err
		}
		return os.Remove(dir)
	}
	if !files[logName] || !verifiedDeleteCopies(inputs, m.Inputs) {
		return errDeleteManifest
	}
	if files[treeCommitName] {
		head, err := readTreeHead(dir, m.TreeID)
		if err != nil || head != m.Head {
			return errors.Join(errDeleteManifest, err)
		}
	}
	first, err := m.checkLog(ctx, dir)
	if err != nil || first != m.FirstSHA256 {
		return errors.Join(errDeleteManifest, err)
	}
	mediaDir, media, err := l.inspectDeleteMedia(ctx, m.WorkspaceID, m.TreeID)
	if err != nil {
		return err
	}
	if !verifiedDeleteCopies(media, m.Media) {
		return errDeleteManifest
	}
	if err := l.cleanupNativeDelete(ctx, m.TreeID, pending, m.Native, check); err != nil {
		return err
	}
	if m.Media != nil && mediaDir != "" {
		if err := removeDeleteCopies(ctx, mediaDir, media); err != nil {
			return err
		}
		if err := l.syncDirectory(filepath.Dir(mediaDir)); err != nil {
			return err
		}
	}
	if err := removeDeleteCopies(ctx, filepath.Join(dir, "inputs"), inputs); err != nil {
		return err
	}
	for _, name := range []string{ioLockName, treeCommitName} {
		if files[name] {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	// Keep the creation proof until all other removals are durable.
	if err := l.syncDirectory(dir); err != nil {
		return err
	}
	if err := ioContextErr(ctx); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, logName)); err != nil {
		return err
	}
	if err := os.Remove(dir); err != nil {
		return err
	}
	return l.syncDirectory(pending)
}
