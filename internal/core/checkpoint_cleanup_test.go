package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

func TestCheckpointRetentionAndTreeCleanup(t *testing.T) {
	c, repo, native := checkpointCore(t), t.TempDir(), t.TempDir()
	ctx, store := t.Context(), c.checkpointStore()
	base := worktreeFixtureRepo(t, repo, map[string]string{"base": "original"})
	git := func(args ...string) string { return worktreeFixtureGit(t, repo, args...) }
	tree, otherTree := session.NewID(), session.NewID()
	k := checkpointKey(tree, 2)
	first := finishCheckpoint(t, beginCheckpoint(t, c, repo, k))
	other := checkpointKey(otherTree, 2)
	finishCheckpoint(t, beginCheckpoint(t, c, repo, other))
	git("update-ref", "refs/heads/keep", base)

	// Seed the middle 99 slots with real metadata and refs to a shared
	// immutable object pair. The oldest numeric slot sorts after "10".
	w, err := c.checkpointWorkspace(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var input strings.Builder
	for seq := int64(10); seq < 109; seq++ {
		m := first
		m.CheckpointKey = checkpointKey(tree, seq)
		m.Status, m.AfterOID = session.CheckpointCapturing, ""
		checkpointRun(t, c, repo, m.CheckpointKey)
		if err := store.Create(m); err != nil {
			t.Fatal(err)
		}
		m.Status, m.AfterOID = session.CheckpointReady, first.AfterOID
		if err := store.Finish(m); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&input, "create %s %s\n", checkpointRef(m.CheckpointKey), m.AfterOID)
	}
	if _, err := w.git.diffGit.run(ctx, repo, []byte(input.String()), "update-ref", "--stdin"); err != nil {
		t.Fatal(err)
	}
	last := checkpointKey(tree, 110)
	finishCheckpoint(t, beginCheckpoint(t, c, repo, last))
	items, err := store.List(tree)
	if err != nil || len(items) != 100 || items[0].StartSeq != 10 || items[99].StartSeq != 110 ||
		git("for-each-ref", "--format=%(refname)", checkpointRef(k)) != "" ||
		git("rev-parse", checkpointRef(items[0].CheckpointKey)) != first.AfterOID {
		t.Fatalf("retention: %d items, %v", len(items), err)
	}
	node := last
	node.NodeID, node.AttemptNo = "planet/一", 1
	cp := beginCheckpoint(t, c, native, node)
	checkpointNativeCall(t, cp.WithNative(ctx), tools.New(), native, "write", `{"path":"new","content":"version"}`)
	one := finishCheckpoint(t, cp)
	node.AttemptNo++
	two := finishCheckpoint(t, beginCheckpoint(t, c, repo, node))
	if one.Kind != session.CheckpointNative || two.Kind != session.CheckpointGit ||
		git("rev-parse", checkpointRef(node)) != two.AfterOID {
		t.Fatal("attempts collided")
	}
	if err := c.DeleteTreeCheckpoints(ctx, tree); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteTreeCheckpoints(ctx, tree); err != nil {
		t.Fatal(err)
	}
	if git("for-each-ref", "--format=%(refname)", "refs/starscode/checkpoints/"+tree+"/") != "" ||
		git("rev-parse", "refs/heads/keep") != base || git("rev-parse", checkpointRef(other)) == "" {
		t.Fatal("incorrect ref cleanup scope")
	}
	if _, err := store.Load(other); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadImage(one.CheckpointKey, "new", true, one.Files["new"].AfterSHA256); !errors.Is(err, session.ErrCheckpointUnavailable) {
		t.Fatalf("surviving native snapshot: %v", err)
	}
	if checkpointRead(t, filepath.Join(native, "new")) != "version" {
		t.Fatal("cleanup touched user files")
	}
}

func TestCheckpointRewindRejectsEscapesAndMissingImages(t *testing.T) {
	c, dir := checkpointCore(t), t.TempDir()
	ctx, k := t.Context(), checkpointKey(session.NewID(), 9)
	cp := beginCheckpoint(t, c, dir, k)
	checkpointNativeCall(t, cp.WithNative(ctx), tools.New(), dir, "write", `{"path":"sub/file","content":"data"}`)
	finishCheckpoint(t, cp)
	turns := []session.CheckpointKey{k}
	plan, err := c.PreviewCodeRewind(ctx, dir, turns)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(dir, "sub")
	outside := filepath.Join(t.TempDir(), "other")
	if err := os.Rename(sub, outside); err != nil {
		t.Fatal(err)
	}
	linkDirectory(t, outside, sub)
	if _, err := c.ApplyCodeRewind(ctx, dir, turns, plan.Token); !errors.Is(err, ErrRewindConflict) {
		t.Fatalf("parent link: %v", err)
	}
	if err := os.Remove(sub); err != nil {
		t.Fatal(err)
	}
	if checkpointRead(t, filepath.Join(outside, "file")) != "data" {
		t.Fatal("modified outside file")
	}
	if err := os.Rename(outside, sub); err != nil {
		t.Fatal(err)
	}
	if err := c.checkpointStore().Remove(k); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PreviewCodeRewind(ctx, dir, turns); !errors.Is(err, session.ErrCheckpointUnavailable) {
		t.Fatalf("missing native image: %v", err)
	}
	if _, err := c.ComputeTurnDiff(ctx, dir, k, CheckpointDiffQuery{}); !errors.Is(err, session.ErrCheckpointUnavailable) {
		t.Fatalf("missing diff: %v", err)
	}
}

func TestTurnDiffBoundsAndStaleEntry(t *testing.T) {
	c, repo := checkpointCore(t), t.TempDir()
	k := checkpointKey(session.NewID(), 1)
	worktreeFixtureRepo(t, repo, map[string]string{"file": "base"})
	cp := beginCheckpoint(t, c, repo, k)
	for name, content := range map[string]string{"large": strings.Repeat("q", diffFileLimit+1), "binary": "a\x00b", "patch": strings.Repeat("+", localipc.MaxDiffTextBytes)} {
		writeWorktreeFixture(t, filepath.Join(repo, name), content)
	}
	finishCheckpoint(t, cp)
	ctx := t.Context()
	page, err := c.ComputeTurnDiff(ctx, repo, k, CheckpointDiffQuery{})
	if err != nil || len(page.Entries) != 3 {
		t.Fatalf("bounded page: %+v, %v", page, err)
	}
	for _, entry := range page.Entries {
		want := "too_large"
		if entry.Path == "binary" {
			want = "binary"
		}
		p, err := c.ComputeTurnDiff(ctx, repo, k, CheckpointDiffQuery{EntryID: entry.EntryID})
		if err != nil || p.Preview == nil || p.Preview.Kind != want || p.Preview.Text != "" {
			t.Fatalf("preview %s: %+v, %v", entry.Path, p.Preview, err)
		}
	}
	if _, err := c.ComputeTurnDiff(ctx, repo, k, CheckpointDiffQuery{EntryID: strings.Repeat("f", 64)}); !errors.Is(err, errDiffStale) {
		t.Fatalf("stale entry: %v", err)
	}
	changes := make([]checkpointChange, localipc.MaxDiffEntries+1)
	for i := range changes {
		changes[i].path = fmt.Sprintf("file-%d", i)
	}
	p, err := c.checkpointPage(ctx, checkpointGit{}, session.CheckpointMeta{Kind: session.CheckpointGit}, changes, CheckpointDiffQuery{})
	if err != nil || len(p.Entries) != localipc.MaxDiffEntries || p.NextOffset != localipc.MaxDiffEntries {
		t.Fatalf("page boundary: %d, %d, %v", len(p.Entries), p.NextOffset, err)
	}
}
