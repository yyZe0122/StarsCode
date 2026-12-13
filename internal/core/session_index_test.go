package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestSessionIndexCountsAllRootsAndWorkspaces(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	linkDirectory(t, dir, alias)
	log := &listRootsReadOnlyLog{latestRootLog: &latestRootLog{TreeLog: historyDiskLog(t, config)}}
	c := startTestCore(t, config, newTestListener(), log, func(context.Context, string, string, agent.OpenOptions) (workspaceEngine, error) {
		t.Fatal("index opened an Engine")
		return nil, nil
	})
	if groups, partial, err := c.indexWorkspaces(t.Context()); err != nil || partial || len(groups) != 0 {
		t.Fatalf("empty index: %v, %t, %v", groups, partial, err)
	}
	requireOnlyDiagnosticStorage(t, config)

	store := historyDiskLog(t, config)
	firstID := session.NewID()
	first := rootViewRecordedStart(t, dir, firstID)
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(first.WorkspaceID)))
	body, err := session.NewTreeInput(firstID, first.RunID, firstID, 1, "private root input")
	if err != nil {
		t.Fatal(err)
	}
	first.InputVersion, first.Input = inputVersion, inputWithBody(inputUser, inputRecorded, body)
	raw, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendEvent(session.WithTreeInput(t.Context(), body), firstID, 0, runStarted, raw); err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{firstID: true}
	for range 50 {
		id := session.NewID()
		ids[id] = true
		row := latestRootStart(t, dir)
		row.Workspace = alias
		appendSelectionTestRow(t, store, id, 0, runStarted, row)
		appendSelectionTestRow(t, store, session.NewID(), 0, runStarted, latestRootStart(t, t.TempDir()))
	}
	last, err := store.AppendEvent(t.Context(), firstID, 1, runFinished, fmt.Appendf(nil, `{"run_id":%q,"state":"completed"}`, first.RunID))
	if err != nil {
		t.Fatal(err)
	}
	groups, partial, err := c.indexWorkspaces(t.Context())
	if err != nil || partial || len(groups) != 51 {
		t.Fatalf("workspace count=%d partial=%t err=%v", len(groups), partial, err)
	}
	group := groups[key]
	if group.path != first.Workspace || group.treeCount != 51 || group.updatedAt.Format(time.RFC3339Nano) != last.At {
		t.Fatalf("workspace = %+v, want %q with 51 roots updated at %s", group, first.Workspace, last.At)
	}
	trees, partial, err := c.indexSessions(t.Context(), alias)
	if err != nil || partial || len(trees) != 51 {
		t.Fatalf("session count=%d partial=%t err=%v", len(trees), partial, err)
	}
	for _, tree := range trees {
		if !ids[tree.TreeID] {
			t.Fatalf("foreign or repeated tree %s", tree.TreeID)
		}
		delete(ids, tree.TreeID)
		if tree.TreeID == firstID {
			if tree.headSeq != 2 || tree.UpdatedAt.Format(time.RFC3339Nano) != last.At ||
				tree.input == nil || tree.input.body != nil || tree.input.Ref == nil || *tree.input.Ref != body.Ref() {
				t.Fatalf("wrong first input or committed head: %+v", tree)
			}
		} else if tree.headSeq != 1 || tree.input != nil {
			t.Fatalf("unexpected metadata on single-row tree: %+v", tree)
		}
	}
	if c.snapshot != nil || len(c.trees) != 0 || len(c.workspaces) != 0 ||
		log.replay.Load() != 0 || log.appends.Load() != 0 {
		t.Fatal("query loaded runtime state, replayed, confirmed or wrote to the store")
	}
}

func TestSessionIndexRejectsStaleIdentityAndForeignInput(t *testing.T) {
	log := session.NewMemoryTreeLog()
	c := startTestCore(t, t.TempDir(), newTestListener(), log, nil)
	parent := t.TempDir()
	dir, moved := filepath.Join(parent, "work"), filepath.Join(parent, "moved")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := latestRootStart(t, dir)
	appendSelectionTestRow(t, log, session.NewID(), 0, runStarted, stale)
	appendSelectionTestRow(t, log, session.NewID(), 0, taskAdmitted, stale)
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	requireExcluded := func() {
		t.Helper()
		if groups, partial, err := c.indexWorkspaces(t.Context()); err != nil || partial || len(groups) != 0 {
			t.Fatalf("stale root: %+v, %t, %v", groups, partial, err)
		}
	}
	requireExcluded()
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	requireExcluded()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	requireExcluded()
	if _, _, err := c.indexSessions(t.Context(), "relative"); !errors.Is(err, errInvalidWorkspace) {
		t.Fatalf("relative workspace: %v", err)
	}

	// The reference is self-consistent, but belongs to a different tree.
	bad, _ := treeInputFixture(t, session.NewID(), 1)
	bad.Selection = recordedRuleSelection("aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee", driver.AllEffects)
	bad.Selection.Driver = "codex"
	appendSelectionTestRow(t, log, session.NewID(), 0, runStarted, bad)
	if groups, partial, err := c.indexWorkspaces(t.Context()); !errors.Is(err, errStorage) || partial || groups != nil {
		t.Fatalf("foreign input accepted: %v, %t, %v", groups, partial, err)
	}
	valid := session.NewID()
	row := latestRootStart(t, dir)
	appendSelectionTestRow(t, log, valid, 0, runStarted, row)
	groups, partial, err := c.indexWorkspaces(t.Context())
	if err != nil || !partial || len(groups) != 1 || groups[workspaceKey(row.WorkspaceID)].treeCount != 1 {
		t.Fatalf("healthy plus corrupt: %+v, %t, %v", groups, partial, err)
	}
	trees, partial, err := c.indexSessions(t.Context(), dir)
	if err != nil || !partial || len(trees) != 1 || trees[0].TreeID != valid {
		t.Fatalf("recreated directory sessions: %+v, %t, %v", trees, partial, err)
	}
	if trees, partial, err := c.indexSessions(t.Context(), moved); err != nil || !partial || len(trees) != 0 {
		t.Fatalf("moved directory sessions: %+v, %t, %v", trees, partial, err)
	}
}

func TestSessionIndexEphemeralIsolation(t *testing.T) {
	config, workspace := t.TempDir(), t.TempDir()
	disk := historyDiskLog(t, config)
	appendSelectionTestRow(t, disk, session.NewID(), 0, runStarted, latestRootStart(t, workspace))
	c, pipe, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer pipe.Close()
	if groups, partial, err := c.indexWorkspaces(t.Context()); err != nil || partial || len(groups) != 0 {
		t.Fatalf("ephemeral index saw disk: %v, %t, %v", groups, partial, err)
	}
	id := session.NewID()
	appendSelectionTestRow(t, c.log.(*session.TreeLog), id, 0, runStarted, latestRootStart(t, workspace))
	trees, partial, err := c.indexSessions(t.Context(), workspace)
	if err != nil || partial || len(trees) != 1 || trees[0].TreeID != id {
		t.Fatalf("ephemeral sessions: %+v, %t, %v", trees, partial, err)
	}
	if files, err := os.ReadDir(filepath.Join(config, "platform", "v2", "trees")); err != nil || len(files) != 1 || files[0].Name() == id {
		t.Fatalf("ephemeral index changed disk: %v, %v", files, err)
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	cause := errors.New("stop the index query")
	cancel(cause)
	if groups, partial, err := c.indexWorkspaces(ctx); !errors.Is(err, cause) || partial || groups != nil {
		t.Fatalf("canceled query: %v, %t, %v", groups, partial, err)
	}
}
