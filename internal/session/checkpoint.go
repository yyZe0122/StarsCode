package session

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	CheckpointVersion   = 1
	CheckpointRetention = 100

	CheckpointGit = "git"
	// CheckpointNative covers Native Write/Edit only. Shell and external
	// drivers can change the same files without passing through the hook.
	CheckpointNative      = "native_fallback"
	CheckpointUnavailable = "unavailable"
	CheckpointCapturing   = "capturing"
	CheckpointReady       = "ready"

	maxCheckpointMeta = 8 << 20
	maxCheckpointFile = 8 << 20 // Native file tool input/output limit
)

var (
	ErrCheckpointUnavailable = errors.New("checkpoint missing, incomplete or damaged")
	checkpointOID            = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// A node attempt belongs to the retention slot of its actual run. Its
// identity is independent of the display name, route and parent workspace.
type CheckpointKey struct {
	TreeID    string `json:"tree_id"`
	RunID     string `json:"run_id"`
	StartSeq  int64  `json:"start_seq"`
	NodeID    string `json:"node_id,omitempty"`
	AttemptNo int    `json:"attempt_no,omitempty"`
}

func (k CheckpointKey) Valid() bool {
	return treeIDPattern.MatchString(k.TreeID) && treeIDPattern.MatchString(k.RunID) && k.StartSeq > 0 &&
		(k.NodeID == "" && k.AttemptNo == 0 || driver.ValidProfileID(k.NodeID) && k.AttemptNo > 0)
}

func (k CheckpointKey) name() string {
	if k.NodeID == "" {
		return strconv.FormatInt(k.StartSeq, 10)
	}
	return fmt.Sprintf("node-%s-%d", treeInputDigest([]byte(k.NodeID)), k.AttemptNo)
}

// An empty before digest denotes absence, never an empty file.
type CheckpointFile struct {
	BeforeSHA256 string `json:"before_sha256"`
	AfterSHA256  string `json:"after_sha256"`
	Mixed        bool   `json:"mixed,omitempty"`
}

// CheckpointMeta is also the versioned JSON representation for a run.
// BeforeStamps and Stamps bind changed files to their on-disk identities.
// An explicit empty before stamp proves absence. A missing entry proves
// nothing (e.g. a previously ignored file) and cannot authorize a rewind.
type CheckpointMeta struct {
	Version int `json:"version"`
	CheckpointKey
	Kind           string                    `json:"kind"`
	Status         string                    `json:"status"`
	Workspace      string                    `json:"workspace"`
	WorkspaceID    string                    `json:"workspace_id"`
	RepositoryID   string                    `json:"repository_id,omitempty"`
	BeforeOID      string                    `json:"before_oid,omitempty"`
	AfterOID       string                    `json:"after_oid,omitempty"`
	Files          map[string]CheckpointFile `json:"files,omitempty"`
	BeforeStamps   map[string]string         `json:"before_stamps,omitempty"`
	Stamps         map[string]string         `json:"stamps,omitempty"`
	RestoredStamps map[string]string         `json:"restored_stamps,omitempty"`
	SHA256         string                    `json:"sha256,omitempty"`
}

func (m CheckpointMeta) valid() bool {
	if m.Version != CheckpointVersion || !m.CheckpointKey.Valid() || !filepath.IsAbs(m.Workspace) ||
		filepath.Clean(m.Workspace) != m.Workspace || !utf8.ValidString(m.Workspace) || m.WorkspaceID == "" {
		return false
	}
	if m.Status != CheckpointReady && (len(m.Files) != 0 || len(m.Stamps) != 0 || len(m.BeforeStamps) != 0) {
		return false
	}
	for path, stamp := range m.BeforeStamps {
		if !checkpointPath(path) || stamp != "" && !treeInputSHA256.MatchString(stamp) {
			return false
		}
	}
	for path, stamp := range m.RestoredStamps {
		if m.BeforeStamps[path] == "" || !treeInputSHA256.MatchString(stamp) {
			return false
		}
	}
	for path, stamp := range m.Stamps {
		if !checkpointPath(path) || !treeInputSHA256.MatchString(stamp) {
			return false
		}
	}
	if m.Kind == CheckpointGit {
		return len(m.Files) == 0 && m.RepositoryID != "" && checkpointOID.MatchString(m.BeforeOID) &&
			((m.Status == CheckpointCapturing || m.Status == CheckpointUnavailable) && m.AfterOID == "" ||
				m.Status == CheckpointReady && checkpointOID.MatchString(m.AfterOID) && len(m.BeforeOID) == len(m.AfterOID))
	}
	if m.RepositoryID != "" || m.BeforeOID != "" || m.AfterOID != "" {
		return false
	}
	if m.Kind == CheckpointUnavailable {
		return m.Status == CheckpointUnavailable
	}
	if m.Kind != CheckpointNative || m.Status != CheckpointReady && m.Status != CheckpointCapturing && m.Status != CheckpointUnavailable ||
		len(m.Files) != len(m.Stamps) || len(m.Files) != len(m.BeforeStamps) {
		return false
	}
	for path, f := range m.Files {
		before, ok := m.BeforeStamps[path]
		if !ok || (before == "") != (f.BeforeSHA256 == "") || m.Stamps[path] == "" || !treeInputSHA256.MatchString(f.AfterSHA256) ||
			f.BeforeSHA256 != "" && !treeInputSHA256.MatchString(f.BeforeSHA256) {
			return false
		}
	}
	return true
}

func checkpointPath(path string) bool {
	return fs.ValidPath(path) && path != "." && filepath.IsLocal(path) && !strings.ContainsAny(path, "\\:\x00")
}

// EncodeCheckpoint fixes both the allowlist and the checksum representation.
// Decoding round-trips the canonical bytes to reject unknown and duplicate keys.
func EncodeCheckpoint(m CheckpointMeta) ([]byte, error) {
	if !m.valid() {
		return nil, ErrInvalidTreeInput
	}
	m.SHA256 = ""
	body, err := json.Marshal(m)
	if err != nil || len(body) > maxCheckpointMeta-128 {
		return nil, ErrInvalidTreeInput
	}
	m.SHA256 = treeInputDigest(body)
	return json.Marshal(m)
}

func DecodeCheckpoint(data []byte) (CheckpointMeta, error) {
	var m CheckpointMeta
	if len(data) <= maxCheckpointMeta && json.Unmarshal(data, &m) == nil {
		if encoded, err := EncodeCheckpoint(m); err == nil && bytes.Equal(data, encoded) {
			return m, nil
		}
	}
	return CheckpointMeta{}, ErrCheckpointUnavailable
}

// The zero store is disabled. Only session derives on-disk checkpoint names.
type CheckpointStore struct {
	config string
	db     *SQLiteStore
}

// Root slots live in runs. Workflow node attempts have independent keys
// and keep their existing private snapshots beside the run images.
func (db *SQLiteStore) Checkpoints(config string) CheckpointStore {
	return CheckpointStore{config: config, db: db}
}

func (s CheckpointStore) dir(tree string, create bool, name string) (string, error) {
	if !treeIDPattern.MatchString(tree) || !filepath.IsAbs(s.config) || filepath.Clean(s.config) != s.config ||
		checkTreeInputDir(s.config, false) != nil {
		return "", ErrCheckpointUnavailable
	}
	dir := s.config
	for i, part := range []string{"platform", "v2", "checkpoints", tree, name} {
		if part == "" {
			break
		}
		dir = filepath.Join(dir, part)
		err := checkTreeInputDir(dir, i >= 2)
		if create && errors.Is(err, os.ErrNotExist) {
			if err = mkdirTreeInputs(dir); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			err = checkTreeInputDir(dir, i >= 2)
		}
		if err != nil {
			return "", err
		}
	}
	return dir, nil
}

func readCheckpointFile(path string, limit int64) ([]byte, error) {
	f, err := openTreeInputFile(path, false)
	if err != nil {
		return nil, ErrCheckpointUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if closeErr := f.Close(); err != nil || closeErr != nil || int64(len(data)) > limit {
		return nil, ErrCheckpointUnavailable
	}
	return data, nil
}

func replaceCheckpointFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp := filepath.Join(dir, ".checkpoint-"+rand.Text())
	f, err := openTreeInputFile(tmp, true)
	if err != nil {
		return err
	}
	if err = writeTreeFile(f, data); err == nil {
		err = replacePrivateFile(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(dir)
}

// Create reserves the slot exclusively, before Core publishes any ref.
func (s CheckpointStore) Create(m CheckpointMeta) error {
	data, err := EncodeCheckpoint(m)
	if err != nil || m.Status == CheckpointReady {
		return ErrInvalidTreeInput
	}
	if s.db == nil {
		return ErrCheckpointUnavailable
	}
	if m.NodeID == "" {
		result, err := s.db.db.Exec("UPDATE runs SET checkpoint_meta=? WHERE tree_id=? AND run_id=? AND start_seq=? AND checkpoint_meta IS NULL AND EXISTS(SELECT 1 FROM trees WHERE tree_id=? AND workspace_id=? AND deleting_at IS NULL)", data, m.TreeID, m.RunID, m.StartSeq, m.TreeID, m.WorkspaceID)
		return sqliteChanged(result, err, ErrCheckpointUnavailable)
	}
	dir, err := s.dir(m.TreeID, true, "")
	if err != nil {
		return err
	}
	// Publish directory and metadata together. A concurrent attempt listing
	// this tree must never see an empty slot or another writer's temp files.
	staged := filepath.Join(filepath.Dir(dir), ".checkpoint-"+rand.Text())
	if err := mkdirTreeInputs(staged); err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	if err := publishSnapshot(filepath.Join(staged, "meta.json"), data); err != nil {
		return err
	}
	if err := syncDir(staged); err != nil {
		return err
	}
	if err := renameDirExclusive(staged, filepath.Join(dir, m.name())); err != nil {
		return err
	}
	for range 5 {
		if err := syncDir(dir); err != nil {
			return err
		}
		dir = filepath.Dir(dir)
	}
	return nil
}

// Finish is called by the unique run owner after its file writers stop.
func (s CheckpointStore) Finish(m CheckpointMeta) error {
	data, err := EncodeCheckpoint(m)
	if err != nil || m.Status != CheckpointReady && m.Status != CheckpointUnavailable || len(m.RestoredStamps) != 0 {
		return ErrInvalidTreeInput
	}
	old, err := s.Load(m.CheckpointKey)
	if err != nil || old.Status != CheckpointCapturing || old.Kind != m.Kind || old.Workspace != m.Workspace ||
		old.WorkspaceID != m.WorkspaceID || old.RepositoryID != m.RepositoryID || old.BeforeOID != m.BeforeOID {
		return ErrCheckpointUnavailable
	}
	if m.NodeID == "" {
		return s.db.SetRunCheckpoint(context.Background(), m.CheckpointKey, &m)
	}
	dir, err := s.dir(m.TreeID, false, m.name())
	if err != nil {
		return err
	}
	return replaceCheckpointFile(filepath.Join(dir, "meta.json"), data)
}

// RecordRestoration binds staged replacements to their original before
// images under Core's tree lock. This never changes either snapshot. Only
// the corresponding committed rewind event authorizes using the binding.
func (s CheckpointStore) RecordRestoration(k CheckpointKey, stamps map[string]string) error {
	m, err := s.Load(k)
	if err != nil || m.Status != CheckpointReady || k.NodeID != "" {
		return ErrCheckpointUnavailable
	}
	m.RestoredStamps = stamps
	return s.db.SetRunCheckpoint(context.Background(), k, &m)
}

func (s CheckpointStore) load(tree, name string) (CheckpointMeta, error) {
	dir, err := s.dir(tree, false, name)
	if err != nil {
		return CheckpointMeta{}, ErrCheckpointUnavailable
	}
	data, err := readCheckpointFile(filepath.Join(dir, "meta.json"), maxCheckpointMeta)
	if err != nil {
		return CheckpointMeta{}, err
	}
	m, err := DecodeCheckpoint(data)
	if err != nil || m.TreeID != tree || m.name() != name {
		return CheckpointMeta{}, ErrCheckpointUnavailable
	}
	return m, nil
}

func (s CheckpointStore) Load(k CheckpointKey) (CheckpointMeta, error) {
	if !k.Valid() {
		return CheckpointMeta{}, ErrInvalidTreeInput
	}
	if s.db == nil {
		return CheckpointMeta{}, ErrCheckpointUnavailable
	}
	if k.NodeID == "" {
		row, err := scanRun(s.db.db.QueryRow("SELECT "+runColumns+" FROM runs r JOIN trees t ON t.tree_id=r.tree_id WHERE r.tree_id=? AND r.run_id=? AND r.start_seq=?", k.TreeID, k.RunID, k.StartSeq))
		if err != nil || row.CheckpointMeta == nil {
			return CheckpointMeta{}, ErrCheckpointUnavailable
		}
		return *row.CheckpointMeta, nil
	}
	m, err := s.load(k.TreeID, k.name())
	if err != nil || m.CheckpointKey != k {
		return CheckpointMeta{}, ErrCheckpointUnavailable
	}
	return m, nil
}

// List returns all slots in numeric run order, including incomplete attempts.
func (s CheckpointStore) List(tree string) ([]CheckpointMeta, error) {
	if s.db == nil {
		return nil, nil
	}
	runs, err := sqlitePage(context.Background(), s.db.db, scanRun, "SELECT "+runColumns+" FROM runs r JOIN trees t ON t.tree_id=r.tree_id WHERE r.tree_id=? AND r.checkpoint_meta IS NOT NULL ORDER BY r.start_seq", tree)
	if err != nil {
		return nil, err
	}
	out := make([]CheckpointMeta, 0, len(runs))
	for _, r := range runs {
		out = append(out, *r.CheckpointMeta)
	}
	dir, err := s.dir(tree, false, "")
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "node-") {
			if !e.IsDir() || !slices.ContainsFunc(out, func(m CheckpointMeta) bool { return m.name() == e.Name() }) {
				return nil, ErrCheckpointUnavailable
			}
			continue
		}
		m, err := s.load(tree, e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	slices.SortStableFunc(out, func(a, b CheckpointMeta) int {
		return cmp.Compare(a.StartSeq, b.StartSeq)
	})
	return out, nil
}

func (s CheckpointStore) Remove(k CheckpointKey) error {
	if _, err := s.Load(k); err != nil {
		return err
	}
	dir, err := s.dir(k.TreeID, false, k.name())
	if k.NodeID == "" && errors.Is(err, os.ErrNotExist) {
		return s.db.SetRunCheckpoint(context.Background(), k, nil)
	}
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if k.NodeID != "" && e.Name() == "meta.json" {
			continue
		}
		if !e.Type().IsRegular() || !treeInputSHA256.MatchString(e.Name()) && !strings.HasPrefix(e.Name(), ".checkpoint-") {
			return ErrCheckpointUnavailable
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	if k.NodeID == "" {
		if err := os.Remove(dir); err != nil {
			return err
		}
		return s.db.SetRunCheckpoint(context.Background(), k, nil)
	}
	if err := os.Remove(filepath.Join(dir, "meta.json")); err != nil {
		return err
	}
	return os.Remove(dir)
}

// The caller has removed all slots and their Git refs under the tree lease.
func (s CheckpointStore) RemoveEmptyTree(tree string) error {
	dir, err := s.dir(tree, false, "")
	if err == nil {
		err = os.Remove(dir)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Paths are data, not filenames. Repeated successful edits replace only the
// after image, with no unbounded history of intermediate file contents.
func (s CheckpointStore) image(k CheckpointKey, path string, after bool) (string, error) {
	if !k.Valid() || !checkpointPath(path) {
		return "", ErrInvalidTreeInput
	}
	dir, err := s.dir(k.TreeID, false, k.name())
	if err != nil {
		return "", ErrCheckpointUnavailable
	}
	return filepath.Join(dir, treeInputDigest(fmt.Appendf(nil, "%t/%s", after, path))), nil
}

func (s CheckpointStore) WriteImage(k CheckpointKey, path string, after bool, data []byte) (string, error) {
	m, err := s.Load(k)
	if err != nil || m.Kind != CheckpointNative || m.Status != CheckpointCapturing {
		return "", ErrCheckpointUnavailable
	}
	if k.NodeID == "" {
		if _, err := s.dir(k.TreeID, true, k.name()); err != nil {
			return "", err
		}
	}
	file, err := s.image(k, path, after)
	if err != nil || len(data) > maxCheckpointFile {
		return "", ErrCheckpointUnavailable
	}
	if err := replaceCheckpointFile(file, data); err != nil {
		return "", err
	}
	return treeInputDigest(data), nil
}

func (s CheckpointStore) ReadImage(k CheckpointKey, path string, after bool, digest string) ([]byte, error) {
	file, err := s.image(k, path, after)
	if err != nil {
		return nil, err
	}
	data, err := readCheckpointFile(file, maxCheckpointFile)
	if err != nil || treeInputDigest(data) != digest {
		return nil, ErrCheckpointUnavailable
	}
	return data, nil
}
