package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func taskCancelParams(dir string, ref driver.ParentRef) localipc.CancelTaskParams {
	return localipc.CancelTaskParams{
		Workspace: dir, TreeID: ref.TreeID, RunID: ref.RunID, TaskID: ref.TaskID, AdmissionSeq: ref.Seq,
	}
}

func requireTaskCancelMarker(t *testing.T, log *session.SQLiteStore, p localipc.CancelTaskParams, reason cancelReason) {
	t.Helper()
	var markers []taskCancelRecord
	for _, row := range readTree(t, log, p.TreeID) {
		if row.Type == taskCancel {
			marker, err := decodeTreeRecord(row)
			if err != nil {
				t.Fatal(err)
			}
			markers = append(markers, marker.(taskCancelRecord))
		}
	}
	want := taskCancelRecord{RunID: p.RunID, TaskID: p.TaskID, Seq: p.AdmissionSeq, Reason: reason}
	if len(markers) != 1 || markers[0] != want {
		t.Fatalf("cancellation markers = %+v, want only %+v", markers, want)
	}
}

func TestCancelTaskBranchAndReceipt(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(2, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := historyDiskLog(t, config)
		c, l, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		left, right := make(chan hostedCall, 1), make(chan hostedCall, 1)
		release := make(chan struct{})
		stop := sync.OnceFunc(func() { close(release) })
		defer stop()
		spec := taskSpec("host", driver.Agent)
		worker := func(entered chan<- hostedCall) driver.TaskWork {
			return driver.TaskWork{Spec: spec, Run: func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
				entered <- hostedCall{node, ctx, opts}
				<-release
				return node.TaskID, context.Cause(ctx)
			}}
		}
		done := make(chan []driver.TaskResult, 1)
		go func() {
			done <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{worker(left), worker(right)})
		}()
		branch, sibling := <-left, <-right
		leaf, stopLeaf := startHostedCall(t, branch.ctx, branch.opts.Tasks, spec)
		defer stopLeaf()
		p := taskCancelParams(dir, branch.node.ParentRef)
		peer := versionedPeer(t, l, localipc.GroupCore)
		id := strings.Repeat("c", 64)
		receipt := callWire(t, peer, id, localipc.CancelTask, p)
		resultWire[localipc.Empty](t, receipt, id)
		if raw, err := localipc.EncodeFrame(receipt); err != nil || len(raw) > 1024 {
			t.Fatalf("cancel_task receipt: %d bytes, %v", len(raw), err)
		}
		if branch.ctx.Err() == nil || leaf.ctx.Err() == nil || sibling.ctx.Err() != nil || run.ctx.Err() != nil {
			t.Fatal("cancellation did not stay within the selected subtree")
		}
		if got := callWire(t, peer, "again", localipc.CancelTask, p); !matchesCommandError(got, "again", "not_found") {
			t.Fatalf("already cancelling: %#v", got)
		}
		peer.Close()
		stopLeaf()
		stop()
		out := <-done
		if !errors.Is(out[0].Err, context.Canceled) || out[1].Err != nil || out[1].Text != sibling.node.TaskID {
			t.Fatalf("branch outcomes: %+v", out)
		}
		want := []localipc.TreeNode{
			{TaskID: start.TreeID, State: running},
			{TaskID: branch.node.TaskID, ParentTaskID: start.TreeID, State: cancelled},
			{TaskID: sibling.node.TaskID, ParentTaskID: start.TreeID, State: completed},
			{TaskID: leaf.node.TaskID, ParentTaskID: branch.node.TaskID, State: cancelled},
		}
		if got := taskTreeView(t, c, start.TreeID).TreeState; !slices.Equal(got, want) {
			t.Fatalf("resumed tree: %+v", got)
		}
		finish()
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams(start), completed)
		retry := versionedPeer(t, l, localipc.GroupCore)
		if got := callWire(t, retry, id, localipc.CancelTask, p); got != receipt {
			t.Fatalf("retry lost the acceptance receipt: %#v", got)
		}
		if got := callWire(t, retry, "fresh", localipc.CancelTask, p); !matchesCommandError(got, "fresh", "not_found") {
			t.Fatalf("completed invocation: %#v", got)
		}
		requireTaskCancelMarker(t, log, p, cancelSubtree)
		probe := &historyLogProbe{treeLog: log}
		cold, _, _ := startTaskTreeCore(t, config, probe, session.NewMemory())
		foreign := p
		foreign.Workspace = t.TempDir()
		if err := cold.CancelTask(foreign); err != errNotFound || probe.replays.Load() != 0 {
			t.Fatalf("foreign cancellation replayed the tree or returned %v", err)
		}
		// A cold cancellation may inspect the committed head to distinguish an
		// archived root. It must not seed a subscription or start an engine.
		head := taskTreeView(t, c, start.TreeID).Seq
		if err := cold.CancelTask(p); err != errNotFound {
			t.Fatalf("cold cancellation of a completed task: %v", err)
		}
		archiveForDelete(t, c, localipc.DeleteRootParams{Workspace: dir, TreeID: start.TreeID, BaseHeadSeq: head})
		if err := cold.CancelTask(p); err != errSessionArchived {
			t.Fatalf("cold cancellation of an archived task: %v", err)
		}
		if len(cold.trees) != 0 || len(cold.workspaces) != 0 || probe.pages.Load() != 0 || int64(len(readTree(t, log, p.TreeID))) != head+1 {
			t.Fatal("cold cancellation loaded runtime state, read history pages or wrote an event")
		}
	})
}

func TestCancelTaskSealedAndReadmitted(t *testing.T) {
	config, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
		start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		spec := taskSpec("host", driver.Agent)
		first, stopFirst := startHostedCall(t, run.ctx, run.tasks, spec)
		old := taskCancelParams(dir, first.node.ParentRef)
		tree := c.tree(start.TreeID)
		defer c.releaseTree(tree)
		// Hold the terminal append after the executor has sealed its result.
		tree.mu.Lock()
		go stopFirst()
		synctest.Wait()
		err := c.CancelTask(old)
		tree.mu.Unlock()
		stopFirst()
		if err != errNotFound || taskTreeView(t, c, start.TreeID).TreeState[1].State != completed {
			t.Fatalf("natural completion lost to late cancellation: %v", err)
		}

		spec.TaskID = first.node.TaskID
		second, stopSecond := startHostedCall(t, run.ctx, run.tasks, spec)
		if err := c.CancelTask(old); err != errNotFound || second.ctx.Err() != nil {
			t.Fatalf("old admission affected the new call: %v", err)
		}
		stopSecond()
		finish()
		synctest.Wait()
		_, next, _ := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, SessionID: &start.TreeID})
		current, stopCurrent := startHostedCall(t, next.ctx, next.tasks, spec)
		defer stopCurrent()
		p := taskCancelParams(dir, current.node.ParentRef)
		wrongTree, wrongRun, wrongTask, invalid := p, p, p, p
		wrongTree.TreeID, wrongRun.RunID = session.NewID(), start.RunID
		wrongTask.TaskID, invalid.AdmissionSeq = session.NewID(), 0
		before := taskTreeView(t, c, start.TreeID).Seq
		for _, bad := range []localipc.CancelTaskParams{
			wrongTree, wrongRun, wrongTask, invalid,
			taskCancelParams(dir, next.tasks.Parent), taskCancelParams(other, current.node.ParentRef),
		} {
			if err := c.CancelTask(bad); err != errNotFound {
				t.Fatalf("cancel_task(%+v) = %v, want bare not_found", bad, err)
			}
		}
		// The moved directory has the old ID, the replacement has the old path.
		moved := filepath.Join(other, "moved")
		if err := os.Rename(dir, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{moved, dir} {
			if err := c.CancelTask(taskCancelParams(path, current.node.ParentRef)); err != errNotFound {
				t.Fatalf("changed workspace %q: %v", path, err)
			}
		}
		if current.ctx.Err() != nil || next.ctx.Err() != nil || taskTreeView(t, c, start.TreeID).Seq != before {
			t.Fatal("rejected cancellation affected the current invocation")
		}
	})
}

func TestCancelTaskDelayedDeadlineWins(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		start, run, _ := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		spec := taskSpec("host", driver.Agent)
		deadline := time.Now().Add(time.Second)
		spec.Budget.Deadline = &deadline
		child, stop := startHostedCall(t, run.ctx, run.tasks, spec)
		defer stop()
		tree := c.tree(start.TreeID)
		defer c.releaseTree(tree)
		c.mu.Lock()
		call := tree.lease.Load().calls[child.node.TaskID]
		call.deadline.Stop()
		c.mu.Unlock()
		time.Sleep(1500 * time.Millisecond)
		p := taskCancelParams(dir, child.node.ParentRef)
		stale := p
		stale.AdmissionSeq--
		if err := c.CancelTask(stale); err != errNotFound || child.ctx.Err() != nil {
			t.Fatalf("stale cancellation ran deadline processing: %v", err)
		}
		if err := c.CancelTask(p); err != errNotFound {
			t.Fatalf("accepted cancellation past the deadline: %v", err)
		}
		var signal driver.Cancellation
		cutoff, _ := call.cleanup.Deadline()
		if !errors.As(context.Cause(child.ctx), &signal) || !errors.Is(signal, context.DeadlineExceeded) ||
			!signal.At.Equal(deadline) || !cutoff.Equal(deadline.Add(closeGrace)) || run.ctx.Err() != nil {
			t.Fatalf("deadline lost: signal=%+v, cutoff=%v", signal, cutoff)
		}
		stop()
		requireTaskCancelMarker(t, log, p, cancelDeadline)
	})
}

func TestCancelTaskEphemeralAdmission(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		c, pipe, err := StartEphemeral(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		calls := make(chan driverCall, 1)
		c.factory = func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
			return &testEngine{dir: dir, store: session.NewMemory(), run: controlledRunner(calls)}, nil
		}
		client, err := localipc.NewClient(pipe, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		start, run, _ := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		node, err := c.AdmitChild(run.tasks.Parent, taskSpec(driver.NativeID, driver.Agent))
		if err != nil {
			t.Fatal(err)
		}
		p := taskCancelParams(dir, node.ParentRef)
		resultWire[localipc.Empty](t, callWire(t, client, "stop", localipc.CancelTask, p), "stop")
		synctest.Wait()
		if got := taskTreeView(t, c, start.TreeID).TreeState; got[0].State != running || got[1].State != cancelled {
			t.Fatalf("ephemeral admission: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(config, "platform")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ephemeral storage: %v", err)
		}
	})
}
