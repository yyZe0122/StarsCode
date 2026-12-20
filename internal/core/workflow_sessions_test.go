package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowIndexProbe struct{ historyLogProbe }

func (l *workflowIndexProbe) WalkTreePrefix(context.Context, string, int64, func(session.TreeEvent) error) error {
	l.replays.Add(1)
	return errors.New("workflow index must not replay the tree")
}

func appendWorkflowIndexStart(t *testing.T, log treeLog, id, dir, text string, start startRecord) {
	t.Helper()
	w := latestRootStart(t, dir)
	start.Workspace, start.WorkspaceID = w.Workspace, w.WorkspaceID
	body, err := session.NewTreeInput(id, start.RunID, id, 1, text)
	if err != nil {
		t.Fatal(err)
	}
	start.Input = inputWithBody(inputUser, inputRecorded, body)
	raw, err := json.Marshal(start)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appendFixtureEvent(log, session.WithTreeInput(t.Context(), body), id, 0, runStarted, raw); err != nil {
		t.Fatal(err)
	}
}

func TestWorkflowSessionsAcrossProjects(t *testing.T) {
	log := memorySQLite(t)
	probe := &workflowIndexProbe{historyLogProbe{treeLog: log}}
	c := startTestCore(t, t.TempDir(), newTestListener(), probe, noACPBackend(t))
	left, right := filepath.Join(t.TempDir(), "same"), filepath.Join(t.TempDir(), "same")
	for _, path := range []string{left, right} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The second workflow is past a full batch of ordinary trees.
	for i := range 128 {
		appendSelectionTestRow(t, log, fmt.Sprintf("%032x", i+1), 0, runStarted, latestRootStart(t, left))
	}
	first, last := strings.Repeat("0", 32), strings.Repeat("f", 32)
	a, _, _ := workflowTreeFixture(t, first)
	b, _, _ := workflowTreeFixture(t, last)
	a.WorkflowRef.WorkflowID = "sk-0123456789test"
	b.InstanceID = c.instance
	appendWorkflowIndexStart(t, log, first, left, "Authorization:\nBearer private-value", a)
	appendWorkflowIndexStart(t, log, last, right, "  keep\n this  title  ", b)
	p := localipc.ListWorkflowSessionsParams{View: "active", Limit: 1}
	page, err := c.ListWorkflowSessions(t.Context(), p)
	if err != nil || !page.Partial || len(page.WorkflowSessions) != 1 || page.NextAfterID != first || probe.firstReads.Load() != 1 {
		t.Fatalf("filter or lookahead: %+v %v", page, err)
	}
	one := page.WorkflowSessions[0]
	if one.WorkflowRef != nil || one.ModelRef != "" || one.Title != "会话 00000000" || one.WorkflowName != "工作流" ||
		one.Status != "lost_run" || one.ProjectID == "" || one.ProjectID != one.WorkspaceKey {
		t.Fatalf("unsafe or incorrectly grouped row: %+v", one)
	}
	p.AfterID = page.NextAfterID
	p.IncludeModel = true
	page, err = c.ListWorkflowSessions(t.Context(), p)
	if err != nil || len(page.WorkflowSessions) != 1 || page.NextAfterID != "" || !page.Partial {
		t.Fatalf("missing last row: %+v %v", page, err)
	}
	two := page.WorkflowSessions[0]
	if two.Status != "unknown" || two.TreeID != last || two.ModelRef != b.Selection.Model || two.Title != "keep this title" || two.WorkflowName != b.WorkflowRef.WorkflowID ||
		two.ProjectID == one.ProjectID || two.WorkspaceKey == one.WorkspaceKey || two.WorkflowRef == nil || *two.WorkflowRef != b.WorkflowRef ||
		probe.firstReads.Load() != 2 || probe.replays.Load() != 0 || len(c.trees) != 0 || c.snapshot != nil || len(c.workspaces) != 0 {
		t.Fatalf("wrong project, lease or cold projection: %+v", two)
	}
	blocked := c.tree(last)
	defer c.releaseTree(blocked)
	blocked.problem = errStorage
	if _, err := c.ListWorkflowSessions(t.Context(), p); !errors.Is(err, errStorage) || probe.firstReads.Load() != 2 {
		t.Fatalf("published an unconfirmed head: %v", err)
	}
	p.AfterID = ""
	if page, err = c.ListWorkflowSessions(t.Context(), p); err != nil || !page.Partial || page.NextAfterID != "" || len(page.WorkflowSessions) != 1 {
		t.Fatalf("bad lookahead advanced cursor: %+v %v", page, err)
	}
}

func TestWorkflowSessionsColdPrivacy(t *testing.T) {
	ctx, id, config := t.Context(), session.NewID(), t.TempDir()
	log := memorySQLite(t)
	start, _, _ := workflowTreeFixture(t, id)
	start.WorkflowRef.WorkflowID = "private-binding-0123"
	writeSelectionConfig(t, config, `{"provider":{"test":{"options":{"baseURL":"https://example.invalid","apiKey":"private-binding-0123"}}}}`)
	appendWorkflowIndexStart(t, log, id, t.TempDir(), "draft private-binding-0123", start)
	c := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
	page, err := c.ListWorkflowSessions(ctx, localipc.ListWorkflowSessionsParams{View: "active"})
	if err != nil || len(page.WorkflowSessions) != 1 {
		t.Fatalf("missing private row: %v", err)
	}
	row := page.WorkflowSessions[0]
	if row.Title != "会话 "+id[:8] || row.WorkflowRef != nil || row.WorkflowName != "工作流" || c.snapshot != nil {
		t.Fatal("saved credential exposed or engine initialized")
	}
	labels := workflowSessionLabels{withhold: func(s string) bool { return strings.Contains(s, "private binding") }}
	if labels.safeWorkflowName("private\n binding") != "" || labels.safeWorkflowName(strings.Repeat("文", 65)+"private binding") != "" ||
		labels.safeWorkflowName(strings.Repeat("文", 65)) != strings.Repeat("文", 64) {
		t.Fatal("workflow name must be checked before and after folding and shortening")
	}
}

type deletingWorkflowIndex struct {
	treeLog
	target session.PendingDelete
}

func (l *deletingWorkflowIndex) FirstEvent(ctx context.Context, id string) (session.TreeEvent, error) {
	event, err := l.treeLog.FirstEvent(ctx, id)
	if err == nil && l.target.TreeID == id {
		err = l.Database().MarkTreeDeleting(ctx, l.target, time.Now(), []byte("{}"))
	}
	return event, err
}

func TestWorkflowSessionsLostTerminationPinAndArchive(t *testing.T) {
	ctx, config, id := t.Context(), t.TempDir(), session.NewID()
	log := memorySQLite(t)
	root, _, _ := workflowControlFixture(t, config, id)
	appendWorkflowIndexStart(t, log, id, root.Workspace, "initial", root)
	probe := &deletingWorkflowIndex{treeLog: log}
	c := startTestCore(t, config, newTestListener(), probe, noACPBackend(t))
	r := workflow.Runtime{TreeID: id, Root: ParentRef(root.WorkflowAttempt.Call)}
	if err := c.WorkflowResolveRun(localipc.WorkflowResolveRunParams{
		TreeID: id, Workspace: root.Workspace, RunID: root.RunID, PendingID: r.LostPendingID(root.InstanceID),
		ExpectedStateSeq: 1, State: cancelled, Confirmed: true, Terminate: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.RenameRoot(ctx, localipc.RenameRootParams{Workspace: root.Workspace, TreeID: id, BaseHeadSeq: 2, Title: "renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetRootPinned(ctx, localipc.SetRootPinnedParams{Workspace: root.Workspace, TreeID: id, BaseHeadSeq: 3, Pinned: true}); err != nil {
		t.Fatal(err)
	}
	for _, view := range []string{"ended", "archived"} {
		if view == "archived" {
			if err := c.SetRootArchived(ctx, localipc.SetRootArchivedParams{Workspace: root.Workspace, TreeID: id, BaseHeadSeq: 4, Archived: true}); err != nil {
				t.Fatal(err)
			}
		}
		page, err := c.ListWorkflowSessions(ctx, localipc.ListWorkflowSessionsParams{View: view})
		if err != nil || len(page.WorkflowSessions) != 1 {
			t.Fatalf("%s: %+v %v", view, page, err)
		}
		row := page.WorkflowSessions[0]
		if row.Title != "renamed" || row.Status != "terminated" || (row.PinnedAt != "") != (view == "ended") || (row.ArchivedAt != "") != (view == "archived") {
			t.Fatalf("%s lost termination: %+v", view, row)
		}
	}
	for _, view := range []string{"active", "ended"} {
		if page, err := c.ListWorkflowSessions(ctx, localipc.ListWorkflowSessionsParams{View: view}); err != nil || len(page.WorkflowSessions) != 0 {
			t.Fatalf("archived row in %s: %+v %v", view, page, err)
		}
	}
	probe.target = session.PendingDelete{TreeID: id, WorkspaceID: root.WorkspaceID, HeadSeq: 5}
	p := localipc.ListWorkflowSessionsParams{View: "archived"}
	if _, err := c.ListWorkflowSessions(ctx, p); !errors.Is(err, errStorage) {
		t.Fatalf("deletion during read left a visible row: %v", err)
	}
	if page, err := c.ListWorkflowSessions(ctx, p); err != nil || page.Partial || len(page.WorkflowSessions) != 0 {
		t.Fatalf("deleting row was a candidate: %+v %v", page, err)
	}
}

func TestWorkflowSessionsCleanedAndUnregisteredWorktree(t *testing.T) {
	ctx, config, id := t.Context(), t.TempDir(), session.NewID()
	log := memorySQLite(t)
	c := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
	worktree := session.NewID()
	dir := filepath.Join(config, "platform", "v2", "worktrees", "root-"+worktree)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, _, _ := workflowTreeFixture(t, id)
	appendWorkflowIndexStart(t, log, id, dir, "history", root)
	p := localipc.ListWorkflowSessionsParams{View: "active"}
	if page, err := c.ListWorkflowSessions(ctx, p); err != nil || len(page.WorkflowSessions) != 0 {
		t.Fatalf("unregistered worktree exposed: %+v %v", page, err)
	}
	main, checkout := latestRootStart(t, t.TempDir()), latestRootStart(t, dir)
	registry := c.RootWorktrees()
	m, err := registry.Create(ctx, worktree, func() (session.RootWorktree, error) {
		common := filepath.Join(main.Workspace, ".git")
		return session.RootWorktree{
			ID: worktree, ProjectRoot: main.Workspace, ProjectID: main.WorkspaceID, ProjectKey: workspaceKey(main.WorkspaceID),
			Directory: checkout.Workspace, DirectoryID: checkout.WorkspaceID, CommonDir: common, CommonID: "common",
			RegistrationDir: filepath.Join(common, "worktrees", "root-"+worktree), RegistrationID: "registration",
			Branch: "starscode/work", Slug: "work", BaseRef: "refs/heads/main", BaseOID: strings.Repeat("a", 40),
			Status: session.RootWorktreeActive, CreatedAt: time.Now().UTC(),
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Clean(ctx, worktree, func(session.RootWorktree) error { return os.Remove(dir) }); err != nil {
		t.Fatal(err)
	}
	page, err := c.ListWorkflowSessions(ctx, p)
	if err != nil || len(page.WorkflowSessions) != 1 {
		t.Fatalf("missing cleaned history: %+v %v", page, err)
	}
	row := page.WorkflowSessions[0]
	m.Status = session.RootWorktreeCleaned
	if row.WorkspaceKey != workspaceKey("cleaned:"+worktree) || row.WorkspaceProject != worktreeProject(m) ||
		row.Workspace != m.Directory || row.ProjectID != m.ProjectKey {
		t.Fatalf("wrong project or historical key: %+v", row)
	}
}

func TestWorkflowSessionsMarkersAndBudget(t *testing.T) {
	ctx, id, run := t.Context(), session.NewID(), session.NewID()
	c := &Core{life: ctx}
	tree := indexedSession{TreeSummary: session.TreeSummary{TreeID: id}, headSeq: 14, index: treeIndex{Run: run, Instance: session.NewID(), FirstRun: session.NewID(), State: completed}}
	event := func(seq int64, typ string, record any) session.TreeEvent {
		t.Helper()
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		return session.TreeEvent{Seq: seq, Type: typ, Payload: raw}
	}
	w := session.WorkflowRunWindow{StartSeq: 7, EndSeq: 11, InstanceID: tree.index.Instance, State: completed}
	ended := event(11, runFinished, finishRecord{RunID: run, State: completed})
	w.Events = []session.TreeEvent{ended}
	if c.workflowSessionStatus(tree, w) != "between_turns" {
		t.Fatal("unrequested completion ended the instance")
	}
	reject := event(14, workflowResumeRejected, workflowResumeRejectedRecord{InstanceID: w.InstanceID, RunID: run, Reason: "config_error"})
	w.Events = append(w.Events, reject)
	if c.workflowSessionStatus(tree, w) != "needs_decision" {
		t.Fatal("lost resume rejection")
	}
	call := workflowCallRecord{TreeID: id, RunID: run, TaskID: id, Seq: 7}
	for _, wrong := range []workflowCallRecord{
		{TreeID: session.NewID(), RunID: run, TaskID: id, Seq: 7}, {TreeID: id, RunID: session.NewID(), TaskID: id, Seq: 7},
		{TreeID: id, RunID: run, TaskID: id, Seq: 1}, call,
	} {
		w.Events = []session.TreeEvent{event(10, workflowCompleteRequested, workflowCompleteRecord{Root: wrong}), ended}
		if status := c.workflowSessionStatus(tree, w); (wrong == call) != (status == completed) || wrong != call && status != "" {
			t.Fatalf("cross-run completion: %+v %q", wrong, status)
		}
	}
	tree.index.State, w.State = cancelled, cancelled
	w.Events = []session.TreeEvent{event(10, workflowCompleteRequested, workflowCompleteRecord{Root: call}),
		event(11, runFinished, finishRecord{RunID: run, State: cancelled, NeedsDecision: &workflow.Decision{Reason: workflow.RunCancelled}})}
	if c.workflowSessionStatus(tree, w) != "needs_decision" {
		t.Fatal("cancelled completion request ended the instance")
	}
	row := localipc.WorkflowSessionSummary{TreeID: strings.Repeat("a", 32), HeadSeq: 1, UpdatedAt: "2026-01-01T00:00:00Z",
		WorkspaceKey: workspaceKey("workspace"), Workspace: "/" + strings.Repeat("<", 100000), Status: running, Title: "session", WorkflowName: "workflow"}
	next := row
	next.TreeID = strings.Repeat("b", 32)
	page, err := c.packWorkflowSessions(ctx, localipc.WorkflowSessionsPage{WorkflowSessions: []localipc.WorkflowSessionSummary{row, next}}, false)
	if err != nil || len(page.WorkflowSessions) != 1 || page.NextAfterID != row.TreeID {
		t.Fatalf("frame split: %v", err)
	}
	row.Workspace += row.Workspace
	if _, err := c.packWorkflowSessions(ctx, localipc.WorkflowSessionsPage{WorkflowSessions: []localipc.WorkflowSessionSummary{row}}, false); err != localipc.CommandError("receipt_too_large") {
		t.Fatalf("single oversize row: %v", err)
	}
}
