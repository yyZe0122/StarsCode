package session

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckpointPrivateStorageAndIntegrity(t *testing.T) {
	dir := t.TempDir()
	k := CheckpointKey{TreeID: NewID(), RunID: NewID(), StartSeq: 7, NodeID: "../planet/行星", AttemptNo: 1}
	m := CheckpointMeta{Version: CheckpointVersion, CheckpointKey: k, Kind: CheckpointNative, Status: CheckpointCapturing,
		Workspace: t.TempDir(), WorkspaceID: "identity"}
	disabled := CheckpointStore{}
	if err := disabled.Create(m); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("ephemeral write: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("ephemeral created checkpoint files")
	}
	s := openTestSQLite(t, dir, false).Checkpoints(dir)
	if err := s.Create(m); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(m); err == nil {
		t.Fatal("overwrote an active slot")
	}
	if _, err := s.WriteImage(k, "../escape", false, nil); err == nil {
		t.Fatal("accepted parent traversal")
	}
	hash, err := s.WriteImage(k, "file", true, []byte("private payload"))
	if err != nil {
		t.Fatal(err)
	}
	m.Files = map[string]CheckpointFile{"file": {AfterSHA256: hash}}
	m.Stamps = map[string]string{"file": strings.Repeat("0", 64)}
	m.Status = CheckpointReady
	if _, err := EncodeCheckpoint(m); !errors.Is(err, ErrInvalidTreeInput) {
		t.Fatal("missing absence proof accepted")
	}
	m.BeforeStamps = map[string]string{"file": ""}
	if err := s.Finish(m); err != nil {
		t.Fatal(err)
	}
	if err := s.Finish(m); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("second finish: %v", err)
	}
	if _, err := s.WriteImage(k, "file", true, []byte("late")); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("late write to sealed checkpoint: %v", err)
	}
	raw, err := EncodeCheckpoint(m)
	if err != nil || bytes.Contains(raw, []byte("private payload")) {
		t.Fatalf("encoded meta: %s, %v", raw, err)
	}
	replay, err := DecodeCheckpoint(raw)
	if err != nil || replay.CheckpointKey != k || replay.SHA256 == "" {
		t.Fatalf("round-trip: %+v, %v", replay, err)
	}
	for _, invalid := range [][]byte{
		bytes.Replace(raw, []byte(`"version":1`), []byte(`"version":2`), 1),
		bytes.Replace(raw, []byte(`"start_seq":7`), []byte(`"start_seq":8`), 1),
		append([]byte(`{"unexpected":true,`), raw[1:]...),
		append([]byte(`{"version":1,`), raw[1:]...),
		append(bytes.Clone(raw), []byte("{}")...),
	} {
		if _, err := DecodeCheckpoint(invalid); !errors.Is(err, ErrCheckpointUnavailable) {
			t.Fatalf("accepted tampered metadata: %s", invalid)
		}
	}
	path, err := s.image(k, "file", true)
	if err != nil || filepath.Dir(filepath.Dir(path)) != filepath.Join(dir, "platform", "v2", "checkpoints", k.TreeID) {
		t.Fatalf("image path %q: %v", path, err)
	}
	if err := os.WriteFile(path, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadImage(k, "file", true, hash); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("corrupt image: %v", err)
	}
	if err := s.Remove(k); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveEmptyTree(k.TreeID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stored image remains")
	}
}
