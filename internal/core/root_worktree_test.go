package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

func rootWorktreeCore(t *testing.T) *Core {
	t.Helper()
	c := checkpointCore(t)
	ep, err := endpoint.Resolve(c.configDir)
	if err != nil {
		t.Fatal(err)
	}
	c.endpoint, c.configDir = ep, ep.ConfigDir()
	c.worktreeTests.systemDirectories = worktreeTestDirectories
	return c
}

func rootWorktreeRequest(t *testing.T, c *Core) RootWorktreeCreate {
	t.Helper()
	project := t.TempDir()
	oid := worktreeFixtureRepo(t, project, map[string]string{
		"file": "pinned\n", ".gitignore": "*.local\n",
	})
	list, err := c.ListRootWorktreeBranches(t.Context(), project)
	if err != nil || len(list.Branches) != 1 || list.HeadRef != "refs/heads/fixture" || list.DefaultRef != list.HeadRef ||
		list.HeadOID != oid || list.Branches[0] != (RootWorktreeBranch{list.HeadRef, oid}) {
		t.Fatalf("list: %+v, %v", list, err)
	}
	return RootWorktreeCreate{ID: session.NewID(), ProjectRoot: list.ProjectRoot, ProjectToken: list.ProjectToken,
		BaseRef: list.HeadRef, BaseOID: oid, Name: "Test  A!"}
}

func createRootWorktree(t *testing.T, c *Core, req RootWorktreeCreate) session.RootWorktree {
	t.Helper()
	m, err := c.CreateRootWorktree(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != req.ID || m.BaseOID != req.BaseOID || m.BaseRef != req.BaseRef || m.Status != session.RootWorktreeActive ||
		m.ProjectKey != workspaceKey(m.ProjectID) || m.DirectoryID == m.ProjectID {
		t.Fatalf("creation receipt: %+v", m)
	}
	return m
}

func rootWorktreeIdle(context.Context, session.RootWorktree) (bool, error) { return false, nil }

func TestRootWorktreeCleanExpiredAndResumeDelete(t *testing.T) {
	for _, mode := range []string{"expiry", "staged", "receipt"} {
		t.Run(mode, func(t *testing.T) {
			config, ctx := t.TempDir(), t.Context()
			log := historyDiskLog(t, config)
			var backend treeLog = log
			if mode != "expiry" {
				hook := interruptedDeleteLog{log, make(chan struct{}), make(chan struct{})}
				close(hook.resume)
				backend = hook
			}
			c := startTestCore(t, config, newTestListener(), backend, nil)
			c.worktreeTests.systemDirectories = worktreeTestDirectories
			m := createRootWorktree(t, c, rootWorktreeRequest(t, c))
			store, p, run := archivedDeleteFixture(t, config, m.Directory, log)
			events := readTree(t, log, p.TreeID)
			archived, err := time.Parse(time.RFC3339Nano, events[len(events)-1].At)
			if err != nil {
				t.Fatal(err)
			}
			key := session.CheckpointKey{TreeID: p.TreeID, RunID: run, StartSeq: 1}
			snapshot := finishCheckpoint(t, beginCheckpoint(t, c, m.Directory, key))
			node := key
			node.NodeID, node.AttemptNo = "planet", 1
			native := t.TempDir()
			cp := beginCheckpoint(t, c, native, node)
			checkpointNativeCall(t, cp.WithNative(ctx), tools.New(), native, "write", `{"path":"user-file","content":"keep"}`)
			finishCheckpoint(t, cp)
			git := func(args ...string) string { return worktreeFixtureGit(t, m.ProjectRoot, args...) }
			other := checkpointRef(checkpointKey(session.NewID(), 1))
			git("update-ref", other, m.BaseOID)
			if mode != "expiry" {
				requireCode(t, c.DeleteRoot(ctx, p), errDeleteIncomplete)
			}
			if err := c.CleanRootWorktree(ctx, m.ID, rootWorktreeIdle); err != nil {
				t.Fatal(err)
			}
			if _, err := c.ResolveRootWorktree(ctx, m.ID); !errors.Is(err, ErrRootWorktreeCleaned) {
				t.Fatalf("cleaned root became writable: %v", err)
			}
			due := archived.Add(14 * 24 * time.Hour)
			switch mode {
			case "expiry":
				c.cleanExpiredRoots(due.AddDate(1, 0, 0))
				if _, err := log.FirstEvent(ctx, p.TreeID); err != nil {
					t.Fatalf("archived worktree expired without confirmation: %v", err)
				}
				if err := c.SetRootArchived(ctx, localipc.SetRootArchivedParams{Workspace: m.Directory, TreeID: p.TreeID, BaseHeadSeq: p.BaseHeadSeq}); !errors.Is(err, errInvalidWorkspace) {
					t.Fatalf("wrote cleaned history: %v", err)
				}
				// A different common directory at the same project path must
				// block even the initial move out of the live namespace.
				if err := os.Rename(m.CommonDir, m.CommonDir+".original"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(m.CommonDir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := c.DeleteRoot(ctx, p); err == nil {
					t.Fatal("repository drift permitted delete")
				}
				if _, err := log.FirstEvent(ctx, p.TreeID); err != nil {
					t.Fatalf("moved on repository identity drift: %v", err)
				}
				if err := os.Remove(m.CommonDir); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(m.CommonDir+".original", m.CommonDir); err != nil {
					t.Fatal(err)
				}
			case "receipt":
				row, err := log.GetDeletingTree(ctx, p.TreeID)
				if err != nil {
					t.Fatal(err)
				}
				if err := log.CheckpointFull(ctx); err != nil {
					t.Fatal(err)
				}
				if err := log.CleanupCopies(ctx, row, nil, c.checkDeleteWorkspace); err != nil {
					t.Fatal(err)
				}
			}
			if got := git("rev-parse", checkpointRef(key)); got != snapshot.AfterOID {
				t.Fatalf("ref changed before cleanup: %s", got)
			}
			if mode == "expiry" {
				requireCode(t, c.DeleteRoot(ctx, p), errNotFound)
				if _, err := store.Get(ctx, p.TreeID); err != nil {
					t.Fatalf("retained native session: %v", err)
				}
				if slots, err := c.checkpointStore().List(p.TreeID); err != nil || len(slots) == 0 {
					t.Fatalf("retained checkpoints: %+v, %v", slots, err)
				}
				return
			}
			if mode == "receipt" {
				if err := c.DeleteRoot(ctx, p); err != nil {
					t.Fatalf("explicit deletion: %v", err)
				}
			} else {
				c.cleanExpiredRoots(due)
			}
			if _, err := log.FirstEvent(ctx, p.TreeID); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("tree survived cleanup: %v", err)
			}
			if receipts, err := log.DeletingTrees(ctx, nil, 16); err != nil || len(receipts) != 0 {
				t.Fatalf("unfinished receipt: %+v, %v", receipts, err)
			}
			if _, err := store.Get(ctx, p.TreeID); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("native session survived cleanup: %v", err)
			}
			if slots, err := c.checkpointStore().List(p.TreeID); err != nil || len(slots) != 0 {
				t.Fatalf("snapshots survived cleanup: %+v, %v", slots, err)
			}
			if git("for-each-ref", "refs/starscode/checkpoints/"+p.TreeID+"/") != "" ||
				git("rev-parse", other) != m.BaseOID || git("rev-parse", "refs/heads/"+m.Branch) != m.BaseOID ||
				checkpointRead(t, filepath.Join(native, "user-file")) != "keep" {
				t.Fatal("incorrect checkpoint cleanup scope")
			}
		})
	}
}

func TestRootWorktreeBranchSelectionAndIdentity(t *testing.T) {
	c, ctx := rootWorktreeCore(t), t.Context()
	empty := t.TempDir()
	if _, err := c.ListRootWorktreeBranches(ctx, empty); !errors.Is(err, errNotGitRoot) {
		t.Fatalf("non-Git directory: %v", err)
	}
	worktreeFixtureGit(t, empty, "init", "-q", "--template=", "-b", "fixture")
	if _, err := c.ListRootWorktreeBranches(ctx, empty); err == nil || !strings.Contains(err.Error(), "no local branches") {
		t.Fatalf("empty repository: %v", err)
	}

	req := rootWorktreeRequest(t, c)
	project := req.ProjectRoot
	bad := req
	bad.BaseRef = "refs/heads/missing"
	if _, err := c.CreateRootWorktree(ctx, bad); !errors.Is(err, ErrRootWorktreeBaseChanged) {
		t.Fatalf("missing branch: %v", err)
	}
	bad = req
	bad.ProjectRoot = project + string(filepath.Separator) + "child" + string(filepath.Separator) + ".."
	if _, err := c.CreateRootWorktree(ctx, bad); err == nil {
		t.Fatal("accepted parent traversal")
	}
	nested := filepath.Join(project, "child")
	worktreeFixtureRepo(t, nested, nil)
	if _, err := c.ListRootWorktreeBranches(ctx, nested); err == nil {
		t.Fatal("accepted repository nested in another checkout")
	}
	worktreeFixtureGit(t, project, "update-ref", "refs/heads/other", req.BaseOID)
	worktreeFixtureGit(t, project, "update-ref", "refs/remotes/origin/other", req.BaseOID)
	worktreeFixtureGit(t, project, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/other")
	tree := worktreeFixtureGit(t, project, "rev-parse", "HEAD^{tree}")
	advanced := worktreeFixtureGit(t, project, "commit-tree", tree, "-p", req.BaseOID, "-m", "advance")
	worktreeFixtureGit(t, project, "update-ref", "HEAD", advanced)
	if _, err := c.CreateRootWorktree(ctx, req); !errors.Is(err, ErrRootWorktreeBaseChanged) {
		t.Fatalf("stale branch selection: %v", err)
	}
	list, err := c.ListRootWorktreeBranches(ctx, project)
	if err != nil || list.HeadOID != advanced || list.DefaultRef != "refs/heads/other" || len(list.Branches) != 2 {
		t.Fatalf("local vs default branch: %+v, %v", list, err)
	}
	req.BaseRef = list.DefaultRef
	// Simulate movement after validation, immediately before Git starts.
	// The new checkout must still use the full OID from the selection.
	c.worktreeTests.command = func(cmd *exec.Cmd) {
		if slices.Contains(cmd.Args, "add") {
			worktreeFixtureGit(t, project, "update-ref", req.BaseRef, advanced)
		}
	}
	m := createRootWorktree(t, c, req)
	c.worktreeTests.command = nil
	if got := worktreeFixtureGit(t, project, "rev-parse", req.BaseRef); got != advanced {
		t.Fatal("branch did not advance during checkout")
	}
	if got := worktreeFixtureGit(t, m.Directory, "rev-parse", "HEAD"); got != req.BaseOID {
		t.Fatalf("used HEAD instead of selected branch: %q", got)
	}
	if _, err := c.ListRootWorktreeBranches(ctx, m.Directory); err == nil {
		t.Fatal("accepted a linked checkout as a project")
	}

	// Keep the project directory and identical commit IDs, replace only .git.
	req = rootWorktreeRequest(t, c)
	if err := os.Rename(filepath.Join(req.ProjectRoot, ".git"), filepath.Join(req.ProjectRoot, "previous-git")); err != nil {
		t.Fatal(err)
	}
	other := rootWorktreeRequest(t, c)
	if err := os.Rename(filepath.Join(other.ProjectRoot, ".git"), filepath.Join(req.ProjectRoot, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateRootWorktree(ctx, req); !errors.Is(err, ErrRootWorktreeIdentity) {
		t.Fatalf("cross-repository substitution: %v", err)
	}
}

func TestRootWorktreeConcurrentNamesAndReplay(t *testing.T) {
	c := rootWorktreeCore(t)
	req := rootWorktreeRequest(t, c)
	worktreeFixtureGit(t, req.ProjectRoot, "update-ref", "refs/heads/starscode/test-a", req.BaseOID)
	worktreeFixtureGit(t, req.ProjectRoot, "update-ref", "refs/heads/starscode/test-a-2/child", req.BaseOID)
	hook := filepath.Join(req.ProjectRoot, ".git", "hooks", "post-checkout")
	writeWorktreeFixture(t, hook, "#!/bin/sh\necho invoked > hook-ran\n")
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	other := req
	other.ID = session.NewID()
	requests := []RootWorktreeCreate{req, other, req}
	results := make([]session.RootWorktree, len(requests))
	var wg sync.WaitGroup
	for i, r := range requests {
		wg.Go(func() {
			m, err := c.CreateRootWorktree(t.Context(), r)
			if err != nil {
				t.Errorf("concurrent creation: %v", err)
			}
			results[i] = m
		})
	}
	wg.Wait()
	a, b := results[0], results[1]
	branches := []string{a.Branch, b.Branch}
	slices.Sort(branches)
	if a != results[2] || a.Directory == b.Directory || a.DirectoryID == b.DirectoryID || a.RegistrationID == b.RegistrationID ||
		!slices.Equal(branches, []string{"starscode/test-a-3", "starscode/test-a-4"}) {
		t.Fatalf("colliding creation receipts: %+v", results)
	}
	for _, m := range []session.RootWorktree{a, b} {
		if _, err := os.Stat(filepath.Join(m.Directory, "hook-ran")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("checkout hook ran: %v", err)
		}
		if got := worktreeFixtureGit(t, m.Directory, "branch", "--show-current"); got != m.Branch {
			t.Fatalf("wrong branch: %q", got)
		}
	}
	if got := worktreeFixtureGit(t, req.ProjectRoot, "rev-parse", "refs/heads/starscode/test-a"); got != req.BaseOID {
		t.Fatal("existing branch was overwritten")
	}
	req.Name = "different"
	if _, err := c.CreateRootWorktree(t.Context(), req); err == nil {
		t.Fatal("accepted an ID reused for a different request")
	}
	if items, err := c.RootWorktrees().List(a.ProjectKey); err != nil || len(items) != 2 {
		t.Fatalf("lost concurrent registration: %+v, %v", items, err)
	}
}

func TestRootWorktreeIndexStream(t *testing.T) {
	var index rootWorktreeIndex
	for _, part := range []string{"H a", "\nname\x00H ", strings.Repeat("large\x00H record", diffFileLimit/12), "\x00"} {
		_, _ = index.Write([]byte(part))
	}
	if index.hidden || index.inRecord {
		t.Fatal("ordinary entries spanning output chunks were blocked")
	}
	_, _ = index.Write([]byte("S skipped\x00"))
	if !index.hidden {
		t.Fatal("missed skip-worktree entry")
	}
}

func TestRootWorktreeBaselineAndClean(t *testing.T) {
	c, ctx := rootWorktreeCore(t), t.Context()
	req := rootWorktreeRequest(t, c)
	m := createRootWorktree(t, c, req)
	if m.Branch != "starscode/test-a" {
		t.Fatalf("branch: %q", m.Branch)
	}
	file := func(name string) string { return filepath.Join(m.Directory, name) }
	writeWorktreeFixture(t, filepath.Join(req.ProjectRoot, "source-only"), "source branch advanced\n")
	worktreeFixtureCommit(t, req.ProjectRoot, "source advanced", req.BaseOID)
	writeWorktreeFixture(t, file("committed"), "committed\n")
	head := worktreeFixtureCommit(t, m.Directory, "worktree advanced", req.BaseOID)
	if replay := createRootWorktree(t, c, req); replay != m {
		t.Fatalf("replay after source movement: %+v", replay)
	}
	writeWorktreeFixture(t, file("file"), "disk edit\n")
	writeWorktreeFixture(t, file("new"), "new on disk\n")
	page, err := c.ComputeRootWorktreeDiff(ctx, m.ID, CheckpointDiffQuery{})
	var names []string
	for _, entry := range page.Entries {
		names = append(names, entry.Path)
	}
	if err != nil || !slices.Equal(names, []string{"committed", "file", "new"}) {
		t.Fatalf("baseline includes wrong paths: %+v, %v", page, err)
	}
	page, err = c.ComputeRootWorktreeDiff(ctx, m.ID, CheckpointDiffQuery{EntryID: page.Entries[1].EntryID})
	if err != nil || page.Preview == nil || !strings.Contains(page.Preview.Text, "-pinned\n+disk edit\n") {
		t.Fatalf("baseline preview: %+v, %v", page, err)
	}
	refuse := func(reason string, active RootWorktreeActiveCheck, want error) {
		t.Helper()
		if err := c.CleanRootWorktree(ctx, m.ID, active); !errors.Is(err, want) {
			t.Fatalf("%s: %v", reason, err)
		}
		if receipt, err := c.RootWorktrees().Load(m.ID); err != nil || receipt != m {
			t.Fatalf("%s changed receipt: %+v, %v", reason, receipt, err)
		}
	}
	refuse("untracked", rootWorktreeIdle, ErrRootWorktreeDirty)
	if err := os.Remove(file("new")); err != nil {
		t.Fatal(err)
	}
	refuse("modified", rootWorktreeIdle, ErrRootWorktreeDirty)
	worktreeFixtureGit(t, m.Directory, "update-index", "--assume-unchanged", "file")
	refuse("hidden local edit", rootWorktreeIdle, ErrRootWorktreeDirty)
	worktreeFixtureGit(t, m.Directory, "update-index", "--no-assume-unchanged", "file")
	writeWorktreeFixture(t, file("file"), "pinned\n")
	writeWorktreeFixture(t, file("new"), "untracked only")
	refuse("untracked only", rootWorktreeIdle, ErrRootWorktreeDirty)
	if err := os.Remove(file("new")); err != nil {
		t.Fatal(err)
	}
	writeWorktreeFixture(t, file("user.local"), "ignored build output")
	refuse("no check", nil, ErrRootWorktreeBusy)
	refuse("active", func(_ context.Context, got session.RootWorktree) (bool, error) {
		return got.DirectoryID == m.DirectoryID, nil
	}, ErrRootWorktreeBusy)
	refuse("unknown lease", func(context.Context, session.RootWorktree) (bool, error) {
		return false, context.DeadlineExceeded
	}, context.DeadlineExceeded)
	worktreeFixtureGit(t, m.ProjectRoot, "worktree", "lock", m.Directory)
	if err := c.CleanRootWorktree(ctx, m.ID, rootWorktreeIdle); err == nil {
		t.Fatal("forced removal of a locked worktree")
	}
	worktreeFixtureGit(t, m.ProjectRoot, "worktree", "unlock", m.Directory)
	if err := c.CleanRootWorktree(ctx, m.ID, rootWorktreeIdle); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{m.Directory, m.RegistrationDir} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cleanup did not remove %s: %v", path, err)
		}
	}
	if got := worktreeFixtureGit(t, m.ProjectRoot, "rev-parse", "refs/heads/"+m.Branch); got != head {
		t.Fatalf("lost committed work: %q", got)
	}
	m.Status = session.RootWorktreeCleaned
	if got, err := c.RootWorktrees().ByDirectory(m.Directory); err != nil || got != m {
		t.Fatalf("cleaned metadata: %+v, %v", got, err)
	}
	if _, err := c.ResolveRootWorktree(ctx, m.ID); !errors.Is(err, ErrRootWorktreeCleaned) {
		t.Fatalf("resumed cleaned workspace: %v", err)
	}
	if _, err := c.CreateRootWorktree(ctx, req); !errors.Is(err, ErrRootWorktreeCleaned) {
		t.Fatalf("recreated cleaned workspace: %v", err)
	}
}

func TestRootWorktreeRejectsReplacement(t *testing.T) {
	c, ctx := rootWorktreeCore(t), t.Context()
	req := rootWorktreeRequest(t, c)
	m := createRootWorktree(t, c, req)
	reject := func() {
		t.Helper()
		if _, err := c.ComputeRootWorktreeDiff(ctx, m.ID, CheckpointDiffQuery{}); !errors.Is(err, ErrRootWorktreeIdentity) {
			t.Fatalf("diff after replacement: %v", err)
		}
		if err := c.CleanRootWorktree(ctx, m.ID, rootWorktreeIdle); !errors.Is(err, ErrRootWorktreeIdentity) {
			t.Fatalf("cleanup after replacement: %v", err)
		}
		if got, err := c.RootWorktrees().Load(m.ID); err != nil || got != m {
			t.Fatalf("replacement changed receipt: %+v, %v", got, err)
		}
	}
	// Copy all registration files verbatim. Only the directory ID changes.
	old := m.RegistrationDir + "-original"
	if err := os.Rename(m.RegistrationDir, old); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(m.RegistrationDir, os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	reject()
	if err := os.Rename(m.RegistrationDir, old+"-copy"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, m.RegistrationDir); err != nil {
		t.Fatal(err)
	}
	other := createRootWorktree(t, c, rootWorktreeRequest(t, c))
	entry := filepath.Join(m.Directory, ".git")
	original := worktreeFile(t, entry)
	writeWorktreeFixture(t, entry, worktreeFile(t, filepath.Join(other.Directory, ".git")))
	reject()
	writeWorktreeFixture(t, entry, original)
	back := filepath.Join(m.RegistrationDir, "gitdir")
	backlink := worktreeFile(t, back)
	writeWorktreeFixture(t, back, filepath.Join(other.Directory, ".git")+"\n")
	reject()
	writeWorktreeFixture(t, back, backlink)
	if got, err := c.ResolveRootWorktree(ctx, m.ID); err != nil || got != m {
		t.Fatalf("original binding failed after restoring links: %+v, %v", got, err)
	}
	if err := os.Rename(m.Directory, m.Directory+"-original"); err != nil {
		t.Fatal(err)
	}
	worktreeFixtureRepo(t, m.Directory, map[string]string{"foreign": "unrelated project"})
	reject()
	if worktreeFile(t, filepath.Join(m.Directory, "foreign")) != "unrelated project" {
		t.Fatal("foreign repository modified")
	}
}

func TestRootWorktreeEphemeralAndFilters(t *testing.T) {
	c := rootWorktreeCore(t)
	req := rootWorktreeRequest(t, c)
	config := t.TempDir()
	e := &Core{configDir: config, ephemeral: true}
	if _, err := e.CreateRootWorktree(t.Context(), req); !errors.Is(err, session.ErrRootWorktreeUnavailable) {
		t.Fatalf("ephemeral creation: %v", err)
	}
	if _, err := e.ListRootWorktreeBranches(t.Context(), req.ProjectRoot); !errors.Is(err, session.ErrRootWorktreeUnavailable) {
		t.Fatalf("ephemeral branch query: %v", err)
	}
	if err := e.CleanRootWorktree(t.Context(), req.ID, rootWorktreeIdle); !errors.Is(err, session.ErrRootWorktreeUnavailable) {
		t.Fatalf("ephemeral cleanup: %v", err)
	}
	if entries, err := os.ReadDir(config); err != nil || len(entries) != 0 {
		t.Fatalf("ephemeral files: %+v, %v", entries, err)
	}
	worktreeFixtureGit(t, req.ProjectRoot, "config", "filter.external.smudge", "echo unexpected")
	if _, err := c.CreateRootWorktree(t.Context(), req); !errors.Is(err, errUnsafeRepository) {
		t.Fatalf("accepted external checkout filter: %v", err)
	}
	if _, err := os.Stat(filepath.Join(req.ProjectRoot, ".git", "worktrees")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected checkout: %v", err)
	}
}
