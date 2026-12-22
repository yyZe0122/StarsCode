package core

import (
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func notebookViewError(t *testing.T, peer *localipc.Client, q localipc.ReadTaskNotebookParams, code string) {
	t.Helper()
	if got := callWire(t, peer, "query", localipc.ReadTaskNotebook, q); got != (localipc.Error{RequestID: "query", Code: code}) {
		t.Fatalf("got %#v, want only %s", got, code)
	}
}

func TestReadTaskNotebookCurrentBinding(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	text := strings.Repeat("要求<&>\n", 1600)
	run := sharedTestRun(t, c, calls, dir, "", text, nil)
	other := sharedTestRun(t, c, calls, dir, "", "other tree", nil)
	q := localipc.ReadTaskNotebookParams{Workspace: dir, TreeID: run.TreeID,
		HeadSeq: taskTreeView(t, c, run.TreeID).Seq, Section: "requirements"}
	// A cold peer must bind the loaded generation. No read may publish an event.
	warm, listener, _ := startTaskTreeCore(t, config, historyDiskLog(t, config), session.NewMemory())
	peer := versionedPeer(t, listener, localipc.GroupCore)
	read := func(q localipc.ReadTaskNotebookParams) localipc.TaskNotebookPage {
		t.Helper()
		result := resultWire[localipc.ReadTaskNotebookResult](t, callWire(t, peer, "read", localipc.ReadTaskNotebook, q), "read")
		if !result.Matches(q) {
			t.Fatal("reply does not belong to the requested page")
		}
		return result.TaskNotebook
	}
	var got strings.Builder
	for {
		page := read(q)
		for _, item := range page.Items {
			if item.Author != "user" || item.Kind != "input" {
				t.Fatal("wrong source")
			}
			got.WriteString(item.Text)
		}
		if page.NextOffset == 0 {
			break
		}
		q.Offset = page.NextOffset
	}
	if q.Offset == 0 || got.String() != text || taskTreeView(t, warm, run.TreeID).Seq != q.HeadSeq {
		t.Fatal("lost input fragments or changed history")
	}
	q.Offset = 0
	altered := q
	altered.Workspace = t.TempDir()
	notebookViewError(t, peer, altered, "not_found")
	altered = q
	altered.Offset = len(text)
	notebookViewError(t, peer, altered, "invalid_cursor")
	altered = q
	altered.TreeID, altered.HeadSeq = other.TreeID, taskTreeView(t, c, other.TreeID).Seq
	if page := read(altered); len(page.Items) != 1 || page.Items[0].Text != "other tree" {
		t.Fatal("mixed trees in a single workspace")
	}
	if err := c.UpdateSharedContext(t.Context(), localipc.UpdateSharedContextParams{
		Workspace: dir, TreeID: run.TreeID, BaseHeadSeq: q.HeadSeq, Ref: "1:1:1", Op: "withdraw",
	}); err != nil {
		t.Fatal(err)
	}
	notebookViewError(t, peer, q, "head_conflict")
	q.HeadSeq++
	if page := read(q); len(page.Items) != 0 || page.NextOffset != 0 {
		t.Fatal("withdrawn text survived on the cached peer")
	}
}

func TestReadTaskNotebookWorkflowRequiresBothGroups(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(1, 3, 16, 32))
	save := workflowForCore(t, config, treeProfileTemplate(workflow.Star, ""), treeProfileTemplate(workflow.Planet, ""))
	c, listener, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	saved, err := c.WorkflowSave(t.Context(), save)
	if err != nil {
		t.Fatal(err)
	}
	ref := workflow.Ref{Scope: save.Scope, WorkflowID: save.WorkflowID, Revision: saved.WorkflowWrite.Revision}
	run, err := c.WorkflowStart(localipc.WorkflowStartParams{Workspace: dir, Ref: ref, Input: "start"})
	if err != nil {
		t.Fatal(err)
	}
	root := <-calls
	defer close(root.finish)
	q := localipc.ReadTaskNotebookParams{Workspace: dir, TreeID: run.TreeID,
		HeadSeq: taskTreeView(t, c, run.TreeID).Seq, Section: "overview", AllowWorkflows: true}
	notebookViewError(t, versionedPeer(t, listener, localipc.GroupCore), q, "unsupported_command")
	sessionWireError(t, versionedPeer(t, listener, localipc.GroupWorkflows), "denied", localipc.ReadTaskNotebook, q, "unsupported_command")
	q.AllowWorkflows = false
	peer := versionedPeer(t, listener, localipc.GroupCore, localipc.GroupWorkflows)
	page := resultWire[localipc.ReadTaskNotebookResult](t, callWire(t, peer, "ok", localipc.ReadTaskNotebook, q), "ok").TaskNotebook
	if len(page.Items) != 1 || page.Items[0].Text != "start" || page.Items[0].Author != "user" {
		t.Fatal("missing supervisor input")
	}
}
