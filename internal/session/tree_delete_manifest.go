package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

var errDeleteManifest = fmt.Errorf("%w: invalid tree deletion manifest or contents", ErrTreeCorrupt)

// Stored as a private sibling of the staging directory, so even failure to
// remove or sync that directory leaves the original proof intact. File lists
// are sorted basenames only. A nil list means the directory did not exist.
type treeDeleteManifest struct {
	TreeID      string
	WorkspaceID string
	Head        treeHead
	FirstSHA256 string
	Inputs      []string
	Media       []string
	Native      []nativeDeleteTarget

	// Derived from the exact bytes, never decoded as a path. The rename
	// binds this authorization to the tree even if a different valid
	// envelope is later substituted for the receipt.
	stagedName string
}

func (m *treeDeleteManifest) seal() ([]byte, error) {
	if m.WorkspaceID == "" || m.Head.Seq < 1 || m.Head.End < 1 || !treeInputSHA256.MatchString(m.FirstSHA256) {
		return nil, errDeleteManifest
	}
	for i, name := range m.Inputs {
		if !treeInputSHA256.MatchString(name) || i > 0 && name <= m.Inputs[i-1] {
			return nil, errDeleteManifest
		}
	}
	for i, name := range m.Media {
		if !treeIDPattern.MatchString(name) || i > 0 && name <= m.Media[i-1] {
			return nil, errDeleteManifest
		}
	}
	seen := make(map[string]bool)
	for _, target := range m.Native {
		ref := target.Ref
		if seen[ref.ID] || !ref.valid() || ref.WorkspaceID == "" || ref.ParentID == "" && ref.WorkspaceID != m.WorkspaceID ||
			!treeInputSHA256.MatchString(target.CreateSHA256) {
			return nil, errDeleteManifest
		}
		seen[ref.ID] = true
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	data := encodeTreeEnvelope("delete", raw)
	m.stagedName = "tree-" + treeInputDigest(data)
	return data, nil
}

func readDeleteManifest(pending, treeID string) (treeDeleteManifest, error) {
	file, err := openTreeInputFile(pending+".json", false)
	if err != nil {
		return treeDeleteManifest{}, err
	}
	data, err := io.ReadAll(file)
	if err := errors.Join(err, file.Close()); err != nil {
		return treeDeleteManifest{}, err
	}
	var m treeDeleteManifest
	raw, err := decodeTreeEnvelope(data, "delete")
	if err != nil || json.Unmarshal(raw, &m) != nil || m.TreeID != treeID {
		return treeDeleteManifest{}, errDeleteManifest
	}
	// Require the exact writer format, including every nested field once.
	encoded, err := m.seal()
	if err != nil || !bytes.Equal(data, encoded) {
		return treeDeleteManifest{}, errDeleteManifest
	}
	return m, nil
}

// Called only with the live tree locked. Never discard a nonempty staging
// directory or reuse the authorization of a previous, interrupted preparation.
func discardDeletePreparation(pending string) error {
	if err := checkTreeInputDir(pending, true); err == nil {
		if err := os.Remove(pending); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Remove(pending + ".json")
}

func (l *TreeLog) prepareTreeDelete(pending string, m *treeDeleteManifest) error {
	data, err := m.seal()
	if err != nil {
		return err
	}
	old, err := readDeleteManifest(pending, m.TreeID)
	if err == nil {
		// A crash before rename left the original generation live. It may
		// have advanced since, so use only the fresh preflight above.
		if old.WorkspaceID != m.WorkspaceID || old.FirstSHA256 != m.FirstSHA256 {
			return errDeleteManifest
		}
		if err := discardDeletePreparation(pending); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := publishTreeInputFile(pending+".json", data); err != nil {
		return err
	}
	if err := mkdirTreeInputs(pending); err != nil {
		return errors.Join(err, os.Remove(pending+".json"))
	}
	if err := checkTreeInputDir(pending, true); err != nil {
		return errors.Join(err, discardDeletePreparation(pending))
	}
	if err := errors.Join(l.syncDirectory(pending), l.syncDirectory(l.dir)); err != nil {
		return errors.Join(err, discardDeletePreparation(pending))
	}
	return nil
}
