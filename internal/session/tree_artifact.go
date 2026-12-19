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

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// TreeArtifactRef identifies a private version, independently of the tree's
// admission inputs. Only Core can authorize a read from a pinned input.
type TreeArtifactRef struct {
	TreeID       string
	NodeID       string
	AttemptNo    int
	PortID       string
	ControlInput bool // Host-only input has no user port.
	SHA256       string
	Bytes        int
}

var errTreeArtifact = fmt.Errorf("%w: missing, unsafe or damaged tree artifact", ErrTreeCorrupt)

func (r TreeArtifactRef) valid() bool {
	return treeIDPattern.MatchString(r.TreeID) && driver.ValidProfileID(r.NodeID) &&
		r.AttemptNo > 0 && (r.ControlInput && r.PortID == "" || !r.ControlInput && driver.ValidProfileID(r.PortID)) &&
		treeInputSHA256.MatchString(r.SHA256) &&
		r.Bytes >= 0 && r.Bytes <= MaxTreeInputBytes
}

func (r TreeArtifactRef) matches(text string) bool {
	return len(text) == r.Bytes && utf8.ValidString(text) && treeInputDigest([]byte(text)) == r.SHA256
}

// Escape separators and the private namespace marker in user segments only.
// Existing literal IDs and the host's control.input keep their exact digest.
var artifactSegment = strings.NewReplacer("%", "%25", "/", "%2F", ".", "%2E")

func (r TreeArtifactRef) fileName() string {
	port := artifactSegment.Replace(r.PortID)
	if r.ControlInput {
		port = "control.input"
	}
	return treeInputDigest(fmt.Appendf(nil, "artifact/%s/%s/%d/%s/%s", r.TreeID, artifactSegment.Replace(r.NodeID), r.AttemptNo, port, r.SHA256))
}

// WriteTreeArtifact stages immutable bytes only. A later confirmed event
// publishes the complete list of versions, never an individual file.
func (l *SQLiteStore) WriteTreeArtifact(ctx context.Context, ref TreeArtifactRef, text string) error {
	if !ref.valid() || !ref.matches(text) {
		return ErrInvalidTreeInput
	}
	if err := ioContextErr(ctx); err != nil {
		return err
	}
	if _, err := l.GetTree(ctx, ref.TreeID); err != nil {
		return errTreeArtifact
	}
	if !l.Persistent() {
		l.copies(ref.TreeID).Store(ref.fileName(), text)
		return nil
	}
	if err := l.ensureCopies(ref.TreeID); err != nil {
		return errTreeArtifact
	}
	treeDir := filepath.Join(l.dir, ref.TreeID)
	dir, err := l.treeInputDir(treeDir, true)
	if err != nil {
		return errTreeArtifact
	}
	path := filepath.Join(dir, ref.fileName())
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if publishTreeInputFile(path, []byte(text)) != nil {
			return errTreeArtifact
		}
	}
	// Never replace a damaged copy, even on retry after a failed event.
	if got, err := readArtifactFile(path, ref); err != nil || got != text ||
		l.syncDirectory(dir) != nil || l.syncDirectory(treeDir) != nil {
		return errTreeArtifact
	}
	return ioContextErr(ctx)
}

func readArtifactFile(path string, ref TreeArtifactRef) (string, error) {
	file, err := openTreeInputFile(path, false)
	if err != nil {
		return "", errTreeArtifact
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(ref.Bytes)+1))
	text := string(data)
	if closeErr := file.Close(); err != nil || closeErr != nil || !ref.matches(text) {
		return "", errTreeArtifact
	}
	return text, nil
}

func (l *SQLiteStore) ReadTreeArtifact(ctx context.Context, ref TreeArtifactRef) (string, error) {
	if !ref.valid() {
		return "", ErrInvalidTreeInput
	}
	if err := ioContextErr(ctx); err != nil {
		return "", err
	}
	if !l.Persistent() {
		text, err := l.readObject(ref.TreeID, ref.fileName())
		if err != nil || !ref.matches(text) {
			return "", errTreeArtifact
		}
		return text, nil
	}
	dir, err := l.treeInputDir(filepath.Join(l.dir, ref.TreeID), false)
	if err != nil {
		return "", errTreeArtifact
	}
	return readArtifactFile(filepath.Join(dir, ref.fileName()), ref)
}
