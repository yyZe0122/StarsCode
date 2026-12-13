package session

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const mediaTestPNG = "\x89PNG\r\n\x1a\nprivate fixture"

func testMediaClaim(t *testing.T, s *MediaStore, ref providerapi.MediaRef) *MediaClaim {
	t.Helper()
	claim, err := s.Reserve(ref.WorkspaceKey, ref.TreeID, ref.MediaID)
	if err != nil {
		t.Fatal(err)
	}
	return claim
}

func TestMediaExclusiveClaim(t *testing.T) {
	s := NewMemoryMediaStore()
	key := treeInputDigest([]byte("workspace"))
	data := []byte(mediaTestPNG)
	staged, err := s.StageImage(key, "", "image/png", data)
	if err != nil || staged.TreeID != "" || !treeIDPattern.MatchString(staged.MediaID) {
		t.Fatalf("stage: %v", err)
	}
	data[0] = 0
	if _, err := s.Reserve(treeInputDigest(nil), "", staged.MediaID); err != ErrMediaNotFound {
		t.Fatalf("foreign workspace: %v", err)
	}
	start := make(chan struct{})
	results := make(chan *MediaClaim, 2)
	for range 2 {
		go func() {
			<-start
			claim, err := s.Reserve(key, "", staged.MediaID)
			if err != nil && err != ErrMediaNotFound {
				t.Errorf("reserve: %v", err)
			}
			results <- claim
		}()
	}
	close(start)
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatal("expected exactly one owner")
	}
	if first == nil {
		first = second
	}
	first.Release()
	claim := testMediaClaim(t, s, staged)
	first.Release() // A stale rollback must not release the new reservation.
	ref, err := claim.Publish(testTreeID)
	if err != nil || ref.Validate() != nil || ref.TreeID != testTreeID || claim.Ref() != staged {
		t.Fatalf("publish: %v", err)
	}
	if _, err := claim.Publish(otherTestTreeID); err != ErrMediaNotFound {
		t.Fatalf("second tree: %v", err)
	}
	claim.Seal() // Also used when only the original candidate may be confirmed.
	claim.Release()
	if _, err := s.Reserve(key, otherTestTreeID, ref.MediaID); err != ErrMediaNotFound {
		t.Fatalf("reclaimed sealed ID: %v", err)
	}
	if _, err := s.Read(key, otherTestTreeID, ref); err != ErrMediaNotFound {
		t.Fatalf("foreign read: %v", err)
	}
	for range 2 {
		got, err := s.Read(key, testTreeID, ref)
		if err != nil || string(got) != mediaTestPNG {
			t.Fatalf("immutable memory copy: %v", err)
		}
		got[0] = 0
	}
}

func TestMediaQuotaAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewMemoryMediaStore()
		key := treeInputDigest([]byte("workspace"))
		large := make([]byte, 512<<10)
		copy(large, mediaTestPNG)
		small := []byte(mediaTestPNG)
		stage := func(data []byte, want error) providerapi.MediaRef {
			t.Helper()
			ref, err := s.StageImage(key, testTreeID, "image/png", data)
			if err != want {
				t.Fatalf("stage %d bytes: %v, want %v", len(data), err, want)
			}
			return ref
		}
		stage([]byte("\xff\xd8\xff"), ErrInvalidMedia)
		stage(append(large, 0), ErrInvalidMedia)
		first := stage(large, nil)
		for _, tree := range []string{"", otherTestTreeID} {
			if _, err := s.Staged(key, tree, first.MediaID); err != ErrMediaNotFound {
				t.Fatalf("ignored upload scope: %v", err)
			}
		}
		claim := testMediaClaim(t, s, first)
		if _, err := claim.Publish(otherTestTreeID); err != ErrMediaNotFound {
			t.Fatalf("retargeted claim: %v", err)
		}
		if _, err := claim.Publish(testTreeID); err != nil {
			t.Fatal(err)
		}
		claim.Seal()
		waiting := testMediaClaim(t, s, stage(large, nil))
		for range 29 {
			stage(large, nil)
		}
		last := stage(large, nil)
		stage(small, ErrMediaQuota)
		time.Sleep(10 * time.Minute)
		if _, err := s.Staged(key, testTreeID, last.MediaID); err != ErrMediaNotFound {
			t.Fatalf("expired upload: %v", err)
		}
		if _, err := waiting.Publish(testTreeID); err != ErrMediaNotFound {
			t.Fatalf("reservation extended the upload lifetime: %v", err)
		}
		for range 63 {
			stage(small, nil)
		}
		stage(small, ErrMediaQuota)
		if _, err := s.Read(key, testTreeID, first); err != nil {
			t.Fatalf("sealed copy expired: %v", err)
		}
		s.ForgetTree(key, testTreeID)
		if _, err := s.Read(key, testTreeID, first); err != ErrMediaStorage {
			t.Fatalf("deleted copy: %v", err)
		}
		stage(large, nil)
	})
}

func mediaDiskFixture(t *testing.T) (*MediaStore, providerapi.MediaRef, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := OpenMediaStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := treeInputDigest([]byte("workspace"))
	ref, err := s.StageImage(key, testTreeID, "image/png", []byte(mediaTestPNG))
	if err != nil {
		t.Fatal(err)
	}
	requireDeleteAbsent(t, filepath.Join(dir, "platform"))
	claim := testMediaClaim(t, s, ref)
	if got, err := claim.Publish(testTreeID); err != nil || got != ref {
		t.Fatalf("publish: %v", err)
	}
	claim.Release()
	return s, ref, filepath.Join(dir, "platform", "v2", "media", key, testTreeID, ref.MediaID)
}

func TestMediaDiskRetryAndTreeDelete(t *testing.T) {
	s, ref, path := mediaDiskFixture(t)
	for dir := filepath.Dir(path); filepath.Base(dir) != "v2"; dir = filepath.Dir(dir) {
		checkPrivateTreeInput(t, dir, true)
	}
	checkPrivateTreeInput(t, path, false)
	before, err := os.Stat(path)
	if err != nil || string(readTestFile(t, path)) != mediaTestPNG {
		t.Fatalf("raw copy: %v", err)
	}
	claim := testMediaClaim(t, s, ref)
	if _, err := claim.Publish(testTreeID); err != nil {
		t.Fatal(err)
	}
	claim.Seal()
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || len(s.items) != 0 {
		t.Fatalf("retry replaced the file or retained quota: %v", err)
	}
	cold, err := OpenMediaStore(s.configDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cold.Staged(ref.WorkspaceKey, ref.TreeID, ref.MediaID); err != ErrMediaNotFound {
		t.Fatalf("disk file authorized lookup: %v", err)
	}
	if data, err := cold.Read(ref.WorkspaceKey, ref.TreeID, ref); err != nil || string(data) != mediaTestPNG {
		t.Fatalf("cold read: %v", err)
	}
	log := openTestTreeLog(t, s.configDir)
	appendTestTree(t, log, testTreeID, 0, "true")
	if moved, err := log.StageTreeDelete(t.Context(), "workspace", testTreeID, 1, nil, nil); err != nil || !moved {
		t.Fatalf("stage delete: %v", err)
	}
	if done, err := log.FinishTreeDelete(t.Context(), "workspace", testTreeID, 1, nil); err != nil || !done {
		t.Fatalf("finish delete: %v", err)
	}
	requireDeleteAbsent(t, filepath.Dir(path))
	if _, err := cold.Read(ref.WorkspaceKey, ref.TreeID, ref); err != ErrMediaStorage {
		t.Fatalf("missing copy: %v", err)
	}
}

func TestMediaDiskRejectUnsafeCopies(t *testing.T) {
	for _, kind := range []string{"hardlink", "redirect", "access", "digest", "length"} {
		t.Run(kind, func(t *testing.T) {
			s, ref, path := mediaDiskFixture(t)
			other := filepath.Join(s.configDir, "outside")
			switch kind {
			case "hardlink":
				if err := os.Link(path, other); err != nil {
					t.Fatal(err)
				}
			case "redirect":
				dir := filepath.Dir(filepath.Dir(path))
				if err := os.Rename(dir, other); err != nil {
					t.Fatal(err)
				}
				linkTreeInputDir(t, other, dir)
			case "access":
				widenTreeInputAccess(t, path, false)
			case "digest", "length":
				data := []byte(mediaTestPNG)
				if kind == "digest" {
					data[len(data)-1]++
				} else {
					data = append(data, 0)
				}
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if data, err := s.Read(ref.WorkspaceKey, ref.TreeID, ref); data != nil || err != ErrMediaStorage {
				t.Fatalf("unsafe read: %v", err)
			}
			if _, err := testMediaClaim(t, s, ref).Publish(testTreeID); err != ErrMediaStorage {
				t.Fatalf("replaced an unsafe copy: %v", err)
			}
		})
	}
}
