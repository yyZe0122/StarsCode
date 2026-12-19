package session

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"unicode/utf8"
)

const MaxTreeInputBytes = 1 << 20

var (
	treeInputSHA256   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errTreeInputRead  = fmt.Errorf("%w: missing, unsafe or damaged tree input", ErrTreeCorrupt)
	errTreeInputWrite = errors.New("cannot publish private tree input")
)

// TreeInputRef binds exact UTF-8 bytes to one event. AdmissionSeq is the
// sequence carrying this reference, including for private settlement text.
type TreeInputRef struct {
	TreeID       string `json:"tree_id"`
	RunID        string `json:"run_id"`
	TaskID       string `json:"task_id"`
	AdmissionSeq int64  `json:"admission_seq"`
	Bytes        int    `json:"bytes"`
	SHA256       string `json:"sha256"`
}

func (r TreeInputRef) Valid() bool {
	return treeIDPattern.MatchString(r.TreeID) && treeIDPattern.MatchString(r.RunID) &&
		treeIDPattern.MatchString(r.TaskID) && r.AdmissionSeq > 0 &&
		r.Bytes > 0 && r.Bytes <= MaxTreeInputBytes && treeInputSHA256.MatchString(r.SHA256)
}

// TreeInput keeps the body private. Only Ref belongs in the event payload.
type TreeInput struct {
	ref  TreeInputRef
	text string
}

func NewTreeInput(treeID, runID, taskID string, admissionSeq int64, text string) (TreeInput, error) {
	if text == "" || len(text) > MaxTreeInputBytes || !utf8.ValidString(text) {
		return TreeInput{}, fmt.Errorf("%w: expected 1 to %d bytes of UTF-8", ErrInvalidTreeInput, MaxTreeInputBytes)
	}
	ref := TreeInputRef{
		TreeID: treeID, RunID: runID, TaskID: taskID, AdmissionSeq: admissionSeq,
		Bytes: len(text), SHA256: treeInputDigest([]byte(text)),
	}
	if !ref.Valid() {
		return TreeInput{}, fmt.Errorf("%w: invalid admission binding", ErrInvalidTreeInput)
	}
	return TreeInput{ref: ref, text: text}, nil
}

func (in TreeInput) Ref() TreeInputRef { return in.ref }

func treeInputDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (r TreeInputRef) matches(data []byte) bool {
	return len(data) == r.Bytes && utf8.Valid(data) && treeInputDigest(data) == r.SHA256
}

// An uncommitted attempt may leave a complete file at the same sequence.
func (r TreeInputRef) fileName() string {
	return treeInputDigest(fmt.Appendf(nil, "%s/%s/%s/%d/%s", r.TreeID, r.RunID, r.TaskID, r.AdmissionSeq, r.SHA256))
}

// The caller owns the staged tree or holds the published tree's exclusive lock.
func (l *SQLiteStore) writeTreeInput(treeDir string, in TreeInput) error {
	data := []byte(in.text)
	if !in.ref.Valid() || !in.ref.matches(data) {
		return ErrInvalidTreeInput
	}
	dir, err := l.treeInputDir(treeDir, true)
	if err != nil {
		return errTreeInputWrite
	}
	path := filepath.Join(dir, in.ref.fileName())
	text, err := readTreeInputFile(path, in.ref)
	fresh := errors.Is(err, os.ErrNotExist)
	if fresh {
		if err := publishTreeInputFile(path, data); err != nil {
			return errTreeInputWrite
		}
	} else if err != nil || text != in.text {
		return errTreeInputRead
	}
	// Also sync on reuse after an interrupted publication.
	if l.syncDirectory(dir) != nil || l.syncDirectory(treeDir) != nil {
		if fresh {
			_ = os.Remove(path)
		}
		return errTreeInputWrite
	}
	return nil
}

func publishTreeInputFile(path string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(path), ".input-"+rand.Text())
	file, err := openTreeInputFile(tmp, true)
	if err != nil {
		return err
	}
	if err = writeTreeFile(file, data); err == nil {
		err = publishTreeInput(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// The caller supplies the reference from a verified, committed admission.
func (l *SQLiteStore) readTreeInput(treeDir string, ref TreeInputRef) (string, error) {
	if !ref.Valid() {
		return "", ErrInvalidTreeInput
	}
	dir, err := l.treeInputDir(treeDir, false)
	if err != nil {
		return "", errTreeInputRead
	}
	text, err := readTreeInputFile(filepath.Join(dir, ref.fileName()), ref)
	if err != nil {
		return "", errTreeInputRead
	}
	return text, nil
}

func readTreeInputFile(path string, ref TreeInputRef) (string, error) {
	file, err := openTreeInputFile(path, false)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(ref.Bytes)+1))
	if closeErr := file.Close(); err != nil || closeErr != nil || !ref.matches(data) {
		return "", errTreeInputRead
	}
	return string(data), nil
}

func (l *SQLiteStore) treeInputDir(treeDir string, create bool) (string, error) {
	if !l.Persistent() || filepath.Clean(treeDir) != treeDir || filepath.Dir(treeDir) != l.dir {
		return "", ErrInvalidTreeInput
	}
	// Check each component from the canonical config root before descending.
	v2 := filepath.Dir(l.dir)
	platform := filepath.Dir(v2)
	for _, path := range []string{filepath.Dir(platform), platform, v2, l.dir, treeDir} {
		if err := checkTreeInputDir(path, false); err != nil {
			return "", err
		}
	}
	dir := filepath.Join(treeDir, "inputs")
	err := checkTreeInputDir(dir, true)
	if create && errors.Is(err, os.ErrNotExist) {
		if err := mkdirTreeInputs(dir); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		err = checkTreeInputDir(dir, true)
	}
	return dir, err
}

func writeTreeFile(file *os.File, data []byte) error {
	return errors.Join(writeSync(file, data, 0, file.Sync), file.Close())
}
