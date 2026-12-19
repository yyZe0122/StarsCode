package session

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func rootWorktreeFixture(config string) RootWorktree {
	m := RootWorktree{
		ID: NewID(), ProjectRoot: filepath.Join(config, "project"), ProjectID: "repo",
		ProjectKey: treeInputDigest([]byte("repo")), CommonID: "common", RegistrationID: "registration",
		DirectoryID: "directory", Slug: "topic", Branch: "starscode/topic",
		BaseRef: "refs/heads/main", BaseOID: strings.Repeat("b", 40), CreatedAt: time.Now().UTC(), Status: RootWorktreeActive,
	}
	m.CommonDir = filepath.Join(m.ProjectRoot, ".git")
	m.RegistrationDir = filepath.Join(m.CommonDir, "worktrees", m.DirectoryName())
	m.Directory = filepath.Join(config, "platform", "v2", "worktrees", m.DirectoryName())
	return m
}

func TestRootWorktreeStoreReplayAndHistory(t *testing.T) {
	config := t.TempDir()
	m := rootWorktreeFixture(config)
	ctx := t.Context()
	var calls atomic.Int32
	build := func() (RootWorktree, error) {
		calls.Add(1)
		return m, nil
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			got, err := NewRootWorktreeStore(config, false).Create(ctx, m.ID, build)
			if err != nil || got != m {
				t.Errorf("create: %+v, %v", got, err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("created %d times", calls.Load())
	}
	s := NewRootWorktreeStore(config, false)
	if _, err := s.ByDirectory(filepath.Join(config, "other", m.DirectoryName())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("matched an unrelated directory: %v", err)
	}
	if other, err := s.List(treeInputDigest([]byte("other"))); err != nil || len(other) != 0 {
		t.Fatalf("unrelated project: %+v, %v", other, err)
	}
	refusal := errors.New("lease")
	if err := s.Clean(ctx, m.ID, func(RootWorktree) error { return refusal }); !errors.Is(err, refusal) {
		t.Fatalf("removal failure: %v", err)
	}
	if got, err := s.Load(m.ID); err != nil || got != m {
		t.Fatalf("refusal changed receipt: %+v, %v", got, err)
	}
	if err := s.Clean(ctx, m.ID, func(RootWorktree) error { return nil }); err != nil {
		t.Fatal(err)
	}
	m.Status = RootWorktreeCleaned
	if got, err := s.ByDirectory(m.Directory); err != nil || got != m {
		t.Fatalf("historical lookup: %+v, %v", got, err)
	}
	if items, err := s.List(m.ProjectKey); err != nil || len(items) != 1 || items[0] != m {
		t.Fatalf("project list: %+v, %v", items, err)
	}
	if err := s.Clean(ctx, m.ID, func(RootWorktree) error { return refusal }); err != nil {
		t.Fatalf("repeated cleanup entered callback: %v", err)
	}
	if got, err := s.Create(ctx, m.ID, build); err != nil || got != m || calls.Load() != 1 {
		t.Fatalf("reopened cleaned slot: %+v, %v", got, err)
	}

	path := filepath.Join(config, "platform", "v2", "root-worktrees", m.ID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(data, []byte("cleaned"), []byte("active"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, m.ID, build); !errors.Is(err, ErrRootWorktreeUnavailable) || calls.Load() != 1 {
		t.Fatalf("replaced a damaged receipt: %v", err)
	}
}

func TestRootWorktreeStoreEphemeralAndUnsafeID(t *testing.T) {
	config := t.TempDir()
	m := rootWorktreeFixture(config)
	disabled := NewRootWorktreeStore(config, true)
	build := func() (RootWorktree, error) {
		t.Fatal("unexpected worktree creation")
		return m, nil
	}
	if _, err := disabled.Create(t.Context(), m.ID, build); !errors.Is(err, ErrRootWorktreeUnavailable) {
		t.Fatalf("ephemeral creation: %v", err)
	}
	if _, err := disabled.Load(m.ID); !errors.Is(err, ErrRootWorktreeUnavailable) {
		t.Fatalf("ephemeral load: %v", err)
	}
	if _, err := NewRootWorktreeStore(config, false).Create(t.Context(), "../"+m.ID, build); err == nil {
		t.Fatal("accepted path traversal")
	}
	if entries, err := os.ReadDir(config); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected files: %+v, %v", entries, err)
	}
}
