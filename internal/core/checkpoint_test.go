package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

func checkpointCore(t *testing.T) *Core {
	t.Helper()
	c := &Core{configDir: t.TempDir()}
	c.log = historyDiskLog(t, c.configDir)
	c.cutoff = &shutdownCutoff{core: c, done: make(chan struct{})}
	return c
}

func checkpointKey(tree string, seq int64) session.CheckpointKey {
	return session.CheckpointKey{TreeID: tree, RunID: session.NewID(), StartSeq: seq}
}

func beginCheckpoint(t *testing.T, c *Core, dir string, k session.CheckpointKey) *TurnCheckpoint {
	t.Helper()
	checkpointRun(t, c, dir, k)
	cp, err := c.BeginCheckpoint(t.Context(), dir, k)
	if err != nil {
		t.Fatalf("begin checkpoint %d: %v", k.StartSeq, err)
	}
	return cp
}

func finishCheckpoint(t *testing.T, cp *TurnCheckpoint) session.CheckpointMeta {
	t.Helper()
	m, err := cp.Finish(t.Context())
	if err != nil || m.Status != session.CheckpointReady || m.SHA256 == "" {
		t.Fatalf("finish checkpoint: %+v, %v", m, err)
	}
	return m
}

func checkpointRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func checkpointProtectedGit(t *testing.T, dir string) map[string]string {
	t.Helper()
	state := make(map[string]string)
	admin := filepath.Join(dir, ".git")
	for _, name := range []string{"index", "HEAD", "logs", "refs/heads", "refs/stash"} {
		err := filepath.WalkDir(filepath.Join(admin, name), func(path string, entry os.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !entry.IsDir() {
				state[path] = checkpointRead(t, path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return state
}

func TestCheckpointGitIsolationAndTurnDiff(t *testing.T) {
	for _, unborn := range []bool{false, true} {
		t.Run(fmt.Sprintf("unborn_%t", unborn), func(t *testing.T) {
			c, dir := checkpointCore(t), t.TempDir()
			ctx := t.Context()
			git := func(args ...string) string { return worktreeFixtureGit(t, dir, args...) }
			var base string
			if unborn {
				git("init", "-q", "--template=", "-b", "fixture")
			} else {
				base = worktreeFixtureRepo(t, dir, map[string]string{"mixed.txt": "base\n", "gone": "old\n"})
				git("update-ref", "refs/stash", base)
				writeWorktreeFixture(t, filepath.Join(dir, "mixed.txt"), "staged\n")
				git("add", "mixed.txt")
			}
			writeWorktreeFixture(t, filepath.Join(dir, ".gitattributes"), "*.txt text eol=lf\n")
			writeWorktreeFixture(t, filepath.Join(dir, "mixed.txt"), "disk\r\n")
			writeWorktreeFixture(t, filepath.Join(dir, "untracked name"), "present\n")
			git("config", "core.logAllRefUpdates", "always")
			protected := checkpointProtectedGit(t, dir)
			k := checkpointKey(session.NewID(), 12)
			cp := beginCheckpoint(t, c, dir, k)
			ref := checkpointRef(k)
			before := git("rev-parse", ref)
			if got := git("rev-list", "--parents", "-1", before); got != before {
				t.Fatalf("before inherited a parent: %q", got)
			}
			if got := git("show", before+":untracked name"); got != "present" {
				t.Fatalf("untracked snapshot: %q", got)
			}
			writeWorktreeFixture(t, filepath.Join(dir, "mixed.txt"), "after\r\n")
			writeWorktreeFixture(t, filepath.Join(dir, "new"), "new\n")
			if !unborn {
				if err := os.Remove(filepath.Join(dir, "gone")); err != nil {
					t.Fatal(err)
				}
			}
			m := finishCheckpoint(t, cp)
			if m.BeforeOID != before || m.Kind != session.CheckpointGit || git("rev-parse", ref) != m.AfterOID ||
				git("rev-list", "--parents", "-1", m.AfterOID) != m.AfterOID+" "+before {
				t.Fatalf("incorrect ref or graph: %+v", m)
			}
			page, err := c.ComputeTurnDiff(ctx, dir, k, CheckpointDiffQuery{})
			expected := 2
			if !unborn {
				expected++
			}
			if err != nil || len(page.Entries) != expected {
				t.Fatalf("turn diff: %+v, %v", page, err)
			}
			i := slices.IndexFunc(page.Entries, func(e CheckpointDiffEntry) bool { return e.Path == "mixed.txt" })
			if i < 0 || page.Entries[i].Additions != 1 || page.Entries[i].Deletions != 1 {
				t.Fatalf("numstat: %+v", page)
			}
			preview, err := c.ComputeTurnDiff(ctx, dir, k, CheckpointDiffQuery{EntryID: page.Entries[i].EntryID})
			if err != nil || preview.Preview == nil || !strings.Contains(preview.Preview.Text, "-disk\r\n+after\r\n") {
				t.Fatalf("preview: %+v, %v", preview.Preview, err)
			}
			if !unborn {
				writeWorktreeFixture(t, filepath.Join(dir, "bonus"), "outside turn\n")
				objects := git("count-objects", "-v")
				baseline, err := c.ComputeBaselineDiff(ctx, dir, base, CheckpointDiffQuery{})
				if err != nil || len(baseline.Entries) != 6 || git("count-objects", "-v") != objects {
					t.Fatalf("baseline: %+v, %v", baseline, err)
				}
			}
			turns := []session.CheckpointKey{k}
			plan, err := c.PreviewCodeRewind(ctx, dir, turns)
			if err != nil || len(plan.Paths) != expected {
				t.Fatalf("preview rewind: %+v, %v", plan, err)
			}
			if _, err := c.ApplyCodeRewind(ctx, dir, turns, plan.Token); err != nil {
				t.Fatal(err)
			}
			if checkpointRead(t, filepath.Join(dir, "mixed.txt")) != "disk\r\n" ||
				!unborn && checkpointRead(t, filepath.Join(dir, "gone")) != "old\n" {
				t.Fatal("raw disk bytes not restored")
			}
			if _, err := os.Stat(filepath.Join(dir, "new")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("new file survived rewind")
			}
			if !maps.Equal(protected, checkpointProtectedGit(t, dir)) {
				t.Fatal("real index, HEAD, branch, stash or reflogs changed")
			}
		})
	}
}

func TestCheckpointRewindGitConflictsAndHistory(t *testing.T) {
	c, dir := checkpointCore(t), t.TempDir()
	ctx := t.Context()
	worktreeFixtureRepo(t, dir, map[string]string{"a": "zero", "b": "b0", "other": "untouched"})
	a, b, other := filepath.Join(dir, "a"), filepath.Join(dir, "b"), filepath.Join(dir, "other")
	tree := session.NewID()
	k1, k2 := checkpointKey(tree, 2), checkpointKey(tree, 10)
	turns := []session.CheckpointKey{k1, k2}
	cp := beginCheckpoint(t, c, dir, k1)
	writeWorktreeFixture(t, a, "first")
	writeWorktreeFixture(t, b, "b1")
	finishCheckpoint(t, cp)
	cp = beginCheckpoint(t, c, dir, k2)
	writeWorktreeFixture(t, a, "second")
	finishCheckpoint(t, cp)
	writeWorktreeFixture(t, other, "manual")
	if _, err := c.PreviewCodeRewind(ctx, dir, turns[:1]); !errors.Is(err, session.ErrCheckpointUnavailable) {
		t.Fatalf("omitted newer turn: %v", err)
	}
	plan, err := c.PreviewCodeRewind(ctx, dir, turns)
	if err != nil || !slices.Equal(plan.Paths, []string{"a", "b"}) {
		t.Fatalf("multi-turn preview: %+v, %v", plan, err)
	}
	applied, err := c.ApplyCodeRewind(ctx, dir, turns, plan.Token)
	if err != nil || len(applied) != 2 || checkpointRead(t, a) != "zero" || checkpointRead(t, b) != "b0" || checkpointRead(t, other) != "manual" {
		t.Fatalf("multi-turn rewind: %v, %v", applied, err)
	}
	k3 := checkpointKey(tree, 30)
	cp = beginCheckpoint(t, c, dir, k3)
	writeWorktreeFixture(t, a, "changed")
	writeWorktreeFixture(t, b, "second")
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	finishCheckpoint(t, cp)
	turns = []session.CheckpointKey{k3}
	plan, err = c.PreviewCodeRewind(ctx, dir, turns)
	if err != nil {
		t.Fatal(err)
	}
	writeWorktreeFixture(t, b, "manual")
	if applied, err = c.ApplyCodeRewind(ctx, dir, turns, plan.Token); !errors.Is(err, ErrRewindConflict) || len(applied) != 0 ||
		checkpointRead(t, a) != "changed" || checkpointRead(t, b) != "manual" {
		t.Fatalf("post-preview modification: %v, %v", applied, err)
	}
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	writeWorktreeFixture(t, a, "changed")
	writeWorktreeFixture(t, other, "recreated")
	conflict, err := c.PreviewCodeRewind(ctx, dir, turns)
	if !errors.Is(err, ErrRewindConflict) || !slices.Equal(conflict.Conflicts, []string{"a", "b", "other"}) {
		t.Fatalf("same bytes recreated and manual edit: %+v, %v", conflict, err)
	}
	worktreeFixtureGit(t, dir, "update-ref", "-d", checkpointRef(k3))
	if _, err := c.PreviewCodeRewind(ctx, dir, turns); !errors.Is(err, session.ErrCheckpointUnavailable) {
		t.Fatalf("missing ref: %v", err)
	}
}

func TestCheckpointAfterRefCAS(t *testing.T) {
	c, dir := checkpointCore(t), t.TempDir()
	head := worktreeFixtureRepo(t, dir, map[string]string{"file": "original"})
	k := checkpointKey(session.NewID(), 1)
	cp := beginCheckpoint(t, c, dir, k)
	worktreeFixtureGit(t, dir, "update-ref", checkpointRef(k), head)
	writeWorktreeFixture(t, filepath.Join(dir, "file"), "changed")
	if _, err := cp.Finish(t.Context()); err == nil || worktreeFixtureGit(t, dir, "rev-parse", checkpointRef(k)) != head {
		t.Fatalf("overwrote competing ref: %v", err)
	}
	if _, err := c.PreviewCodeRewind(t.Context(), dir, []session.CheckpointKey{k}); !errors.Is(err, session.ErrCheckpointUnavailable) {
		t.Fatalf("incomplete slot allowed rewind: %v", err)
	}
}

func TestCheckpointRewindGitUnignoredFilesAreNotAdditions(t *testing.T) {
	c, dir := checkpointCore(t), t.TempDir()
	worktreeFixtureRepo(t, dir, map[string]string{
		".gitignore":     "/local.env\n/private/\n",
		"sub/.gitignore": "/nested.env\n",
	})
	exclude := filepath.Join(dir, ".git", "info", "exclude")
	writeWorktreeFixture(t, exclude, "/excluded.env\n")
	existing := []string{"excluded.env", "local.env", "private/key", "sub/nested.env"}
	for _, name := range existing {
		writeWorktreeFixture(t, filepath.Join(dir, name), "original")
	}
	k := checkpointKey(session.NewID(), 1)
	cp := beginCheckpoint(t, c, dir, k)
	if _, absent := cp.before.before(checkpointChange{path: "sub"}); absent {
		t.Fatal("existing directory accepted as an absent file")
	}
	if _, absent := cp.before.before(checkpointChange{path: "sub/new/nested"}); !absent {
		t.Fatal("missing directory does not prove its child was absent")
	}
	for _, rule := range []string{".gitignore", "sub/.gitignore", ".git/info/exclude"} {
		writeWorktreeFixture(t, filepath.Join(dir, rule), "")
	}
	writeWorktreeFixture(t, filepath.Join(dir, "new"), "actually new")
	m := finishCheckpoint(t, cp)
	if stamp, ok := m.BeforeStamps["new"]; !ok || stamp != "" {
		t.Fatal("new path missing proof of absence")
	}
	turns := []session.CheckpointKey{k}
	plan, err := c.PreviewCodeRewind(t.Context(), dir, turns)
	if !errors.Is(err, ErrRewindConflict) || !slices.Equal(plan.Conflicts, existing) {
		t.Fatalf("unignored paths: %+v, %v", plan, err)
	}
	if applied, err := c.ApplyCodeRewind(t.Context(), dir, turns, plan.Token); !errors.Is(err, ErrRewindConflict) || len(applied) != 0 {
		t.Fatalf("deleted without proof: %v, %v", applied, err)
	}
	for _, name := range existing {
		if checkpointRead(t, filepath.Join(dir, name)) != "original" {
			t.Fatalf("lost pre-existing file %s", name)
		}
	}
}

// Allocate the replacement before unlinking the old file so even filesystems
// with immediate inode reuse see two distinct identities. Keep the timestamp.
func recreateCheckpointFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	replacement := path + ".replacement"
	writeWorktreeFixture(t, replacement, checkpointRead(t, path))
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
}

func TestCheckpointRewindRecreatedBetweenTurns(t *testing.T) {
	for _, kind := range []string{session.CheckpointGit, session.CheckpointNative} {
		t.Run(kind, func(t *testing.T) {
			c, dir := checkpointCore(t), t.TempDir()
			path := filepath.Join(dir, "file")
			if kind == session.CheckpointGit {
				worktreeFixtureRepo(t, dir, map[string]string{"file": "A"})
			} else {
				writeWorktreeFixture(t, path, "A")
			}
			tree := session.NewID()
			turns := []session.CheckpointKey{checkpointKey(tree, 1), checkpointKey(tree, 7)}
			edit := func(key session.CheckpointKey, text string) session.CheckpointMeta {
				cp := beginCheckpoint(t, c, dir, key)
				if kind == session.CheckpointGit {
					writeWorktreeFixture(t, path, text)
				} else {
					reg := tools.New()
					ctx := cp.WithNative(t.Context())
					checkpointNativeCall(t, ctx, reg, dir, "read", `{"path":"file"}`)
					checkpointNativeCall(t, ctx, reg, dir, "write", `{"path":"file","content":"`+text+`"}`)
				}
				return finishCheckpoint(t, cp)
			}
			first := edit(turns[0], "B")
			recreateCheckpointFile(t, path)
			second := edit(turns[1], "C")
			if second.BeforeStamps["file"] == "" || first.Stamps["file"] == second.BeforeStamps["file"] {
				t.Fatal("replacement lost at the capture boundary")
			}
			preview, err := c.PreviewCodeRewind(t.Context(), dir, turns)
			if !errors.Is(err, ErrRewindConflict) || !slices.Equal(preview.Conflicts, []string{"file"}) || checkpointRead(t, path) != "C" {
				t.Fatalf("cross-turn replacement: %+v, %v", preview, err)
			}
		})
	}
}

func checkpointNativeCall(t *testing.T, ctx context.Context, r *tools.Registry, dir, tool, args string) {
	t.Helper()
	out, err := r.Execute(ctx, tools.Env{Workspace: dir, SessionID: "session"}, tool, json.RawMessage(args))
	if err != nil || out.Failed {
		t.Fatalf("%s: %v %s", tool, err, out.Text)
	}
}

func TestCheckpointNativeTurnDiffAndRewind(t *testing.T) {
	c, dir := checkpointCore(t), t.TempDir()
	tree := session.NewID()
	ctx := t.Context()
	path := filepath.Join(dir, "file")
	writeWorktreeFixture(t, path, "start\n")
	k := checkpointKey(tree, 3)
	cp := beginCheckpoint(t, c, dir, k)
	reg := tools.New()
	call := func(tool, args string) {
		checkpointNativeCall(t, cp.WithNative(ctx), reg, dir, tool, args)
	}
	call("read", `{"path":"file"}`)
	call("edit", `{"path":"file","old_text":"start","new_text":"next"}`)
	call("edit", `{"path":"file","old_text":"next","new_text":"last"}`)
	call("write", `{"path":"new","content":"new"}`)
	call("edit", `{"path":"new","old_text":"new","new_text":"final"}`)
	writeWorktreeFixture(t, filepath.Join(dir, "outside"), "shell")
	m := finishCheckpoint(t, cp)
	if m.Kind != session.CheckpointNative || len(m.Files) != 2 || m.Files["new"].BeforeSHA256 != "" {
		t.Fatalf("native scope: %+v", m)
	}
	page, err := c.ComputeTurnDiff(ctx, dir, k, CheckpointDiffQuery{})
	if err != nil || len(page.Entries) != 2 || page.Entries[1].Status != "A" {
		t.Fatalf("native page: %+v, %v", page, err)
	}
	page, err = c.ComputeTurnDiff(ctx, dir, k, CheckpointDiffQuery{EntryID: page.Entries[0].EntryID})
	if err != nil || page.Preview == nil || !strings.Contains(page.Preview.Text, "-start\n+last\n") {
		t.Fatalf("native patch: %+v, %v", page.Preview, err)
	}
	turns := []session.CheckpointKey{k}
	plan, err := c.PreviewCodeRewind(ctx, dir, turns)
	if err != nil || !plan.NativeOnly {
		t.Fatalf("native preview: %+v, %v", plan, err)
	}
	if _, err := c.ApplyCodeRewind(ctx, dir, turns, plan.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new")); !errors.Is(err, os.ErrNotExist) || checkpointRead(t, path) != "start\n" ||
		checkpointRead(t, filepath.Join(dir, "outside")) != "shell" {
		t.Fatal("native rollback scope")
	}
	k = checkpointKey(tree, 8)
	cp = beginCheckpoint(t, c, dir, k)
	call("read", `{"path":"file"}`)
	call("write", `{"path":"file","content":"one"}`)
	writeWorktreeFixture(t, path, "external")
	call("read", `{"path":"file"}`)
	call("edit", `{"path":"file","old_text":"external","new_text":"two"}`)
	finishCheckpoint(t, cp)
	if _, err := c.PreviewCodeRewind(ctx, dir, []session.CheckpointKey{k}); !errors.Is(err, ErrRewindConflict) ||
		checkpointRead(t, path) != "two" {
		t.Fatalf("mixed Native and external writes: %v", err)
	}
}

func TestCheckpointEphemeralAndUnsafeConfig(t *testing.T) {
	c, dir := &Core{configDir: t.TempDir()}, t.TempDir()
	c.cutoff = &shutdownCutoff{core: c, done: make(chan struct{})}
	worktreeFixtureRepo(t, dir, map[string]string{"a": "a"})
	ctx, k := t.Context(), checkpointKey(session.NewID(), 1)
	c.ephemeral = true
	objects := worktreeFixtureGit(t, dir, "count-objects", "-v")
	if _, err := c.BeginCheckpoint(ctx, dir, k); !errors.Is(err, session.ErrCheckpointUnavailable) {
		t.Fatal(err)
	}
	if _, err := c.BeginCheckpoint(ctx, t.TempDir(), k); !errors.Is(err, session.ErrCheckpointUnavailable) {
		t.Fatal(err)
	}
	if err := c.DeleteTreeCheckpoints(ctx, k.TreeID); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(c.configDir); err != nil || len(entries) != 0 || worktreeFixtureGit(t, dir, "count-objects", "-v") != objects ||
		worktreeFixtureGit(t, dir, "for-each-ref", "refs/starscode") != "" {
		t.Fatal("ephemeral wrote data")
	}
	c.ephemeral = false
	checkpointRun(t, c, dir, k)
	worktreeFixtureGit(t, dir, "config", "filter.dangerous.clean", "exit 1")
	if _, err := c.BeginCheckpoint(ctx, dir, k); !errors.Is(err, errUnsafeRepository) {
		t.Fatalf("external filter accepted: %v", err)
	}
	if m, err := c.checkpointStore().Load(k); err != nil || m.Kind != session.CheckpointUnavailable {
		t.Fatalf("unsafe repo: %+v, %v", m, err)
	}
}
