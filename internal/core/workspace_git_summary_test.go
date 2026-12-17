package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestWorkspaceGitSummaryReadOnly(t *testing.T) {
	c := startTestCore(t, t.TempDir(), newTestListener(), nil, nil)
	root := t.TempDir()
	read := func() localipc.WorkspaceGitSummaryPage {
		t.Helper()
		index := filepath.Join(root, ".git", "index")
		before, err := os.ReadFile(index)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		got, err := c.WorkspaceGitSummary(t.Context(), localipc.WorkspaceGitSummaryParams{Workspace: root})
		if err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(index)
		if !bytes.Equal(before, after) || (before == nil) != errors.Is(err, os.ErrNotExist) {
			t.Fatal("summary changed index")
		}
		return got.WorkspaceGitSummary
	}
	worktreeFixtureGit(t, root, "init", "-q", "--template=", "-b", "fixture")
	if s := read(); s.HeadState != "unborn" || s.Incomplete || s.ShortSHA != "" || s.Additions != 0 {
		t.Fatalf("empty: %+v", s)
	}
	path := filepath.Join(root, "a")
	writeWorktreeFixture(t, path, "one\ntwo\n")
	worktreeFixtureGit(t, root, "add", "a")
	if s := read(); s.HeadState != "unborn" || s.Incomplete || s.Additions != 2 || s.Deletions != 0 {
		t.Fatalf("initial index: %+v", s)
	}
	writeWorktreeFixture(t, filepath.Join(root, ".gitignore"), "child/\n")
	head := worktreeFixtureCommit(t, root, "base")
	writeWorktreeFixture(t, path, "one\nintermediate\n")
	worktreeFixtureGit(t, root, "add", "a")
	writeWorktreeFixture(t, path, "one\nfinal\nextra\n")
	writeWorktreeFixture(t, filepath.Join(root, "loose"), "untracked\n")
	child := filepath.Join(root, "child")
	childHead := worktreeFixtureRepo(t, child, map[string]string{"tracked": "base\n"})
	writeWorktreeFixture(t, filepath.Join(child, "tracked"), "base\nchild\n")
	writeWorktreeFixture(t, filepath.Join(child, "other"), "untracked\n")
	s := read()
	if s.Incomplete || s.HeadState != "branch" || s.Branch != "fixture" || s.ShortSHA != head[:12] || s.Additions != 2 || s.Deletions != 1 || s.UntrackedCount != 1 || len(s.Subrepos) != 1 {
		t.Fatalf("parent: %+v", s)
	}
	if sub := s.Subrepos[0]; sub.Path != "child" || sub.ShortSHA != childHead[:12] || sub.Additions != 1 || sub.Deletions != 0 || sub.UntrackedCount != 1 || sub.Incomplete {
		t.Fatalf("ignored child: %+v", sub)
	}
	worktreeFixtureGit(t, root, "update-ref", "--no-deref", "HEAD", head)
	writeWorktreeFixture(t, path, "binary\x00data")
	s = read()
	if s.HeadState != "detached" || s.Branch != "" || s.ShortSHA != head[:12] || !s.Incomplete || !slices.Contains(s.IncompleteReasons, "binary") {
		t.Fatalf("detached: %+v", s)
	}
}

func TestWorkspaceGitSummaryBoundaries(t *testing.T) {
	c := startTestCore(t, t.TempDir(), newTestListener(), nil, nil)
	root := t.TempDir()
	worktreeFixtureRepo(t, root, map[string]string{"sub/file": "ok"})
	check := func(dir string, code localipc.CommandError) {
		t.Helper()
		_, err := c.WorkspaceGitSummary(t.Context(), localipc.WorkspaceGitSummaryParams{Workspace: dir})
		requireCode(t, err, code)
	}
	check(filepath.Join(root, "sub"), errNotGitRoot)
	other := t.TempDir()
	worktreeFixtureRepo(t, other, map[string]string{"secret": "private"})
	alias := filepath.Join(root, "link")
	linkDirectory(t, other, alias)
	check(alias, errInvalidWorkspace)
	foreign := filepath.Join(root, "redirect")
	writeWorktreeFixture(t, filepath.Join(foreign, ".git"), "gitdir: "+filepath.ToSlash(filepath.Join(other, ".git"))+"\n")
	check(foreign, errUnsafeRepository)
	r, err := c.WorkspaceGitSummary(t.Context(), localipc.WorkspaceGitSummaryParams{Workspace: root})
	if s := r.WorkspaceGitSummary; err != nil || len(s.Subrepos) != 0 || !s.Incomplete || !slices.Contains(s.IncompleteReasons, "unreadable") {
		t.Fatalf("unsafe child: %+v, %v", s, err)
	}
}

func TestGitSummaryConflictAndTruncation(t *testing.T) {
	raw := "# branch.oid " + strings.Repeat("a", 40) + "\x00# branch.head main\x00u UU N... 100644 100644 100644 100644 a b c file\x00"
	var s localipc.GitSummary
	if _, err := parseGitStatus(t.Context(), t.TempDir(), []byte(raw), false, &s); err != nil || !s.Incomplete || !slices.Equal(s.IncompleteReasons, []string{"conflicts"}) {
		t.Fatalf("conflict: %+v, %v", s, err)
	}
	s = localipc.GitSummary{}
	if err := parseGitNumstat(t.Context(), []byte("3\t2\tfile\x009\t1\tpart"), true, &s); err != nil || s.Additions != 3 || s.Deletions != 2 || !s.Incomplete || !slices.Equal(s.IncompleteReasons, []string{"truncated"}) {
		t.Fatalf("truncated: %+v, %v", s, err)
	}
}
