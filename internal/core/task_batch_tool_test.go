package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/core/testdata/codexfixture"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestCodexTaskBatchApprovalAndSingleSlot(t *testing.T) {
	bad := fixtureTask("1", `{"tasks":[{"prompt":"never","independent":true},{"prompt":"never","independent":false}]}`)
	bad.Tool, bad.Expect = "task_batch", "failure"
	batch := fixtureTask("2", `{"tasks":[
 {"prompt":"cancel","independent":true},
 {"prompt":"private-denied","independent":true},
 {"prompt":"absent","model":"missing/none","independent":true},
 {"prompt":"healthy","independent":true}
 ]}`)
	batch.Tool = "task_batch"
	f := newCodexTaskFixture(t, map[string]codexfixture.HostTurn{"run": {Calls: []codexfixture.HostCall{bad, batch}, Text: "done"}})
	f.setup.Approval = true
	provider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ selectionWireRequest, input string, _ providerapi.Message) {
		switch input {
		case "cancel":
			writeSelectionReply(w, "", worktreeTool("ask_user", "hold", `{"question":"hold"}`))
		case "healthy":
			writeSelectionReply(w, "sibling result")
		default:
			t.Errorf("unexpected dispatch %q", input)
			writeSelectionReply(w, "unexpected")
		}
	})
	f.configFor(t, provider.URL, schedulerChat(1, 2, 8, 0), "test/vendor/native", true)
	c, _ := f.open(t, f.log, worktreeTestHooks{})
	run := f.startOfficial(t, c, "run", nil)
	var previous localipc.InteractionParams
	for i, decision := range []string{"allow", "deny", "allow", "allow"} {
		p := awaitTaskInteraction(t, c, run, localipc.ApprovalKind)
		detail, err := c.GetInteraction(p)
		if err != nil || p.TaskID != run.TreeID || !strings.Contains(detail.Interaction.Summary, fmt.Sprintf("%d/4", i+1)) || len(taskTreeView(t, c, run.TreeID).TreeState) != 1 {
			t.Fatalf("batch approval %d, got %+v, %v", i, detail, err)
		}
		if i > 0 && !errors.Is(answerFixture(c, previous, "allow"), errInteractionNotPending) {
			t.Fatal("stale approval carried over")
		}
		if err := answerFixture(c, p, decision); err != nil {
			t.Fatal(err)
		}
		previous = p
	}
	pending := awaitTaskInteraction(t, c, run, localipc.QuestionKind)
	detail, err := c.GetInteraction(pending)
	if err != nil || len(detail.Interaction.Lineage) != 2 || len(taskTreeView(t, c, run.TreeID).TreeState) != 3 {
		t.Fatalf("unexpected child admission %+v %v", detail, err)
	}
	if err := c.CancelTask(localipc.CancelTaskParams{Workspace: f.work, TreeID: run.TreeID, RunID: run.RunID, TaskID: pending.TaskID, AdmissionSeq: detail.Interaction.Lineage[1].AdmissionSeq}); err != nil {
		t.Fatal(err)
	}
	f.finish(t, run, completed)
	replies := codexReplies(t, f.codexCase)
	if len(replies) != 2 || taskReply(t, replies[0])["error"] != "invalid_selection" {
		t.Fatalf("invalid batch was not refused: %+v", replies)
	}
	var result struct {
		Results []struct {
			Index                                int
			Status, Result, Error, Model, Driver string
			ID                                   string `json:"task_id"`
		}
	}
	if err := json.Unmarshal([]byte(codexHostReply(t, replies[1])), &result); err != nil {
		t.Fatal(err)
	}
	got := result.Results
	if len(got) != 4 || got[0].Status != "cancelled" || got[0].ID != pending.TaskID || got[1].Status != "denied" || got[1].ID != "" ||
		got[2].Status != "failed" || got[2].Error == "" || got[2].ID != "" || got[3].Status != "completed" || got[3].Result != "sibling result" ||
		got[3].Driver != "native" || got[3].Model != "test/vendor/native" || got[3].ID == "" || got[3].ID == pending.TaskID {
		t.Fatalf("mixed receipts = %+v", got)
	}
	var waits, approvals int
	for _, row := range readCodexTree(t, f.log, run.TreeID) {
		if strings.Contains(string(row.Payload), "private-denied") || strings.Contains(string(row.Payload), codexfixture.RPCSentinel) {
			t.Fatal("private task body or protocol detail entered tree")
		}
		switch row.Type {
		case taskState:
			var rec taskStateRecord
			if err := json.Unmarshal(row.Payload, &rec); err != nil {
				t.Fatal(err)
			}
			if rec.TaskID == run.TreeID && rec.State == waiting {
				waits++
				if len(rec.Children) != 2 {
					t.Fatal("expected a single wait for the two admitted children")
				}
			}
		case interactionRequested:
			var rec interactionRequestRecord
			if err := json.Unmarshal(row.Payload, &rec); err != nil {
				t.Fatal(err)
			}
			if rec.TaskID == run.TreeID {
				approvals++
			}
		}
	}
	if waits != 1 || approvals != 4 {
		t.Fatalf("got %d waits, %d approvals", waits, approvals)
	}
	cold, _ := f.open(t, f.log, worktreeTestHooks{})
	requireStatus(t, cold, localipc.RunParams(run), completed)
}

func TestTaskBatchApprovalExpiryOnlyDeniesOneRequest(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		c, _, d := startInteractionFixture(t, config, memorySQLite(t))
		start, root := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir})
		done := make(chan interactionOutcome, 1)
		ask := func() {
			decision, err := root.opts.Approve(root.ctx, driver.ApprovalRequest{Effects: driver.Task, Summary: "task approval", TaskDeadline: time.Now().Add(time.Second)})
			done <- interactionOutcome{string(decision), err}
		}
		go ask()
		synctest.Wait()
		first := wantPending(t, c, root.opts.Tasks.Parent, localipc.ApprovalKind)
		time.Sleep(2 * time.Second)
		if got := <-done; !errors.Is(got.err, context.DeadlineExceeded) || root.ctx.Err() != nil {
			t.Fatalf("expired decision = %+v", got)
		}
		go ask()
		synctest.Wait()
		second := wantPending(t, c, root.opts.Tasks.Parent, localipc.ApprovalKind)
		if !errors.Is(answerFixture(c, first, "allow"), errInteractionNotPending) {
			t.Fatal("accepted stale decision")
		}
		if err := answerFixture(c, second, "allow"); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got.err != nil || got.value != "allow" {
			t.Fatalf("unaffected approval = %+v", got)
		}
		root.finish <- struct{}{}
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams(start), completed)
	})
}
