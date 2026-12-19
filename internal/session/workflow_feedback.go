package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const MaxWorkflowFeedbackBytes = 8 << 10

// The answer's physical sequence is unique within the tree. Keep the body
// in the private inputs directory so the normal delete manifest owns it.
func workflowFeedbackName(treeID string, reviewSeq int64) string {
	return treeInputDigest(fmt.Appendf(nil, "workflow.feedback/%s/%d", treeID, reviewSeq))
}

func validWorkflowFeedback(text string) bool {
	return len(text) <= MaxWorkflowFeedbackBytes && utf8.ValidString(text) && strings.TrimSpace(text) != ""
}

// StageWorkflowFeedback runs under Core's tree lock before the answer append.
// Discard only when the append is known to be uncommitted. A confirmed or
// uncertain answer must retain its copy for replay.
func (l *SQLiteStore) StageWorkflowFeedback(ctx context.Context, treeID string, reviewSeq int64, text string) (discard func() error, err error) {
	if !treeIDPattern.MatchString(treeID) || reviewSeq <= 0 || !validWorkflowFeedback(text) {
		return nil, ErrInvalidTreeInput
	}
	if err := ioContextErr(ctx); err != nil {
		return nil, err
	}
	name := workflowFeedbackName(treeID, reviewSeq)
	tree, err := l.GetTree(ctx, treeID)
	if err != nil || tree.HeadSeq+1 != reviewSeq {
		return nil, errTreeArtifact
	}
	if !l.Persistent() {
		objects := l.copies(treeID)
		if _, exists := objects.LoadOrStore(name, text); exists {
			return nil, errTreeArtifact
		}
		return func() error { objects.Delete(name); return nil }, nil
	}
	if err := l.ensureCopies(treeID); err != nil {
		return nil, errTreeArtifact
	}
	treeDir := filepath.Join(l.dir, treeID)
	dir, err := l.treeInputDir(treeDir, true)
	if err != nil {
		return nil, errTreeArtifact
	}
	path := filepath.Join(dir, name)
	data := treeInputDigest([]byte(name+text)) + text
	if err := publishTreeInputFile(path, []byte(data)); err != nil {
		return nil, errTreeArtifact
	}
	discard = func() error {
		if err := os.Remove(path); err != nil {
			return err
		}
		return l.syncDirectory(dir)
	}
	if l.syncDirectory(dir) != nil || l.syncDirectory(treeDir) != nil {
		return discard, errTreeArtifact
	}
	return discard, nil
}

// A denial without feedback has no private copy. Any present copy must be
// intact and bound to this exact review, even if another review has equal text.
func (l *SQLiteStore) ReadWorkflowFeedback(ctx context.Context, treeID string, reviewSeq int64) (string, error) {
	if !treeIDPattern.MatchString(treeID) || reviewSeq <= 0 {
		return "", ErrInvalidTreeInput
	}
	if err := ioContextErr(ctx); err != nil {
		return "", err
	}
	name := workflowFeedbackName(treeID, reviewSeq)
	if !l.Persistent() {
		text, _ := l.readObject(treeID, name)
		return text, nil
	}
	dir, err := l.treeInputDir(filepath.Join(l.dir, treeID), false)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errTreeArtifact
	}
	f, err := openTreeInputFile(filepath.Join(dir, name), false)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", errTreeArtifact
	}
	const digestSize = 64
	data, err := io.ReadAll(io.LimitReader(f, digestSize+MaxWorkflowFeedbackBytes+1))
	if closeErr := f.Close(); err != nil || closeErr != nil || len(data) <= digestSize {
		return "", errTreeArtifact
	}
	text := string(data[digestSize:])
	if !validWorkflowFeedback(text) || string(data[:digestSize]) != treeInputDigest([]byte(name+text)) {
		return "", errTreeArtifact
	}
	return text, nil
}
