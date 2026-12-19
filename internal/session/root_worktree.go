package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	RootWorktreeActive  = "active"
	RootWorktreeCleaned = "cleaned"
	maxRootWorktreeMeta = 64 << 10
)

var (
	ErrRootWorktreeUnavailable = errors.New("root worktree registry unavailable or damaged")
	rootWorktreeSlug           = regexp.MustCompile(`^[\p{L}\p{Nd}]+(-[\p{L}\p{Nd}]+)*$`)
)

// RootWorktree is a creation receipt. Only Status can change. Directory and
// DirectoryID remain the historical workspace binding even after removal.
type RootWorktree struct {
	ID              string    `json:"id"`
	ProjectRoot     string    `json:"project_root"`
	ProjectID       string    `json:"project_id"`
	ProjectKey      string    `json:"project_key"`
	CommonDir       string    `json:"common_dir"`
	CommonID        string    `json:"common_id"`
	RegistrationDir string    `json:"registration_dir"`
	RegistrationID  string    `json:"registration_id"`
	Directory       string    `json:"directory"`
	DirectoryID     string    `json:"directory_id"`
	Slug            string    `json:"slug"`
	Branch          string    `json:"branch"`
	BaseRef         string    `json:"base_ref"`
	BaseOID         string    `json:"base_oid"`
	CreatedAt       time.Time `json:"created_at"`
	Status          string    `json:"status"`
}

// Only the creation ID, never a user-supplied name or ref, selects a directory.
func (m RootWorktree) DirectoryName() string { return "root-" + m.ID }

type rootWorktreeFile struct {
	Version int `json:"version"`
	RootWorktree
	SHA256 string `json:"sha256,omitempty"`
}

func encodeRootWorktree(m RootWorktree) ([]byte, error) {
	for _, path := range []string{m.ProjectRoot, m.CommonDir, m.RegistrationDir, m.Directory} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || !utf8.ValidString(path) || strings.ContainsAny(path, "\x00\r\n") {
			return nil, ErrRootWorktreeUnavailable
		}
	}
	branch := "starscode/" + m.Slug
	base, local := strings.CutPrefix(m.BaseRef, "refs/heads/")
	if !treeIDPattern.MatchString(m.ID) || m.ProjectID == "" || m.ProjectKey != treeInputDigest([]byte(m.ProjectID)) ||
		m.CommonID == "" || m.RegistrationID == "" || m.DirectoryID == "" ||
		m.CommonDir != filepath.Join(m.ProjectRoot, ".git") ||
		m.RegistrationDir != filepath.Join(m.CommonDir, "worktrees", m.DirectoryName()) ||
		filepath.Base(m.Directory) != m.DirectoryName() || !rootWorktreeSlug.MatchString(m.Slug) ||
		m.Branch != branch && (!strings.HasPrefix(m.Branch, branch+"-") || !rootWorktreeSlug.MatchString(strings.TrimPrefix(m.Branch, "starscode/"))) ||
		!local || base == "" || strings.ContainsAny(base, "\x00\r\n") ||
		!checkpointOID.MatchString(m.BaseOID) || m.CreatedAt.IsZero() || m.CreatedAt.Location() != time.UTC ||
		m.Status != RootWorktreeActive && m.Status != RootWorktreeCleaned {
		return nil, ErrRootWorktreeUnavailable
	}
	f := rootWorktreeFile{Version: 1, RootWorktree: m}
	body, err := json.Marshal(f)
	if err != nil || len(body) > maxRootWorktreeMeta-128 {
		return nil, ErrRootWorktreeUnavailable
	}
	f.SHA256 = treeInputDigest(body)
	return json.Marshal(f)
}

// A disabled store never probes the configuration directory.
type RootWorktreeStore struct{ config string }

func NewRootWorktreeStore(config string, ephemeral bool) RootWorktreeStore {
	if ephemeral {
		return RootWorktreeStore{}
	}
	return RootWorktreeStore{config}
}

func (s RootWorktreeStore) dir(create bool) (string, error) {
	if !filepath.IsAbs(s.config) || filepath.Clean(s.config) != s.config || checkTreeInputDir(s.config, false) != nil {
		return "", ErrRootWorktreeUnavailable
	}
	dir := s.config
	for _, part := range []string{"platform", "v2", "root-worktrees"} {
		dir = filepath.Join(dir, part)
		private := part == "root-worktrees"
		err := checkTreeInputDir(dir, private)
		if create && errors.Is(err, os.ErrNotExist) {
			if err = mkdirTreeInputs(dir); err != nil && !errors.Is(err, os.ErrExist) {
				return "", err
			}
			err = checkTreeInputDir(dir, private)
		}
		if err != nil {
			return "", err
		}
	}
	return dir, nil
}

func (s RootWorktreeStore) Load(id string) (RootWorktree, error) {
	if !treeIDPattern.MatchString(id) {
		return RootWorktree{}, ErrRootWorktreeUnavailable
	}
	dir, err := s.dir(false)
	if err != nil {
		return RootWorktree{}, err
	}
	return loadRootWorktree(dir, id)
}

func loadRootWorktree(dir, id string) (RootWorktree, error) {
	f, err := openTreeInputFile(filepath.Join(dir, id+".json"), false)
	if err != nil {
		return RootWorktree{}, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRootWorktreeMeta+1))
	var record rootWorktreeFile
	if closeErr := f.Close(); err != nil || closeErr != nil || len(data) > maxRootWorktreeMeta ||
		json.Unmarshal(data, &record) != nil || record.ID != id {
		return RootWorktree{}, ErrRootWorktreeUnavailable
	}
	canonical, err := encodeRootWorktree(record.RootWorktree)
	if err != nil || !bytes.Equal(data, canonical) {
		return RootWorktree{}, ErrRootWorktreeUnavailable
	}
	return record.RootWorktree, nil
}

// ByDirectory uses a recorded absolute workspace path and never requires the
// checkout to still exist. It does not authorize entering that workspace.
func (s RootWorktreeStore) ByDirectory(path string) (RootWorktree, error) {
	id, ok := strings.CutPrefix(filepath.Base(path), "root-")
	if !ok || !treeIDPattern.MatchString(id) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return RootWorktree{}, os.ErrNotExist
	}
	m, err := s.Load(id)
	if err != nil {
		return RootWorktree{}, err
	}
	if rel, err := filepath.Rel(m.Directory, path); err != nil || rel != "." {
		return RootWorktree{}, os.ErrNotExist
	}
	return m, nil
}

func (s RootWorktreeStore) List(projectKey string) ([]RootWorktree, error) {
	if !treeInputSHA256.MatchString(projectKey) {
		return nil, ErrRootWorktreeUnavailable
	}
	return s.list(projectKey)
}

// ListAll includes registered checkouts that have no session yet.
func (s RootWorktreeStore) ListAll() ([]RootWorktree, error) { return s.list("") }

func (s RootWorktreeStore) list(projectKey string) ([]RootWorktree, error) {
	dir, err := s.dir(false)
	if errors.Is(err, os.ErrNotExist) {
		return []RootWorktree{}, nil
	}
	if err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	items := []RootWorktree{}
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok {
			continue
		}
		if !treeIDPattern.MatchString(id) {
			return nil, ErrRootWorktreeUnavailable
		}
		m, err := loadRootWorktree(dir, id)
		if err != nil {
			return nil, err
		}
		if projectKey == "" || m.ProjectKey == projectKey {
			items = append(items, m)
		}
	}
	return items, nil
}

// Serialize the Git side effect with its receipt, including selection of a
// free branch name. Readers only see atomically published complete records.
func (s RootWorktreeStore) lock(ctx context.Context, id string, create bool) (string, *os.File, error) {
	if !treeIDPattern.MatchString(id) || ctx.Err() != nil {
		return "", nil, errors.Join(ErrRootWorktreeUnavailable, ctx.Err())
	}
	dir, err := s.dir(create)
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, "io.lock")
	if regular, err := isSingleLinkRegularFile(path); !regular && !errors.Is(err, os.ErrNotExist) {
		return "", nil, ErrRootWorktreeUnavailable
	}
	lock, err := lockIO(ctx, path, true)
	return dir, lock, err
}

// Create returns the original receipt on replay. The caller must compare
// its immutable parameters and verify a live checkout before use.
func (s RootWorktreeStore) Create(ctx context.Context, id string, build func() (RootWorktree, error)) (RootWorktree, error) {
	dir, lock, err := s.lock(ctx, id, true)
	if err != nil {
		return RootWorktree{}, err
	}
	defer unlockFile(lock)
	if m, err := loadRootWorktree(dir, id); !errors.Is(err, os.ErrNotExist) {
		return m, err
	}
	m, err := build()
	if err != nil {
		return RootWorktree{}, err
	}
	if m.ID != id || m.Status != RootWorktreeActive {
		return RootWorktree{}, ErrRootWorktreeUnavailable
	}
	data, err := encodeRootWorktree(m)
	if err == nil {
		err = publishSnapshot(filepath.Join(dir, id+".json"), data)
	}
	for range 4 {
		if err != nil {
			break
		}
		err = syncDir(dir)
		dir = filepath.Dir(dir)
	}
	if err != nil {
		return RootWorktree{}, fmt.Errorf("worktree %s created but registration unconfirmed: %w", id, err)
	}
	return m, nil
}

// Clean is monotonic. A failed or refused removal keeps the active record.
// Replaying an already completed cleanup never touches the filesystem target.
func (s RootWorktreeStore) Clean(ctx context.Context, id string, remove func(RootWorktree) error) error {
	dir, lock, err := s.lock(ctx, id, false)
	if err != nil {
		return err
	}
	defer unlockFile(lock)
	m, err := loadRootWorktree(dir, id)
	if err != nil || m.Status == RootWorktreeCleaned {
		return err
	}
	// Stage the complete replacement before asking Git to remove anything.
	// A full disk or unreadable registry must leave the checkout intact.
	next := m
	next.Status = RootWorktreeCleaned
	data, err := encodeRootWorktree(next)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".clean-"+rand.Text())
	f, err := openTreeInputFile(tmp, true)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := writeTreeFile(f, data); err != nil {
		return err
	}
	if err := remove(m); err != nil {
		return err
	}
	if err = replacePrivateFile(tmp, filepath.Join(dir, id+".json")); err == nil {
		err = syncDir(dir)
	}
	if err != nil {
		return fmt.Errorf("worktree %s removed but cleanup receipt unconfirmed: %w", id, err)
	}
	return nil
}
