package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type ownershipProbe struct {
	*session.SQLiteStore
	lookups int
	partial bool
	replays map[string]int
}

func (p *ownershipProbe) NativeOwner(ctx context.Context, id string) (string, error) {
	p.lookups++
	if p.partial {
		return "", errStorage
	}
	return p.SQLiteStore.NativeOwner(ctx, id)
}

func (p *ownershipProbe) WalkCommitted(ctx context.Context, id string, after int64, visit func(session.TreeEvent) error) error {
	if after == 0 {
		p.replays[id]++
	}
	return p.SQLiteStore.WalkCommitted(ctx, id, after, visit)
}

// Keep a hot projection of the same committed records a peer will replay.
func ownershipJournal(t *testing.T, log *session.SQLiteStore, id string) (*treeState, func(string, any)) {
	t.Helper()
	s := emptyTree(id)
	return s, func(typ string, record any) {
		t.Helper()
		view, err := s.project(s.view.Seq+1, record, publishedV2DriverRules)
		if err != nil {
			t.Fatalf("project %s: %v", typ, err)
		}
		appendSelectionTestRow(t, log, id, s.view.Seq, typ, record)
		s.apply(view, record, publishedV2DriverRules)
	}
}

func requireNativeDeleteRefs(t *testing.T, c *Core, s *treeState, want ...session.NativeDeleteRef) {
	t.Helper()
	got, err := c.nativeDeleteRefs(t.Context(), s)
	if err != nil || len(got) != len(want) {
		t.Fatalf("refs = %+v, %v, want %+v", got, err, want)
	}
	for _, ref := range want {
		if !slices.Contains(got, ref) {
			t.Fatalf("missing %+v in %+v", ref, got)
		}
	}
	if c.snapshot != nil || len(c.trees) != 0 || len(c.workspaces) != 0 {
		t.Fatal("ownership scan changed Core state")
	}
}

func rejectNativeDeleteRefs(t *testing.T, c *Core, s *treeState) {
	t.Helper()
	if refs, err := c.nativeDeleteRefs(t.Context(), s); refs != nil || err != errStorage {
		t.Fatalf("expected storage_error with no candidates, got %+v, %v", refs, err)
	}
}

func TestNativeDeleteRefsHandoffs(t *testing.T) {
	config, dir, tree := t.TempDir(), t.TempDir(), session.NewID()
	log := historyDiskLog(t, config)
	probe := &ownershipProbe{SQLiteStore: log, replays: make(map[string]int)}
	c := &Core{configDir: config, log: probe, history: publishedV2DriverRules, instance: session.NewID()}
	s, add := ownershipJournal(t, log, tree)
	payload, err := driver.NewHandoff("synthetic handoff")
	if err != nil {
		t.Fatal(err)
	}
	attempt := session.NewID()
	for i, backend := range []string{driver.NativeID, "codex", driver.NativeID} {
		start := acpJournalStart(t, config, dir, tree, backend)
		start.InstanceID, start.Selection.Role = c.instance, "reviewer"
		finish := finishRecord{RunID: start.RunID, State: completed}
		if i == 2 {
			start.Selection.BackendRef = attempt
			finish.State, finish.Error = failed, handoffTurnFailed
		}
		if i > 0 {
			start.Selection.Permission &= s.selection.Permission
			start.Handoff = new(c.prepareHandoffRecord(s, driver.Selection(start.Selection), payload))
		}
		seq := s.view.Seq + 1
		add(runStarted, start)
		add(taskState, taskStateRecord{RunID: start.RunID, TaskID: tree, Seq: seq, State: running})
		if i == 1 {
			add(handoffApplied, handoffReceiptRecord{RunID: start.RunID, TaskID: tree, StartSeq: seq,
				BackendRef: start.Selection.BackendRef, SHA256: payload.SHA256()})
			finish.ReclaimScope = proctree.Tree
		}
		add(runFinished, finish)
	}
	if s.selection.Driver != "codex" {
		t.Fatal("fixture must end on the official binding")
	}
	requireNativeDeleteRefs(t, c, s,
		session.NativeDeleteRef{ID: tree, Kind: "reviewer", Workspace: s.workspace, WorkspaceID: s.workspaceID},
		session.NativeDeleteRef{ID: attempt, Kind: "reviewer", Workspace: s.workspace, WorkspaceID: s.workspaceID})
	if probe.lookups != 2 || probe.replays[tree] != 0 {
		t.Fatal("current official binding bypassed historical Native ownership")
	}

	// An official reference can have exactly the same spelling as a Native ID.
	other := session.NewID()
	official, appendOfficial := ownershipJournal(t, log, other)
	acp := acpJournalStart(t, config, t.TempDir(), other, "acp")
	acp.Selection.BackendRef = attempt
	appendOfficial(runStarted, acp)
	appendOfficial(runFinished, finishRecord{RunID: acp.RunID, State: failed, ReclaimScope: proctree.Tree})
	requireNativeDeleteRefs(t, c, official)
	if probe.lookups != 2 || probe.replays[tree] != 0 || probe.replays[other] != 0 {
		t.Fatal("official-only tree triggered an ownership scan")
	}

	// The failed target is still claimed, even in the reverse scan from a
	// different workspace with that ID as its initial Native root.
	requireOwnerConflict(t, log, attempt)
	if b, err := log.GetBackendBinding(t.Context(), tree, driver.NativeID, "", attempt); err != nil || b.EffectiveSeq != 0 {
		t.Fatalf("unconfirmed handoff: %+v %v", b, err)
	}
}

func requireOwnerConflict(t *testing.T, log *session.SQLiteStore, id string) {
	t.Helper()
	raw, err := json.Marshal(rootViewRecordedStart(t, t.TempDir(), id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appendFixtureEvent(log, t.Context(), id, 0, runStarted, raw); !errors.Is(err, session.ErrNativeOwnerConflict) {
		t.Fatalf("shared Native ref admitted: %v", err)
	}
}

func TestNativeDeleteRefsWorktreeAndInheritedChild(t *testing.T) {
	config, _, _, err := resolveWorkspace(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ep, err := endpoint.Resolve(config)
	if err != nil {
		t.Fatal(err)
	}
	log := historyDiskLog(t, ep.ConfigDir())
	c := &Core{configDir: ep.ConfigDir(), log: log, history: publishedV2DriverRules}
	tree, owner, child, pending := session.NewID(), session.NewID(), session.NewID(), session.NewID()
	s, add := ownershipJournal(t, log, tree)
	root := acpJournalStart(t, config, t.TempDir(), tree, driver.NativeID)
	run := root.RunID
	add(runStarted, root)
	runningRoot := taskStateRecord{RunID: run, TaskID: tree, Seq: 1, State: running}
	add(taskState, runningRoot)
	task := taskAdmissionRecord{
		RunID: run, TaskID: owner, ParentID: tree, ParentSeq: 1, Depth: 1, Op: "create", Source: hostTask,
		Selection: recordedRuleSelection(owner, driver.FileWrite|driver.Task), SampledAt: utcTime(time.Now().UTC()),
		Remaining: *root.Budget, Budget: *root.Budget, WorktreeMode: isolateWorktree,
		Worktree: &worktreeBinding{Key: worktreeKey(tree, owner), RepoRoot: s.workspace, RepoID: s.workspaceID,
			CommonDir: filepath.Join(s.workspace, ".git"), CommonID: "unix:1:2", BaseCommit: strings.Repeat("a", 40)},
	}
	add(taskAdmitted, task)
	add(taskState, taskStateRecord{RunID: run, TaskID: tree, Seq: 1, State: waiting, Children: []int64{3}})
	add(worktreeAllocated, worktreeAllocationRecord{RunID: run, TaskID: owner, AdmissionSeq: 3, Key: task.Worktree.Key,
		OID: task.Worktree.BaseCommit, DirectoryID: "unix:1:3", RegistrationID: "unix:1:4"})
	add(driverOutput, outputRecord{RunID: run, AdmissionSeq: new(int64(3)), Selection: task.Selection, Rules: root.Rules,
		Event: driver.Event{Type: "task_start", TaskID: owner, Text: task.Selection.Role}})
	leaf := task
	leaf.TaskID, leaf.ParentID, leaf.ParentSeq, leaf.Depth = child, owner, 3, 2
	leaf.WorktreeMode, leaf.Worktree = inheritWorktree, nil
	leaf.Selection = recordedRuleSelection(child, driver.FileWrite)
	leaf.Selection.Role = "reviewer"
	add(taskAdmitted, leaf)
	add(taskState, taskStateRecord{RunID: run, TaskID: child, Seq: 7, State: failed})
	add(driverOutput, outputRecord{RunID: run, AdmissionSeq: new(int64(3)),
		Event: driver.Event{Type: "task_end", TaskID: owner, State: driver.TaskCompleted}})
	add(taskState, runningRoot)
	// A failed retry does not make the previously started owner optional.
	retry := task
	retry.Op, retry.Worktree = "resume", nil
	add(taskAdmitted, retry)
	add(taskState, taskStateRecord{RunID: run, TaskID: owner, Seq: 11, State: failed})
	task.TaskID, task.Selection.BackendRef = pending, pending
	task.Worktree.Key = worktreeKey(tree, pending)
	add(taskAdmitted, task)
	add(taskState, taskStateRecord{RunID: run, TaskID: pending, Seq: 13, State: failed})
	official := leaf
	official.TaskID, official.ParentID, official.ParentSeq, official.Depth = session.NewID(), tree, 1, 1
	official.Selection = acpJournalStart(t, config, s.workspace, tree, "claude").Selection
	official.Selection.BackendRef = ""
	add(taskAdmitted, official)
	add(taskState, taskStateRecord{RunID: run, TaskID: official.TaskID, Seq: 15, State: failed})
	add(runFinished, finishRecord{RunID: run, State: completed})

	path := worktreePath(config, worktreeKey(tree, owner))
	requireNativeDeleteRefs(t, c, s,
		session.NativeDeleteRef{ID: tree, Kind: driver.RoleGeneral, Workspace: s.workspace, WorkspaceID: s.workspaceID},
		session.NativeDeleteRef{ID: owner, ParentID: tree, Kind: driver.RoleGeneral, Workspace: path, WorkspaceID: "unix:1:3"},
		session.NativeDeleteRef{ID: child, ParentID: owner, Kind: "reviewer", Workspace: path, WorkspaceID: "unix:1:3", AllowMissing: true},
		session.NativeDeleteRef{ID: pending, ParentID: tree, Kind: driver.RoleGeneral, Workspace: worktreePath(config, task.Worktree.Key), AllowMissing: true})
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("unexpected worktree directory: %v", err)
	}
	requireOwnerConflict(t, log, child)
}

func TestNativeDeleteRefsEphemeralAndUncertainOwnership(t *testing.T) {
	config, tree := t.TempDir(), session.NewID()
	disk := historyDiskLog(t, config)
	persistent := &Core{configDir: config, log: disk, history: publishedV2DriverRules}
	root := rootViewRecordedStart(t, t.TempDir(), tree)
	finish := finishRecord{RunID: root.RunID, State: completed}
	want := session.NativeDeleteRef{ID: tree, Kind: driver.RoleGeneral, Workspace: root.Workspace, WorkspaceID: root.WorkspaceID}
	stored, appendDisk := ownershipJournal(t, disk, tree)
	appendDisk(runStarted, root)
	appendDisk(runFinished, finish)
	requireNativeDeleteRefs(t, persistent, stored, want)
	log := memorySQLite(t)
	c := &Core{configDir: config, log: log, ephemeral: true, history: publishedV2DriverRules}
	s, add := ownershipJournal(t, log, tree)
	add(runStarted, root)
	add(runFinished, finish)
	requireNativeDeleteRefs(t, c, s, want)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if refs, err := c.nativeDeleteRefs(ctx, s); err != errStorage || refs != nil {
		t.Fatalf("cancelled lookup: %v %v", refs, err)
	}
	other := session.NewID()
	start, _ := treeInputFixture(t, other, 1)
	// The peer is running and its private body is deliberately unavailable.
	appendSelectionTestRow(t, log, other, 0, runStarted, start)
	appendSelectionTestRow(t, log, other, 1, taskState, taskStateRecord{RunID: start.RunID, TaskID: other, Seq: 1, State: running})
	for seq := int64(2); seq < 64; seq++ {
		appendSelectionTestRow(t, log, other, seq, driverOutput, outputRecord{RunID: start.RunID, Event: driver.Event{Type: "delta"}})
	}
	requireNativeDeleteRefs(t, c, s, want)
}
