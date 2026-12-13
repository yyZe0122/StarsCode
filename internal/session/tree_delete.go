package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"unicode/utf8"
)

// The config directory is the host's canonical root. Neither workspace paths
// nor paths read from a manifest select any object to remove.
func (l *TreeLog) deleteDir(workspaceID, treeID string, headSeq int64) (string, error) {
	if !l.Persistent() || workspaceID == "" || !utf8.ValidString(workspaceID) || !treeIDPattern.MatchString(treeID) || headSeq < 1 {
		return "", ErrInvalidTreeInput
	}
	v2 := filepath.Dir(l.dir)
	platform := filepath.Dir(v2)
	for _, path := range []string{filepath.Dir(platform), platform, v2, l.dir} {
		if err := checkTreeInputDir(path, false); err != nil {
			return "", err
		}
	}
	return filepath.Join(l.dir, ".delete-"+treeID), nil
}

// StageTreeDelete requires Core's idle tree lock, verified workspace identity
// and exclusive committed Native bindings. Invalidate the tree and subscription
// state whenever moved is true, even on error, before calling FinishTreeDelete.
func (l *TreeLog) StageTreeDelete(ctx context.Context, workspaceID, treeID string, headSeq int64, refs []NativeDeleteRef, check NativeWorkspaceCheck) (moved bool, err error) {
	if err := ioContextErr(ctx); err != nil {
		return false, err
	}
	pending, err := l.deleteDir(workspaceID, treeID, headSeq)
	if err != nil {
		return false, err
	}
	dir := filepath.Join(l.dir, treeID)
	if err := checkTreeScanFiles(dir, treeID); err != nil {
		return false, err
	}
	lock, err := l.lockTreeIO(ctx, dir, treeID, true)
	if err != nil {
		return false, err
	}
	defer func() {
		if lock != nil {
			err = errors.Join(err, unlockFile(lock))
		}
	}()
	head, err := readTreeHead(dir, treeID)
	if err != nil {
		return false, err
	}
	if head.Seq != headSeq {
		return false, treeSeqConflict(treeID, headSeq, head.Seq)
	}
	m := treeDeleteManifest{TreeID: treeID, WorkspaceID: workspaceID, Head: head}
	m.FirstSHA256, err = m.checkLog(ctx, dir)
	if err != nil {
		return false, err
	}
	_, m.Inputs, err = inspectDeleteTree(ctx, dir)
	if err != nil {
		return false, err
	}
	_, m.Media, err = l.inspectDeleteMedia(ctx, workspaceID, treeID)
	if err != nil {
		return false, err
	}
	m.Native, err = l.preflightNativeDelete(ctx, refs, check)
	if err != nil {
		return false, err
	}
	if err := l.prepareTreeDelete(pending, &m); err != nil {
		return false, err
	}
	defer func() {
		if !moved {
			err = errors.Join(err, discardDeletePreparation(pending))
		}
	}()
	// Windows cannot move a directory with open children. The host still
	// holds the tree lock. Unix keeps the exclusive io.lock across rename.
	if runtime.GOOS == "windows" {
		err = unlockFile(lock)
		lock = nil
		if err != nil {
			return false, err
		}
	}
	if err := ioContextErr(ctx); err != nil {
		return false, err
	}
	if err := renameDirExclusive(dir, filepath.Join(pending, m.stagedName)); err != nil {
		return false, err
	}
	l.fileIndexes.Delete(treeID)
	return true, errors.Join(l.syncDirectory(pending), l.syncDirectory(l.dir), ioContextErr(ctx))
}

// FinishTreeDelete also resumes after a restart under the same Core tree lock.
// false, nil means no pending deletion for this workspace and tree. A different
// head returns ErrTreeSeqConflict. Once matched, any error leaves a retryable
// deletion and must be reported as incomplete.
func (l *TreeLog) FinishTreeDelete(ctx context.Context, workspaceID, treeID string, headSeq int64, check NativeWorkspaceCheck) (bool, error) {
	if err := ioContextErr(ctx); err != nil {
		return false, err
	}
	pending, err := l.deleteDir(workspaceID, treeID, headSeq)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := os.Lstat(filepath.Join(l.dir, treeID)); !errors.Is(err, os.ErrNotExist) {
		return false, err // A preparation beside a live tree never authorizes cleanup.
	}
	m, err := readDeleteManifest(pending, treeID)
	if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(pending); errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, errDeleteManifest
	}
	if err != nil {
		return false, err
	}
	if m.WorkspaceID != workspaceID {
		return false, nil
	}
	if m.Head.Seq != headSeq {
		return false, treeSeqConflict(treeID, headSeq, m.Head.Seq)
	}
	if err := checkTreeInputDir(pending, true); err == nil {
		// Confirm the move before removing anything, including on a retry
		// after either parent sync failed.
		if err := errors.Join(l.syncDirectory(pending), l.syncDirectory(l.dir)); err != nil {
			return true, err
		}
		if err := l.cleanupDeleteFiles(ctx, pending, m, check); err != nil {
			return true, err
		}
		if err := os.Remove(pending); err != nil {
			return true, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return true, err
	} else if err := l.checkDeleteRemainder(ctx, m); err != nil {
		return true, err
	}
	// All business data and the empty staging directory must be durably
	// gone before unlinking the private receipt. A surviving receipt alone
	// can be retired again without touching any business data.
	if err := l.syncDirectory(l.dir); err != nil {
		return true, err
	}
	if err := ioContextErr(ctx); err != nil {
		return true, err
	}
	return true, os.Remove(pending + ".json")
}

// DeleteMemoryTree is the removeTree callback for Store.DeleteMemoryNative.
// Never take the Store lock here or check cancellation after detaching the tree.
func (l *TreeLog) DeleteMemoryTree(ctx context.Context, treeID string, headSeq int64) error {
	if l.Persistent() || !treeIDPattern.MatchString(treeID) || headSeq < 1 {
		return ErrInvalidTreeInput
	}
	value, ok := l.memory.Load(treeID)
	if !ok {
		return os.ErrNotExist
	}
	tree := value.(*memoryTree)
	if err := lockMemoryTree(ctx, tree, l.lockTimeout); err != nil {
		return err
	}
	defer func() { <-tree.sem }()
	if tree.head.Seq != headSeq {
		return treeSeqConflict(treeID, headSeq, tree.head.Seq)
	}
	if !l.memory.CompareAndDelete(treeID, tree) {
		return os.ErrNotExist
	}
	return nil
}
