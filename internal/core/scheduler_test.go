package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Running synthetic children exercise Core through the same hooks as Native.
type hostedCall struct {
	node AdmittedNode
	ctx  context.Context
	opts driver.TurnOptions
}

func startHostedCall(t *testing.T, ctx context.Context, tasks driver.TaskHooks, spec NodeSpec) (hostedCall, func()) {
	t.Helper()
	entered := make(chan hostedCall, 1)
	release := make(chan struct{})
	done := make(chan []driver.TaskResult, 1)
	go func() {
		done <- dispatchTaskResults(tasks, ctx, []driver.TaskWork{{Spec: spec, Run: func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
			if node.Selection.Driver == driver.NativeID {
				if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
					return "", err
				}
			}
			entered <- hostedCall{node, ctx, opts}
			<-release
			return "", nil
		}}})
	}()
	select {
	case result := <-done:
		t.Fatalf("child failed to start: %+v", result)
	case call := <-entered:
		finish := sync.OnceFunc(func() {
			close(release)
			<-done
		})
		t.Cleanup(finish)
		return call, finish
	}
	return hostedCall{}, nil
}

func eventKinds(rows []session.TreeEvent) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.Type
	}
	return out
}

func schedulerChat(concurrency, depth, nodes, steps int) string {
	return strings.Replace(taskTreeChat(depth, nodes, steps), `"task":{`,
		fmt.Sprintf(`"task":{"max_concurrency":%d,`, concurrency), 1)
}

func TestSchedulerConfigConcurrency(t *testing.T) {
	for _, tc := range []struct {
		field string
		want  int
	}{
		{"", 4}, {"1", 1}, {"2", 2}, {"3", 3}, {"16", 16}, {"0", 0},
		{"17", 0}, {"-1", 0}, {"1.5", 0}, {`"2"`, 0}, {"true", 0}, {"null", 0},
	} {
		t.Run(tc.field, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			chat := `{"task":{"enabled":false}}`
			if tc.field != "" {
				chat = `{"task":{"enabled":false,"max_concurrency":` + tc.field + `}}`
			}
			writeTaskTreeConfig(t, config, "http://127.0.0.1", chat)
			synctest.Test(t, func(t *testing.T) {
				c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
				p := localipc.StartTurnParams{Workspace: dir, Input: "root"}
				if tc.want == 0 {
					_, err := c.StartTurn(p)
					requireCode(t, err, "config_error")
					if len(c.workspaces) != 0 || len(calls) != 0 {
						t.Fatal("invalid configuration reached the Engine")
					}
					return
				}
				_, _, finish := startTaskTreeRun(t, c, calls, p)
				defer finish()
				if c.slotLimit != tc.want || c.snapshot.Chat.TaskConcurrency() != tc.want {
					t.Fatalf("configured slots = %d, want %d", c.slotLimit, tc.want)
				}
			})
		})
	}
}

func TestSchedulerFIFOPlacesWokenParentBehindReadyRoots(t *testing.T) {
	config, one, two := t.TempDir(), t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 4, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		root, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: one})
		defer finish()
		child := make(chan struct{})
		release := make(chan struct{})
		batch := make(chan []driver.TaskResult, 1)
		go func() {
			batch <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{{Spec: taskSpec("host", driver.Agent), Run: func(context.Context, AdmittedNode, driver.TurnOptions) (string, error) {
				close(child)
				<-release
				return "child", nil
			}}})
		}()
		<-child
		second, err := c.StartTurn(localipc.StartTurnParams{Workspace: two, Input: "already ready"})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(calls) != 0 || taskTreeView(t, c, second.TreeID).TreeState[0].State != queued {
			t.Fatal("another root acquired the occupied slot")
		}
		close(release)
		other := <-calls
		finishOther := sync.OnceFunc(func() { other.finish <- nil })
		defer finishOther()
		synctest.Wait()
		if other.request.Input != "already ready" || len(batch) != 0 || taskTreeView(t, c, root.TreeID).TreeState[0].State != queued {
			t.Fatal("the woken parent jumped ahead of the previously queued root")
		}
		finishOther()
		result := <-batch
		if len(result) != 1 || result[0].Text != "child" || result[0].Err != nil ||
			taskTreeView(t, c, root.TreeID).TreeState[0].State != running {
			t.Fatalf("parent did not resume once it regained a slot: %+v", result)
		}
	})
}

func TestSchedulerInvocationLeaseRejectsStaleCallbacks(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(2, 3, 10, 32))
	writeCoreRule(t, config, "AGENTS.md", "Shared instructions")
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		defer finish()
		type hooks struct {
			node    AdmittedNode
			opts    driver.TurnOptions
			receipt driver.RuleReceipt
			hash    string
		}
		entered := make(chan hooks, 2)
		release := make(chan struct{}, 1)
		spec := taskSpec(driver.NativeID, driver.Agent)
		// The controlled root does not run a Native inference loop. Deliver
		// its actual nonempty bundle before dispatching the first child.
		if data, err := run.tasks.ListModels(run.ctx, driver.ListModelsArguments{}); err == nil || data != "" {
			t.Fatal("model directory available before root rules receipt")
		}
		_, err := run.tasks.Admit(run.ctx, spec)
		taskFailure(t, err, driver.PermissionUnsupported)
		tree := c.tree(start.TreeID)
		defer c.releaseTree(tree)
		root := tree.lease.Load().root
		tree.mu.Lock()
		selected := tree.state.calls[root.ref.TaskID].selection
		tree.mu.Unlock()
		rules, err := providerconfig.ResolveRules(config, dir, selected)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.ruleReceipt(root, root.ref.Seq)(rules.SHA256()); err != nil {
			t.Fatal(err)
		}
		execute := func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
			rules, err := providerconfig.ResolveRules(config, dir, node.Selection)
			if err != nil {
				return "", err
			}
			receipt, err := opts.TaskStarted(rules.Summary())
			if err != nil {
				return "", err
			}
			entered <- hooks{node, opts, receipt, rules.SHA256()}
			<-release
			opts.Emit(driver.Event{Type: "delta", Text: "real output"})
			return "real result", receipt(rules.SHA256())
		}
		firstBatch := make(chan []driver.TaskResult, 1)
		go func() {
			firstBatch <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{{Spec: spec, Run: execute}})
		}()
		first := <-entered
		release <- struct{}{}
		if got := <-firstBatch; got[0].Err != nil {
			t.Fatal(got[0].Err)
		}
		secondBatch := make(chan []driver.TaskResult, 1)
		resume := spec
		resume.TaskID = first.node.TaskID
		go func() {
			work := driver.TaskWork{Spec: resume, Run: execute}
			secondBatch <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{work, work})
		}()
		current := <-entered
		if first.node.TaskID != current.node.TaskID || first.node.Seq >= current.node.Seq {
			t.Fatalf("resume did not get its own admission: %+v / %+v", first.node, current.node)
		}
		before := taskTreeView(t, c, start.TreeID)
		if data, err := first.opts.Tasks.ListModels(t.Context(), driver.ListModelsArguments{}); err == nil || data != "" {
			t.Fatal("stale child call retained model discovery after resume")
		}
		first.opts.Emit(driver.Event{Type: "delta", Text: "late output"})
		first.opts.Emit(driver.Event{Type: "task_end", State: driver.TaskCancelled})
		if err := first.receipt(first.hash); err == nil {
			t.Fatal("late rule receipt accepted")
		}
		taskFailure(t, c.CancelSubtree(first.node.ParentRef), driver.TaskParentMismatch)
		if got := taskTreeView(t, c, start.TreeID); !reflect.DeepEqual(before, got) {
			t.Fatal("late invocation changed the tree")
		}
		release <- struct{}{}
		out := <-secondBatch
		if len(out) != 2 || out[0].Text != "real result" || out[0].Err != nil || out[1].Executed || out[1].Node.TaskID != "" {
			t.Fatalf("duplicate resume outcome = %+v", out)
		}
		taskFailure(t, out[1].Err, driver.TaskParentMismatch)
		if len(taskTreeView(t, c, start.TreeID).TreeState) != 2 || len(entered) != 0 {
			t.Fatal("duplicate resume created another node or executor")
		}
		var admissions int
		for _, row := range readTree(t, log, start.TreeID) {
			if row.Type == taskAdmitted {
				admissions++
			}
		}
		if admissions != 2 {
			t.Fatalf("admissions = %d, want one create and one resume", admissions)
		}
	})
}

func TestSchedulerCancelsOnlySelectedBranch(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(3, 4, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		root, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		defer finish()
		bad := make(chan hostedCall, 1)
		good := make(chan context.Context, 1)
		release := make(chan struct{})
		outcomes := make(chan []driver.TaskResult, 1)
		spec := taskSpec("host", driver.Plan)
		go func() {
			outcomes <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{
				{Spec: spec, Run: func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
					bad <- hostedCall{node, ctx, opts}
					<-ctx.Done()
					return "partial", context.Cause(ctx)
				}},
				{Spec: spec, Run: func(ctx context.Context, _ AdmittedNode, _ driver.TurnOptions) (string, error) {
					good <- ctx
					<-release
					return "healthy", nil
				}},
				{Spec: spec, Run: func(context.Context, AdmittedNode, driver.TurnOptions) (string, error) {
					return "", errors.New("child failed")
				}},
			})
		}()
		child, sibling := <-bad, <-good
		for range 2 {
			if err := c.CancelSubtree(child.node.ParentRef); err != nil {
				t.Fatal(err)
			}
		}
		<-child.ctx.Done()
		synctest.Wait()
		if sibling.Err() != nil || run.ctx.Err() != nil || len(outcomes) != 0 {
			t.Fatal("child cancellation affected its parent or sibling")
		}
		close(release)
		out := <-outcomes
		if !errors.Is(out[0].Err, context.Canceled) || out[0].Text != "partial" || out[1].Text != "healthy" || out[1].Err != nil ||
			out[2].Err == nil || out[2].Err.Error() != "child failed" {
			t.Fatalf("ordered batch results = %+v", out)
		}
		var markers []taskCancelRecord
		for _, row := range readTree(t, log, root.TreeID) {
			if row.Type == taskCancel {
				var event taskCancelRecord
				if err := json.Unmarshal(row.Payload, &event); err != nil {
					t.Fatal(err)
				}
				markers = append(markers, event)
			}
		}
		want := []taskCancelRecord{{root.RunID, child.node.TaskID, child.node.Seq, cancelSubtree}}
		if !slices.Equal(want, markers) || taskTreeView(t, c, root.TreeID).TreeState[0].State != running {
			t.Fatalf("scope markers = %+v", markers)
		}
	})
}

func TestSchedulerSubtreeCleanupTimeoutPreservesSiblingAndReplay(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(2, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		defer finish()
		bad, good := make(chan hostedCall, 1), make(chan hostedCall, 1)
		releaseBad, releaseGood := make(chan struct{}), make(chan struct{})
		stopBad, stopGood := sync.OnceFunc(func() { close(releaseBad) }), sync.OnceFunc(func() { close(releaseGood) })
		defer stopBad()
		defer stopGood()
		settled, done := make(chan driver.TaskResult, 2), make(chan []driver.TaskResult, 1)
		worker := func(entered chan<- hostedCall, release <-chan struct{}, body string) driver.TaskWork {
			return driver.TaskWork{
				Spec: taskSpec("host", driver.Plan),
				Run: func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
					entered <- hostedCall{node, ctx, opts}
					<-release
					return body, context.Cause(ctx)
				},
				Settled: func(out driver.TaskResult) { settled <- out },
			}
		}
		go func() {
			done <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{
				worker(bad, releaseBad, "partial B"), worker(good, releaseGood, "healthy C"),
			})
		}()
		b, sibling := <-bad, <-good
		if err := c.CancelSubtree(b.node.ParentRef); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		rows := readTree(t, log, start.TreeID)
		if last := rows[len(rows)-1]; last.Type != taskCancel {
			t.Fatalf("subtree cancellation marker missing: %v", eventKinds(rows))
		}
		time.Sleep(closeGrace + 100*time.Millisecond)
		params := localipc.RunParams{TreeID: start.TreeID, RunID: start.RunID}
		_, err := c.Status(params)
		requireCode(t, err, errTeardownDeadline)
		if run.ctx.Err() != nil || sibling.ctx.Err() != nil {
			t.Fatal("subtree cutoff cancelled a healthy invocation")
		}
		stopGood()
		synctest.Wait()
		select {
		case out := <-settled:
			if out.Node.TaskID != sibling.node.TaskID || out.Text != "healthy C" || out.Err != nil {
				t.Fatalf("sibling settlement = %+v", out)
			}
		default:
			t.Fatal("healthy sibling could not settle while the first child was still running")
		}
		stopBad()
		outcomes := <-done
		if len(outcomes) != 2 || outcomes[0].Node.TaskID != b.node.TaskID || outcomes[0].Text != "partial B" ||
			!errors.Is(outcomes[0].Err, context.DeadlineExceeded) || errors.Is(outcomes[0].Err, errStorage) || outcomes[1].Err != nil {
			t.Fatalf("batch outcomes = %+v", outcomes)
		}
		if run.ctx.Err() != nil || taskTreeView(t, c, start.TreeID).TreeState[0].State != running {
			t.Fatal("the root did not resume after the timed-out child exited")
		}
		finish()
		synctest.Wait()
		requireStatus(t, c, params, completed)
		view := taskTreeView(t, c, start.TreeID)
		if len(view.TreeState) != 3 || view.TreeState[1].State != cancelled || view.TreeState[2].State != completed {
			t.Fatalf("terminal tree = %+v", view)
		}
		cold, _, _ := startTaskTreeCore(t, config, log, session.NewMemory())
		requireStatus(t, cold, params, completed)
		if got := taskTreeView(t, cold, start.TreeID); !reflect.DeepEqual(got, view) {
			t.Fatalf("cold replay = %+v, want %+v", got, view)
		}
	})
}

func TestSchedulerExpiryDuringBatchAdmission(t *testing.T) {
	for _, tc := range []struct {
		reason cancelReason
		cause  error
		state  string
	}{
		{cancelDeadline, context.DeadlineExceeded, cancelled},
		{cancelFailure, driver.TaskBudgetExceeded, failed},
		{cancelSubtree, context.Canceled, cancelled},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
			synctest.Test(t, func(t *testing.T) {
				log := memorySQLite(t)
				admissions := 0
				hook := logHook{SQLiteStore: log, append: func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
					if typ == taskAdmitted {
						admissions++
						if admissions == 2 {
							// The second admission holds the tree lock past the first item's cutoff.
							time.Sleep(6 * time.Second)
						}
					}
					return appendFixtureEvent(log, ctx, id, seq, typ, raw)
				}}
				c, _, calls := startTaskTreeCore(t, config, hook, session.NewMemory())
				start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
				defer finish()
				at := time.Now().Add(time.Second)
				var settled [2]int
				work := []driver.TaskWork{
					{Spec: taskSpec("host", driver.Plan), Independent: true, Run: func(context.Context, AdmittedNode, driver.TurnOptions) (string, error) {
						t.Error("expired admission was started")
						return "", nil
					}, Settled: func(driver.TaskResult) { settled[0]++ }},
					{Spec: taskSpec("host", driver.Plan), Independent: true, Run: func(ctx context.Context, _ AdmittedNode, _ driver.TurnOptions) (string, error) {
						return "healthy", ctx.Err()
					}, Settled: func(driver.TaskResult) { settled[1]++ }},
				}
				switch tc.reason {
				case cancelDeadline:
					work[0].Deadline = at
				case cancelFailure:
					work[0].Spec.Budget.Duration = new(time.Second)
				case cancelSubtree:
					withdraw, revoke := context.WithCancel(t.Context())
					defer revoke()
					work[0].Withdraw = withdraw
					time.AfterFunc(time.Second, revoke)
				}
				var out []driver.TaskResult
				var err error
				done := make(chan struct{})
				go func() {
					out, err = run.tasks.DispatchTasks(run.ctx, work)
					close(done)
				}()
				// Poll while the second admission still holds the tree lock.
				// A normal status read waits for the committed tree.
				time.Sleep(5 * time.Second)
				status, statusErr := c.Status(localipc.RunParams(start))
				if statusErr != nil || status.State != running || !time.Now().Equal(at.Add(5*time.Second)) {
					t.Errorf("status during admission = %+v, %v at %v", status, statusErr, time.Now())
				}
				<-done
				if err != nil || run.ctx.Err() != nil || settled != [2]int{1, 1} {
					t.Fatalf("dispatch = %v, parent = %v, settlements = %v, events = %v", err, context.Cause(run.ctx), settled, eventKinds(readTree(t, log, start.TreeID)))
				}
				var signal driver.Cancellation
				if out[0].Executed || !errors.As(out[0].Err, &signal) || !signal.At.Equal(at) || !errors.Is(signal, tc.cause) ||
					(tc.state == failed && out[0].StartReason != string(driver.TaskBudgetExceeded)) ||
					!out[1].Executed || out[1].Err != nil || out[1].Text != "healthy" {
					t.Fatalf("batch results = %+v", out)
				}
				requireTaskCancelMarker(t, log, taskCancelParams(dir, out[0].Node.ParentRef), tc.reason)
				var waits [][]int64
				for _, event := range readTree(t, log, start.TreeID) {
					if event.Type == taskState {
						record, err := decodeTreeRecord(event)
						if err != nil {
							t.Fatal(err)
						}
						if row := record.(taskStateRecord); row.State == waiting {
							waits = append(waits, row.Children)
						}
					}
				}
				if len(waits) != 1 || !slices.Equal(waits[0], []int64{out[0].Node.Seq, out[1].Node.Seq}) ||
					taskTreeView(t, c, start.TreeID).TreeState[0].State != running {
					t.Fatalf("parent did not resume from one ordered batch: %v", waits)
				}
				finish()
				synctest.Wait()
				view := taskTreeView(t, c, start.TreeID)
				if c.slots != 0 || len(c.ready) != 0 || len(c.turns) != 0 || len(view.TreeState) != 3 ||
					view.TreeState[1].State != tc.state || view.TreeState[2].State != completed {
					t.Fatalf("terminal tree = %+v, slots = %d, ready = %d, turns = %d", view, c.slots, len(c.ready), len(c.turns))
				}
				cold, _, _ := startTaskTreeCore(t, config, log, session.NewMemory())
				requireStatus(t, cold, localipc.RunParams(start), completed)
				if got := taskTreeView(t, cold, start.TreeID); !reflect.DeepEqual(got, view) {
					t.Fatalf("cold replay = %+v, want %+v", got, view)
				}
			})
		})
	}
}

func TestSchedulerExpiredAdmissionCleanupGuards(t *testing.T) {
	for _, scenario := range []string{"parent cancelled", "unknown commit", "write failure"} {
		t.Run(scenario, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
			synctest.Test(t, func(t *testing.T) {
				log := memorySQLite(t)
				broken := errors.New("terminal write failed")
				writes, confirms := 0, 0
				hook := logHook{SQLiteStore: log}
				hook.append = func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
					var row taskStateRecord
					if typ == taskState {
						if err := json.Unmarshal(raw, &row); err != nil {
							return session.TreeEvent{}, err
						}
					}
					if row.State == cancelled {
						writes++
						if scenario == "write failure" {
							return session.TreeEvent{}, broken
						}
					}
					event, err := appendFixtureEvent(log, ctx, id, seq, typ, raw)
					if row.State == waiting {
						// Let the child's cutoff pass before releasing the tree lock.
						// A cancelled parent would still have half a second of grace.
						time.Sleep(closeGrace + 1500*time.Millisecond)
					}
					if row.State == cancelled && scenario == "unknown commit" && err == nil {
						return event, session.ErrTreeCommitUnknown
					}
					return event, err
				}
				hook.confirm = func(context.Context, string, session.TreeEvent) (session.TreeEvent, error) {
					confirms++
					return session.TreeEvent{}, context.DeadlineExceeded
				}
				c, _, calls := startTaskTreeCore(t, config, hook, session.NewMemory())
				p := localipc.StartTurnParams{Workspace: dir}
				if scenario == "parent cancelled" {
					p.TimeoutMS = new(2000)
				}
				start, run, finish := startTaskTreeRun(t, c, calls, p)
				defer finish()
				_, err := run.tasks.DispatchTask(run.ctx, driver.TaskWork{
					Spec: taskSpec("host", driver.Plan), Prompt: "never start", Deadline: time.Now().Add(time.Second),
				})
				switch scenario {
				case "parent cancelled":
					if !errors.Is(err, context.DeadlineExceeded) || writes != 0 || confirms != 0 {
						t.Fatalf("child borrowed a cancelled parent's cutoff: %v, %d writes, %d confirmations", err, writes, confirms)
					}
					time.Sleep(time.Second)
				case "unknown commit":
					if !errors.Is(err, errStorage) || !errors.Is(err, session.ErrTreeCommitUnknown) || writes != 1 || confirms != 1 {
						t.Fatalf("unknown terminal = %v, %d writes, %d confirmations", err, writes, confirms)
					}
				case "write failure":
					if !errors.Is(err, errStorage) || !errors.Is(err, broken) || writes != 1 || confirms != 0 {
						t.Fatalf("failed terminal = %v, %d writes, %d confirmations", err, writes, confirms)
					}
				}
				finish()
				synctest.Wait()
				cold, _, _ := startTaskTreeCore(t, config, log, session.NewMemory())
				_, err = cold.Status(localipc.RunParams(start))
				requireCode(t, err, errRunUnresolved)
			})
		})
	}
}

func TestSchedulerQueuedCancellationWriterKeepsCutoff(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		confirming := make(chan struct{})
		hook := logHook{SQLiteStore: log}
		hook.append = func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
			event, err := appendFixtureEvent(log, ctx, id, seq, typ, raw)
			if typ == taskCancel && err == nil {
				return event, session.ErrTreeCommitUnknown
			}
			return event, err
		}
		hook.confirm = func(ctx context.Context, id string, event session.TreeEvent) (session.TreeEvent, error) {
			close(confirming)
			<-ctx.Done()
			time.Sleep(time.Second)
			return session.TreeEvent{}, ctx.Err()
		}
		c, _, calls := startTaskTreeCore(t, config, hook, session.NewMemory())
		start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		defer finish()
		at := time.Now().Add(time.Second)
		done := make(chan error, 1)
		go func() {
			_, err := run.tasks.DispatchTasks(run.ctx, []driver.TaskWork{
				{Spec: taskSpec("host", driver.Plan), Run: func(ctx context.Context, _ AdmittedNode, _ driver.TurnOptions) (string, error) {
					<-ctx.Done()
					return "", context.Cause(ctx)
				}},
				{Spec: taskSpec("host", driver.Plan), Prompt: "queued", Deadline: at},
			})
			done <- err
		}()
		<-confirming
		time.Sleep(closeGrace)
		_, err := c.Status(localipc.RunParams(start))
		if !errors.Is(err, errTeardownDeadline) || !time.Now().Equal(at.Add(closeGrace)) {
			t.Errorf("pending marker confirmation was hidden at cutoff: %v at %v", err, time.Now())
		}
		if err := <-done; !errors.Is(err, session.ErrTreeCommitUnknown) {
			t.Fatalf("unconfirmed cancellation = %v", err)
		}
	})
}

func TestSchedulerParentWaitsForDetachedChildBeforeFinishing(t *testing.T) {
	for _, terminal := range []string{cancelled, failed} {
		t.Run(terminal, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
			synctest.Test(t, func(t *testing.T) {
				log := memorySQLite(t)
				c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
				start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
				defer finish()
				params := localipc.RunParams{TreeID: start.TreeID, RunID: start.RunID}
				entered := make(chan hostedCall, 1)
				batchDone := make(chan []driver.TaskResult, 1)
				go func() {
					batchDone <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{{
						Spec: taskSpec("host", driver.Agent),
						Run: func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
							entered <- hostedCall{node, ctx, opts}
							<-ctx.Done()
							time.Sleep(100 * time.Millisecond)
							return "partial", context.Cause(ctx)
						},
					}})
				}()
				child := <-entered
				tree := c.tree(start.TreeID)
				defer c.releaseTree(tree)
				if terminal == cancelled {
					if err := c.CancelRun(params); err != nil {
						t.Fatal(err)
					}
					finish()
				} else {
					run.finish <- errors.New("parent driver failed")
				}
				<-child.ctx.Done()
				time.Sleep(99 * time.Millisecond)
				if tree.lease.Load() == nil || slices.Contains(eventKinds(readTree(t, log, start.TreeID)), runFinished) {
					t.Fatal("parent finalized while its child executor was still running")
				}
				requireStatus(t, c, params, running)
				time.Sleep(time.Millisecond)
				if out := <-batchDone; len(out) != 1 || !out[0].Executed || out[0].Text != "partial" || errors.Is(out[0].Err, errStorage) {
					t.Fatalf("detached child results = %+v", out)
				}
				synctest.Wait()
				requireStatus(t, c, params, terminal)
				rows := readTree(t, log, start.TreeID)
				var output outputRecord
				end := rows[len(rows)-2]
				if tree.lease.Load() != nil || rows[len(rows)-1].Type != runFinished || end.Type != driverOutput ||
					json.Unmarshal(end.Payload, &output) != nil || output.Event.Type != "task_end" ||
					output.Event.TaskID != child.node.TaskID || output.Event.State != driver.TaskCancelled {
					t.Fatalf("parent and child terminal order = %+v", rows)
				}
			})
		})
	}
}

func TestSchedulerCancellationAcrossDispatchBoundaries(t *testing.T) {
	for _, stage := range []string{"root queued", "parent waiting", "child running", "parent ready"} {
		for _, trigger := range []cancelReason{cancelRun, cancelDeadline, cancelClosing} {
			t.Run(stage+"/"+string(trigger), func(t *testing.T) {
				config, dir, other := t.TempDir(), t.TempDir(), t.TempDir()
				writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
				synctest.Test(t, func(t *testing.T) {
					log := memorySQLite(t)
					c, l, calls := startTaskTreeCore(t, config, log, session.NewMemory())
					startBlocker := func() {
						t.Helper()
						_, err := c.StartTurn(localipc.StartTurnParams{Workspace: other, Input: "blocker"})
						if err != nil {
							t.Fatal(err)
						}
					}
					var blocker, parent driverCall
					if stage == "root queued" {
						startBlocker()
						blocker = <-calls
					}
					p := localipc.StartTurnParams{Workspace: dir, Input: "target"}
					if trigger == cancelDeadline {
						p.TimeoutMS = new(1000)
					}
					root, err := c.StartTurn(p)
					if err != nil {
						t.Fatal(err)
					}
					run := localipc.RunParams{TreeID: root.TreeID, RunID: root.RunID}
					entered := make(chan hostedCall, 1)
					release := make(chan struct{})
					resume := make(chan []driver.TaskResult, 1)
					finishParent := sync.OnceFunc(func() {
						if parent.finish != nil {
							parent.finish <- nil
						}
					})
					finishBlocker := sync.OnceFunc(func() {
						if blocker.finish != nil {
							blocker.finish <- nil
						}
					})
					defer finishParent()
					defer finishBlocker()
					if stage != "root queued" {
						parent = <-calls
						if stage == "parent waiting" {
							startBlocker()
						}
						go func() {
							resume <- dispatchTaskResults(parent.tasks, parent.ctx, []driver.TaskWork{{
								Spec: taskSpec("host", driver.Agent),
								Run: func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
									entered <- hostedCall{node, ctx, opts}
									select {
									case <-ctx.Done():
										return "partial", context.Cause(ctx)
									case <-release:
										return "complete", nil
									}
								},
							}})
						}()
					}
					switch stage {
					case "parent waiting":
						blocker = <-calls
					case "child running":
						child := <-entered
						entered <- child
					case "parent ready":
						child := <-entered
						entered <- child
						startBlocker()
						close(release)
						blocker = <-calls
					}
					synctest.Wait()
					view := taskTreeView(t, c, root.TreeID)
					wantRoot := queued
					if stage == "parent waiting" || stage == "child running" {
						wantRoot = waiting
					}
					if view.TreeState[0].State != wantRoot || len(resume) != 0 {
						t.Fatalf("failed to stage %s: %+v", stage, view)
					}
					var closed chan error
					switch trigger {
					case cancelRun:
						for range 2 {
							if err := c.CancelRun(run); err != nil {
								t.Fatal(err)
							}
						}
					case cancelDeadline:
						time.Sleep(time.Second)
					case cancelClosing:
						closed = make(chan error, 1)
						go func() { closed <- c.Close() }()
						<-l.closed
					}
					if parent.ctx != nil {
						<-parent.ctx.Done()
						_, err := c.AdmitChild(parent.tasks.Parent, taskSpec("host", driver.Agent))
						taskFailure(t, err, driver.TaskParentMismatch)
						out := <-resume
						if len(out) != 1 || out[0].Executed != (stage != "parent waiting") ||
							(stage == "child running" && !errors.Is(out[0].Err, context.Canceled) && !errors.Is(out[0].Err, context.DeadlineExceeded)) {
							t.Fatalf("wrong batch outcome at %s: %+v", stage, out)
						}
						finishParent()
					}
					if trigger != cancelClosing && blocker.ctx != nil && blocker.ctx.Err() != nil {
						t.Fatal("unrelated workspace was cancelled")
					}
					finishBlocker()
					if closed != nil {
						if err := <-closed; err != nil {
							t.Fatal(err)
						}
					}
					synctest.Wait()
					if len(calls) != 0 || len(entered) != 0 && stage == "parent waiting" {
						t.Fatal("a sealed queued call was dispatched")
					}
					rows := readTree(t, log, root.TreeID)
					var end finishRecord
					if last := rows[len(rows)-1]; last.Type != runFinished || json.Unmarshal(last.Payload, &end) != nil || end.State != cancelled {
						t.Fatalf("run failed to finish as cancelled: %+v", rows)
					}
					var markerCount int
					for _, row := range rows {
						if row.Type == taskCancel {
							var marker taskCancelRecord
							if err := json.Unmarshal(row.Payload, &marker); err != nil || marker.Reason != trigger || marker.TaskID != root.TreeID {
								t.Fatalf("wrong marker: %+v, %v", marker, err)
							}
							markerCount++
						}
					}
					if markerCount != 1 {
						t.Fatalf("cancellation written %d times", markerCount)
					}
				})
			})
		}
	}
}

func TestSchedulerDelayedDeadlineKeepsFirstCutoffThroughShutdown(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(2, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log, l := memorySQLite(t), newTestListener()
		ending := make(chan context.Context, 1)
		cutoffs := make(chan time.Time, 4)
		hook := logHook{SQLiteStore: log, append: func(ctx context.Context, tree string, seq int64, kind string, raw json.RawMessage) (session.TreeEvent, error) {
			if kind == runFinished {
				ending <- ctx
				<-ctx.Done()
				return session.TreeEvent{}, ctx.Err()
			}
			var out outputRecord
			if kind == taskCancel || kind == driverOutput && json.Unmarshal(raw, &out) == nil && out.Event.Type == "task_end" {
				d, _ := ctx.Deadline()
				cutoffs <- d
			}
			return appendFixtureEvent(log, ctx, tree, seq, kind, raw)
		}}
		calls := make(chan driverCall, 1)
		engineClose := make(chan time.Time, 1)
		c := startTestCore(t, config, l, hook, func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
			return &testEngine{dir: dir, store: session.NewMemory(), run: controlledRunner(calls), close: func(deadline time.Time) error {
				engineClose <- deadline
				return nil
			}}, nil
		})
		absolute := time.Now().Add(time.Second)
		want := absolute.Add(closeGrace)
		start, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "root", TimeoutMS: new(1000)})
		if err != nil {
			t.Fatal(err)
		}
		run := <-calls
		entered, signaled := make(chan struct{}, 2), make(chan driver.Cancellation, 2)
		settled := make(chan []driver.TaskResult, 1)
		worker := func(delay time.Duration) driver.TaskWork {
			return driver.TaskWork{Spec: taskSpec(driver.NativeID, driver.Agent), Run: func(ctx context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
				if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
					return "", err
				}
				entered <- struct{}{}
				<-ctx.Done()
				var signal driver.Cancellation
				if !errors.As(context.Cause(ctx), &signal) {
					t.Errorf("worker lost its triggering time: %v", context.Cause(ctx))
				}
				signaled <- signal
				time.Sleep(delay)
				return "partial", context.Cause(ctx)
			}}
		}
		go func() {
			settled <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{worker(100 * time.Millisecond), worker(200 * time.Millisecond)})
		}()
		<-entered
		<-entered
		// Hold back the timer notification. The explicit command still has to
		// recognize that the already-persisted absolute deadline won.
		tree := c.tree(start.TreeID)
		defer c.releaseTree(tree)
		c.mu.Lock()
		for _, call := range tree.lease.Load().calls {
			call.deadline.Stop()
		}
		c.mu.Unlock()
		time.Sleep(1500 * time.Millisecond)
		params := localipc.RunParams{TreeID: start.TreeID, RunID: start.RunID}
		if err := c.CancelRun(params); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			signal := <-signaled
			if !signal.At.Equal(absolute) || !errors.Is(signal, context.DeadlineExceeded) {
				t.Fatalf("deadline cancellation = %+v, want %v", signal, absolute)
			}
		}
		<-settled
		run.finish <- nil
		writer := <-ending
		if d, ok := writer.Deadline(); !ok || !d.Equal(want) {
			t.Fatalf("terminal writer cutoff = %v, want %v", d, want)
		}
		for range 3 {
			if d := <-cutoffs; !d.Equal(want) {
				t.Fatalf("child terminal or marker cutoff = %v, want %v", d, want)
			}
		}
		closed := make(chan error, 1)
		go func() { closed <- c.Close() }()
		<-l.closed
		if d := <-engineClose; !d.Equal(want) {
			t.Fatalf("shared Engine cutoff = %v, want %v", d, want)
		}
		next, _, _ := startTaskTreeCore(t, config, log, session.NewMemory())
		_, err = next.Status(params)
		requireCode(t, err, errRunUnresolved)
		time.Sleep(time.Until(want) - time.Millisecond)
		if len(closed) != 0 || tree.lease.Load() == nil {
			t.Fatal("released a live writer before the cutoff")
		}
		time.Sleep(time.Millisecond)
		if err := <-closed; !errors.Is(err, context.DeadlineExceeded) || !time.Now().Equal(want) {
			t.Fatalf("shutdown at %v = %v, want deadline error at %v", time.Now(), err, want)
		}
		_, err = next.Status(params)
		requireCode(t, err, errRunUnresolved)
	})
}

func TestSchedulerCloseKeepsActiveSubtreeCutoffAndLateCommit(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log, listener := memorySQLite(t), newTestListener()
		writing, engineClose := make(chan context.Context, 1), make(chan time.Time, 1)
		hook := logHook{SQLiteStore: log, append: func(ctx context.Context, tree string, seq int64, kind string, raw json.RawMessage) (session.TreeEvent, error) {
			row, err := appendFixtureEvent(log, ctx, tree, seq, kind, raw)
			var output outputRecord
			if err == nil && kind == driverOutput && json.Unmarshal(raw, &output) == nil && output.Event.Type == "task_end" {
				writing <- ctx
				time.Sleep(closeGrace + 200*time.Millisecond)
			}
			return row, err
		}}
		calls := make(chan driverCall, 1)
		c := startTestCore(t, config, listener, hook, func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
			return &testEngine{dir: dir, store: session.NewMemory(), run: controlledRunner(calls), close: func(d time.Time) error {
				engineClose <- d
				return nil
			}}, nil
		})
		start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		defer finish()
		entered, batchDone := make(chan AdmittedNode, 1), make(chan []driver.TaskResult, 1)
		go func() {
			batchDone <- dispatchTaskResults(run.tasks, run.ctx, []driver.TaskWork{{
				Spec: taskSpec(driver.NativeID, driver.Agent),
				Run: func(ctx context.Context, node AdmittedNode, opts driver.TurnOptions) (string, error) {
					if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
						return "", err
					}
					entered <- node
					<-ctx.Done()
					return "partial", context.Cause(ctx)
				},
			}})
		}()
		child := <-entered
		d := time.Now().Add(closeGrace)
		if err := c.CancelSubtree(child.ParentRef); err != nil {
			t.Fatal(err)
		}
		writer := <-writing
		if got, _ := writer.Deadline(); !got.Equal(d) {
			t.Fatalf("child writer cutoff = %v, want %v", got, d)
		}
		time.Sleep(time.Second)
		closed := make(chan error, 1)
		go func() { closed <- c.Close() }()
		<-listener.closed
		finish()
		if forEngine, forCore := <-engineClose, c.deadline; !forEngine.Equal(d) || !forCore.Equal(d) {
			t.Fatalf("shutdown cutoffs: Engine %v, Core %v, want %v", forEngine, forCore, d)
		}
		tree := c.tree(start.TreeID)
		defer c.releaseTree(tree)
		time.Sleep(time.Until(d) - time.Millisecond)
		synctest.Wait()
		if len(closed) != 0 || tree.lease.Load() == nil {
			t.Fatal("shutdown returned or released a writer before the cutoff")
		}
		time.Sleep(time.Millisecond)
		if err := <-closed; !errors.Is(err, context.DeadlineExceeded) || !time.Now().Equal(d) || tree.lease.Load() == nil {
			t.Fatalf("shutdown at %v = %v, want timeout at %v with writer still leased", time.Now(), err, d)
		}
		out := <-batchDone
		if len(out) != 1 || out[0].Text != "partial" || errors.Is(out[0].Err, errStorage) || time.Since(d) != 200*time.Millisecond {
			t.Fatalf("late successful append at %v lost its result: %+v", time.Now(), out)
		}
		synctest.Wait()
		cold := startTestCore(t, config, newTestListener(), log, memoryFactory)
		view := taskTreeView(t, cold, start.TreeID)
		if tree.lease.Load() != nil || !reflect.DeepEqual(tree.state.view, view) || len(view.TreeState) != 2 || view.TreeState[1].State != cancelled {
			t.Fatalf("the late successful commit did not survive publication and replay: %+v", view)
		}
	})
}

func TestSchedulerDeadlineReceiptReusesClockAndCoreKeepsCommands(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		c, l, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		{
			peer := versionedPeer(t, l, localipc.GroupCore)
			id := "core"
			p := localipc.StartTurnParams{Workspace: dir, Input: id}
			start := resultWire[localipc.StartTurnResult](t, callWire(t, peer, id, "start_turn", p), id)
			call := <-calls
			run := localipc.RunParams{TreeID: start.TreeID, RunID: start.RunID}
			resultWire[localipc.Empty](t, callWire(t, peer, "cancel-"+id, "cancel_run", run), "cancel-"+id)
			call.finish <- nil
			synctest.Wait()
			if sub := subscribeWire(t, peer, "sub", start.TreeID, 3); sub.HeadSeq != 4 {
				t.Fatalf("could not resume event stream: %+v", sub)
			}
			frame := readWire(t, peer).(localipc.Event)
			if frame.Event.Type != runFinished {
				t.Fatalf("read %+v, want terminal event", frame)
			}
			peer.Close()
		}
		first := versionedPeer(t, l, localipc.GroupCore)
		p := localipc.StartTurnParams{Workspace: dir, Input: "short", TimeoutMS: new(1000)}
		deadline := time.Now().Add(time.Second)
		start := resultWire[localipc.StartTurnResult](t, callWire(t, first, "same", "start_turn", p), "same")
		run := <-calls
		first.Close()
		time.Sleep(500 * time.Millisecond)
		next := versionedPeer(t, l, localipc.GroupCore)
		if receipt := resultWire[localipc.StartTurnResult](t, callWire(t, next, "same", "start_turn", p), "same"); receipt != start {
			t.Fatalf("retry receipt = %+v, want %+v", receipt, start)
		}
		p.TimeoutMS = new(1200)
		if got := callWire(t, next, "same", "start_turn", p); got != (localipc.Error{RequestID: "same", Code: "request_id_conflict"}) {
			t.Fatalf("changed timeout = %+v", got)
		}
		row, err := decodeTreeRecord(readTree(t, log, start.TreeID)[0])
		if err != nil || !row.(startRecord).Budget.Deadline.Equal(deadline) {
			t.Fatalf("committed deadline = %+v, %v, want %v", row, err, deadline)
		}
		<-run.ctx.Done()
		if !time.Now().Equal(deadline) {
			t.Fatalf("deadline moved to %v after receipt retry", time.Now())
		}
		run.finish <- nil
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams{TreeID: start.TreeID, RunID: start.RunID}, cancelled)
	})
}

func TestScheduledReplayRejectsLateOutputAndDispatchAfterCancellation(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := memorySQLite(t)
		c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
		start, run, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
		defer finish()
		branch, stop := startHostedCall(t, run.ctx, run.tasks, taskSpec(driver.NativeID, driver.Agent))
		defer stop()
		before := readTree(t, log, start.TreeID)
		params := localipc.RunParams{TreeID: start.TreeID, RunID: start.RunID}
		if err := c.CancelRun(params); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		marked := readTree(t, log, start.TreeID)
		if marked[len(marked)-1].Type != taskCancel {
			t.Fatalf("root cancellation not persisted: %v", eventKinds(marked))
		}
		stop()
		finish()
		synctest.Wait()
		terminated := readTree(t, log, start.TreeID)
		var admission taskAdmissionRecord
		for _, row := range before {
			if row.Type == taskAdmitted {
				if err := json.Unmarshal(row.Payload, &admission); err != nil {
					t.Fatal(err)
				}
			}
		}
		admission.TaskID = session.NewID()
		admission.Selection.BackendRef = admission.TaskID
		badSeq := branch.node.Seq - 1
		for _, invalid := range []struct {
			kind   string
			prefix []session.TreeEvent
			record any
		}{
			{driverOutput, before, outputRecord{RunID: start.RunID, AdmissionSeq: &badSeq,
				Event: driver.Event{Type: "delta", TaskID: branch.node.TaskID, Text: "wrong invocation"}}},
			{driverOutput, marked, outputRecord{RunID: start.RunID, AdmissionSeq: &branch.node.Seq,
				Event: driver.Event{Type: "delta", TaskID: branch.node.TaskID, Text: "late"}}},
			{taskAdmitted, marked, admission},
			{taskState, terminated[:len(terminated)-1], taskStateRecord{
				RunID: start.RunID, TaskID: branch.node.TaskID, Seq: branch.node.Seq, State: running}},
		} {
			replay := memorySQLite(t)
			for _, row := range invalid.prefix {
				if _, err := appendFixtureEvent(replay, t.Context(), start.TreeID, row.Seq-1, row.Type, row.Payload); err != nil {
					t.Fatal(err)
				}
			}
			appendSelectionTestRow(t, replay, start.TreeID, int64(len(invalid.prefix)), invalid.kind, invalid.record)
			cold, listener, _ := startTaskTreeCore(t, config, replay, session.NewMemory())
			_, err := cold.Status(params)
			requireCode(t, err, errStorage)
			peer := versionedPeer(t, listener, localipc.GroupCore)
			if _, err := peer.Subscribe("damaged", start.TreeID, 0); err != nil {
				t.Fatal(err)
			}
			if got := readWire(t, peer); got != (localipc.Error{RequestID: "damaged", Code: "tree_not_found"}) {
				t.Fatalf("published a damaged history: %+v", got)
			}
			peer.Close()
		}
	})
}
