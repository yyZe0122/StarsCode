package session

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTreeArtifactVersionsAndDelete(t *testing.T) {
	testTreeBackends(t, func(t *testing.T, log *TreeLog) {
		ctx := t.Context()
		in := testTreeInput(t, "同一份正文")
		ref := TreeArtifactRef{TreeID: testTreeID, NodeID: "draft", AttemptNo: 1, PortID: "doc", SHA256: in.ref.SHA256, Bytes: in.ref.Bytes}
		if err := log.WriteTreeArtifact(ctx, ref, in.text); err == nil {
			t.Fatal("artifact created a tree")
		}
		if _, err := appendTestInput(t, log, ctx, in); err != nil {
			t.Fatal(err)
		}
		missing := func(r TreeArtifactRef) {
			t.Helper()
			if text, err := log.ReadTreeArtifact(ctx, r); text != "" || !errors.Is(err, ErrTreeCorrupt) {
				t.Fatalf("unexpected version returned %d bytes, %v", len(text), err)
			}
		}
		missing(ref)
		empty := ref
		empty.AttemptNo, empty.Bytes, empty.SHA256 = 2, 0, treeInputDigest(nil)
		missing(empty)
		for _, r := range []TreeArtifactRef{ref, empty, ref} {
			want := in.text[:r.Bytes]
			if err := log.WriteTreeArtifact(ctx, r, want); err != nil {
				t.Fatal(err)
			}
			if got, err := log.ReadTreeArtifact(ctx, r); err != nil || got != want {
				t.Fatalf("read %d bytes, %v", len(got), err)
			}
		}
		for _, change := range []func(*TreeArtifactRef){
			func(r *TreeArtifactRef) { r.TreeID = otherTestTreeID },
			func(r *TreeArtifactRef) { r.NodeID = "other" },
			func(r *TreeArtifactRef) { r.AttemptNo++ },
			func(r *TreeArtifactRef) { r.PortID = "other" },
			func(r *TreeArtifactRef) { r.Bytes-- },
			func(r *TreeArtifactRef) { r.SHA256 = empty.SHA256 },
		} {
			wrong := ref
			change(&wrong)
			missing(wrong)
		}
		if err := log.WriteTreeArtifact(ctx, ref, "different"); !errors.Is(err, ErrInvalidTreeInput) {
			t.Fatal("accepted changed bytes")
		}
		if log.Persistent() {
			dir := filepath.Join(log.dir, testTreeID, "inputs")
			checkPrivateTreeInput(t, dir, true)
			checkPrivateTreeInput(t, filepath.Join(dir, ref.fileName()), false)
			log = openTestTreeLog(t, filepath.Dir(filepath.Dir(filepath.Dir(log.dir))))
			if text, err := log.ReadTreeArtifact(ctx, ref); err != nil || text != in.text {
				t.Fatal("lost artifact on reopen")
			}
			path := filepath.Join(dir, ref.fileName())
			if err := os.WriteFile(path, make([]byte, ref.Bytes), 0600); err != nil {
				t.Fatal(err)
			}
			missing(ref)
			if err := log.WriteTreeArtifact(ctx, ref, in.text); !errors.Is(err, ErrTreeCorrupt) {
				t.Fatal("replaced a damaged copy")
			}
			if text, err := log.ReadTreeInput(ctx, in.Ref()); err != nil || text != in.text {
				t.Fatal("overwrote admission input")
			}
			if moved, err := log.StageTreeDelete(ctx, "workspace", testTreeID, 1, nil, nil); err != nil || !moved {
				t.Fatalf("stage: %v", err)
			}
			missing(empty)
			if done, err := log.FinishTreeDelete(ctx, "workspace", testTreeID, 1, nil); err != nil || !done {
				t.Fatalf("finish: %v", err)
			}
			requireDeleteAbsent(t, dir, filepath.Join(log.dir, ".delete-"+testTreeID))
		} else if err := log.DeleteMemoryTree(ctx, testTreeID, 1); err != nil {
			t.Fatal(err)
		}
		missing(ref)
		missing(empty)
	})
}
