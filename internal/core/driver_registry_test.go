package core

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func testAdapter(id string, backend driver.Driver) driverAdapter {
	return driverAdapter{
		id: id, name: id, kind: inProcessDriver, caps: backend.Describe(),
		prepare: func(_ *Core, snapshot *providerconfig.Snapshot, selected driver.Selection) (driverBinding, error) {
			resolved, err := snapshot.Resolve(selected.Model)
			if err != nil {
				return driverBinding{}, err
			}
			selected.Model, selected.Provider = resolved.SelectionRef, resolved.ProviderID
			return driverBinding{
				selection: selected, modelID: resolved.ModelID,
				bind: func(*workspace, string, *rootBackend) (driver.Driver, error) { return backend, nil },
			}, nil
		},
	}
}

// Synthetic scheduler and interaction calls provide their own task bodies.
func callbackTestAdapter(id string, backend driver.Driver) driverAdapter {
	adapter := testAdapter(id, backend)
	adapter.reuseTaskRun = true
	return adapter
}

func registryTestEngine(calls chan<- driverCall) engineFactory {
	return func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
		return &testEngine{dir: dir, store: session.NewMemory(), run: controlledRunner(calls)}, nil
	}
}

func startRegistryCore(t *testing.T, config string, opts startOptions) *Core {
	t.Helper()
	opts.listen = newTestListener().listen
	c, err := start(t.Context(), config, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestDriverRegistryConstructionAndCapabilities(t *testing.T) {
	for _, invalid := range []driverAdapter{{id: "missing-factory"}, testAdapter("", &countingDriver{})} {
		if registry, err := newDriverRegistry(invalid); err == nil || registry != nil {
			t.Fatalf("invalid registration accepted: %q, %v", invalid.id, err)
		}
	}
	if _, err := start(t.Context(), t.TempDir(), startOptions{
		drivers: []driverAdapter{testAdapter(driver.NativeID, &countingDriver{})},
	}); err == nil {
		t.Fatal("duplicate built-in registered at startup")
	}
	modes := []driver.Mode{driver.Agent}
	entry := testAdapter("fixture", &countingDriver{caps: driver.Capabilities{Modes: modes}})
	registry, err := newDriverRegistry(entry)
	if err != nil {
		t.Fatal(err)
	}
	modes[0] = driver.Plan
	first, _ := registry.lookup(entry.id)
	if first.caps.Modes[0] != driver.Agent {
		t.Fatal("registry reused caller's mode slice")
	}
	first.caps.Modes[0] = driver.Plan
	again, _ := registry.lookup(entry.id)
	if again.caps.Modes[0] != driver.Agent {
		t.Fatal("lookup exposed the registry's mode slice")
	}
}

type leafDriver struct{ *countingDriver }

func (d leafDriver) Open(_ context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	d.open.Add(1)
	return leafHandle{countingHandle{backend: d.countingDriver, ref: spec.Selection.BackendRef}, spec.Selection}, nil
}

type leafHandle struct {
	countingHandle
	selection driver.Selection
}

func (h leafHandle) RunTurn(ctx context.Context, prompt string, opts driver.TurnOptions) (string, error) {
	h.backend.run.Add(1)
	if prompt != "leaf" || opts.Tasks.Parent.TaskID != h.ref || h.selection.Permission&driver.Task != 0 {
		return "", errors.New("unexpected leaf prompt, binding or Task permission")
	}
	_, err := opts.Tasks.Admit(ctx, taskSpec(h.selection.Driver, driver.Agent))
	if !errors.Is(err, driver.PermissionEscalation) {
		return "", errors.New("leaf task admission did not return permission_escalation")
	}
	return "leaf completed", nil
}

func TestIndependentChildAndHostTaskCapabilities(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(3, 16, 0))
	synctest.Test(t, func(t *testing.T) {
		calls := &interactionDriver{calls: make(chan interactionInvocation, 1)}
		host := testAdapter("host-only", calls)
		host.caps.CanBeChild = false
		backend := &countingDriver{caps: driver.Capabilities{
			Modes: []driver.Mode{driver.Agent}, Effects: driver.MutatingEffects, CanBeChild: true,
		}}
		leaf := testAdapter("leaf-only", leafDriver{backend})
		log := session.NewMemoryTreeLog()
		c, err := start(t.Context(), config, startOptions{
			listen: newTestListener().listen, log: log,
			drivers: []driverAdapter{host, leaf},
			history: v2DriverRules{host.id: {hostTasks: true}, leaf.id: {canBeChild: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		params := localipc.StartTurnParams{Workspace: dir, Input: "root", Driver: new("missing")}
		_, err = c.StartTurn(params)
		requireCode(t, err, "unknown_driver")
		params.Driver = &host.id
		run, err := c.StartTurn(params)
		if err != nil {
			t.Fatal(err)
		}
		root := <-calls.calls
		defer func() { root.finish <- struct{}{} }()
		before := taskTreeView(t, c, run.TreeID).Seq
		for _, rejected := range []struct {
			id   string
			code driver.SelectionError
		}{{"missing", driver.UnknownDriver}, {host.id, driver.PermissionUnsupported}} {
			_, err := root.opts.Tasks.Admit(root.ctx, taskSpec(rejected.id, driver.Agent))
			taskFailure(t, err, rejected.code)
		}
		if got := taskTreeView(t, c, run.TreeID).Seq; got != before {
			t.Fatalf("rejected admission advanced the tree to %d", got)
		}
		results, err := root.opts.Tasks.Dispatch(root.ctx, []driver.TaskWork{{
			Spec: taskSpec(leaf.id, driver.Agent), Prompt: "leaf",
		}})
		if err != nil || len(results) != 1 || results[0].Err != nil || results[0].Text != "leaf completed" {
			t.Fatalf("host root could not dispatch a leaf: %+v, %v", results, err)
		}
		if backend.open.Load() != 1 || backend.run.Load() != 1 || backend.close.Load() != 1 {
			t.Fatalf("leaf lifecycle: open %d, run %d, close %d", backend.open.Load(), backend.run.Load(), backend.close.Load())
		}
	})
}

func TestDefaultEphemeralNativeRejectsOfficialChildrenBeforeApproval(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeACPCoreConfig(t, config, 0, true, true)
	c, conn, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer conn.Close()
	calls := make(chan driverCall, 1)
	c.factory = registryTestEngine(calls)
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	defer finish()
	before := taskTreeView(t, c, run.TreeID).Seq
	for _, tc := range []struct {
		spec NodeSpec
		want localipc.CommandError
	}{
		{taskSpec("missing", driver.Agent), "unknown_driver"},
		{NodeSpec{Selection: driver.Selection{Model: acpTestModel}}, "permission_unsupported"},
		{NodeSpec{Selection: driver.Selection{Model: "codex/chat"}}, "config_error"},
		{NodeSpec{Selection: driver.Selection{Model: "claude/chat"}}, "config_error"},
	} {
		results, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Spec: tc.spec, Prompt: "reject"}})
		if err != nil || len(results) != 1 || results[0].Executed {
			t.Fatalf("unexpected dispatch for %+v: %+v, %v", tc.spec, results, err)
		}
		requireCode(t, results[0].Err, tc.want)
		if got := taskTreeView(t, c, run.TreeID).Seq; got != before {
			t.Fatalf("rejected child advanced the tree from %d to %d", before, got)
		}
	}
	requireNoACPCoreDir(t, config, "auth")
}

func TestOfficialContinuationChecksProviderAndACPProfile(t *testing.T) {
	for _, tc := range []struct {
		driver string
		code   localipc.CommandError
	}{
		{codex.ID, "invalid_selection"},
		{claude.ID, "binding_mismatch"},
		{acp.ID, "binding_mismatch"},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			config, dir, tree := t.TempDir(), t.TempDir(), session.NewID()
			writeACPCoreConfig(t, config, 0, true, true)
			log := historyDiskLog(t, config)
			c := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
			snapshot, err := c.loadSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			first := acpJournalStart(t, config, dir, tree, tc.driver)
			binding, err := c.drivers[tc.driver].prepare(c, snapshot, driver.Selection(first.Selection))
			if err != nil {
				t.Fatal(err)
			}
			first.Binding, err = binding.rootEvidence(snapshot, sessionBinding{}, false)
			if err != nil {
				t.Fatal(err)
			}
			first.OfficialScope = binding.scope
			if tc.driver == acp.ID {
				first.ACPProfile = &acpProfileRecord{} // Isolate the launch profile mismatch from the connection check.
			}
			appendSelectionTestRow(t, log, tree, 0, runStarted, first)
			appendSelectionTestRow(t, log, tree, 1, taskState, taskStateRecord{RunID: first.RunID, TaskID: tree, Seq: 1, State: running})
			appendSelectionTestRow(t, log, tree, 2, runFinished, finishRecord{RunID: first.RunID, State: completed, ReclaimScope: proctree.Tree})
			p := localipc.StartTurnParams{Workspace: dir, Input: "continue", SessionID: &tree, Provider: new("wrong")}
			_, err = c.StartTurn(p)
			requireCode(t, err, tc.code)
			if tc.driver == acp.ID {
				p.Provider = nil
				_, err = c.StartTurn(p)
				requireCode(t, err, "binding_mismatch")
			}
			requireNoACPCoreDir(t, config, "auth")
			if got := len(readTree(t, log, tree)); got != 3 {
				t.Fatalf("rejected continuation committed %d events", got)
			}
		})
	}
}

func TestACPCommittedEmptyRuleProofNeverRecoversAfterNonemptyStart(t *testing.T) {
	config, dir, tree := t.TempDir(), t.TempDir(), session.NewID()
	first := acpJournalStart(t, config, dir, tree, acp.ID)
	writeCoreRule(t, config, "AGENTS.md", "Fixture rule that is rejected by the backend.")
	second := acpJournalStart(t, config, dir, tree, acp.ID)
	third := first
	third.RunID = session.NewID()
	log := historyDiskLog(t, config)
	for i, row := range []startRecord{first, second, third} {
		seq := int64(i * 3)
		appendSelectionTestRow(t, log, tree, seq, runStarted, row)
		appendSelectionTestRow(t, log, tree, seq+1, taskState, taskStateRecord{RunID: row.RunID, TaskID: tree, Seq: seq + 1, State: running})
		state := failed
		if i == 0 {
			state = completed
		}
		appendSelectionTestRow(t, log, tree, seq+2, runFinished, finishRecord{RunID: row.RunID, State: state, ReclaimScope: proctree.Tree})
		c := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
		requireStatus(t, c, localipc.RunParams{TreeID: tree, RunID: row.RunID}, state)
		cached := c.tree(tree)
		cached.mu.Lock()
		proof := cached.state.rootBackends[identityOf(driver.Selection(row.Selection))].ruleFree
		cached.mu.Unlock()
		c.releaseTree(cached)
		if proof != (i == 0) {
			t.Fatalf("run %d had verified empty rule proof = %t", i, proof)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

type reportingStartDriver struct {
	*countingDriver
	handle *reportingStartHandle
}

func (d reportingStartDriver) Open(_ context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	d.open.Add(1)
	if spec.Selection.BackendRef != "" {
		d.handle.ref = spec.Selection.BackendRef
	}
	return d.handle, nil
}

type reportingStartHandle struct {
	countingHandle
	deadline time.Time
	reports  int
	err      error
}

func (h *reportingStartHandle) Close(ctx context.Context) error {
	h.deadline, _ = ctx.Deadline()
	_ = h.countingHandle.Close(ctx)
	return h.err
}

func (h *reportingStartHandle) ReclaimScope() string {
	if h.backend.close.Load() == 1 {
		h.reports++
	}
	if h.err == nil {
		return proctree.Tree
	}
	return proctree.Unconfirmed
}

type plainStartDriver struct {
	*countingDriver
	handle *plainStartHandle
}

func (d plainStartDriver) Open(_ context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	d.open.Add(1)
	if spec.Selection.BackendRef != "" {
		d.handle.ref = spec.Selection.BackendRef
	}
	return d.handle, nil
}

type plainStartHandle struct {
	countingHandle
	deadline time.Time
	err      error
}

func (h *plainStartHandle) Close(ctx context.Context) error {
	h.deadline, _ = ctx.Deadline()
	_ = h.countingHandle.Close(ctx)
	return h.err
}

func TestReportingHandleCommitsCleanupFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		child    bool
		record   bool
		reporter bool
	}{
		{"root", false, true, true},
		{"child", true, true, true},
		{"generic root", false, false, true},
		{"generic child", true, false, true},
		{"plain root", false, false, false},
		{"plain child", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := t.TempDir(), t.TempDir()
			writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(3, 16, 0))
			backend := &countingDriver{caps: driver.Capabilities{Modes: []driver.Mode{driver.Agent}, Effects: driver.AllEffects, CanBeChild: true}}
			closeErr := errors.New("fixture cleanup failed")
			var (
				adapter driverAdapter
				reports func() int
			)
			if tc.reporter {
				h := &reportingStartHandle{countingHandle: countingHandle{backend: backend, ref: "fixture-reference"}, err: closeErr}
				adapter = testAdapter("reporter", reportingStartDriver{backend, h})
				reports = func() int { return h.reports }
			} else {
				h := &plainStartHandle{countingHandle: countingHandle{backend: backend, ref: "fixture-reference"}, err: closeErr}
				adapter = testAdapter("plain", plainStartDriver{backend, h})
				reports = func() int { return 0 }
			}
			history := v2DriverRules{}
			if tc.record {
				history[adapter.id] = v2DriverRule{canBeChild: true, reclaim: true}
			}
			log := session.NewMemoryTreeLog()
			calls := make(chan driverCall, 1)
			c := startRegistryCore(t, config, startOptions{
				log: log, drivers: []driverAdapter{adapter}, history: history, factory: registryTestEngine(calls),
			})
			var run localipc.StartTurnResult
			want := failed
			if tc.child {
				want = completed
				started, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
				run = started
				results, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{
					Spec: taskSpec(adapter.id, driver.Agent), Prompt: "child",
					Run: func(context.Context, AdmittedNode, driver.TurnOptions) (string, error) {
						return "", errors.New("parent callback replaced the selected driver")
					},
				}})
				finish()
				if err != nil || len(results) != 1 || !errors.Is(results[0].Err, closeErr) || errors.Is(results[0].Err, errStorage) {
					t.Fatalf("child cleanup = %+v, %v", results, err)
				}
			} else {
				var err error
				run, err = c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "root", Driver: &adapter.id})
				if err != nil {
					t.Fatal(err)
				}
			}
			waitTaskLease(t, c, run)
			requireStatus(t, c, localipc.RunParams(run), want)
			wantReports := 0
			if tc.reporter {
				wantReports = 1
			}
			if backend.open.Load() != 1 || backend.run.Load() != 1 || backend.close.Load() != 1 || reports() != wantReports {
				t.Fatalf("open %d, run %d, close %d, reports %d", backend.open.Load(), backend.run.Load(), backend.close.Load(), reports())
			}
			rows := readTree(t, log, run.TreeID)
			last := rows[len(rows)-1]
			var finish finishRecord
			if err := json.Unmarshal(last.Payload, &finish); err != nil || last.Type != runFinished || finish.State != want {
				t.Fatalf("missing root terminal: %+v, %v", last, err)
			}
			scope, cause := finish.ReclaimScope, finish.ReclaimError
			if tc.child {
				var end outputRecord
				for _, row := range rows {
					if row.Type == driverOutput {
						if err := json.Unmarshal(row.Payload, &end); err != nil {
							t.Fatal(err)
						}
					}
				}
				if end.Event.Type != "task_end" || end.Event.State != driver.TaskFailed || end.Event.Text != "turn_failed" || end.Failure == nil || !end.Failure.Valid() || scope != "" || cause != "" {
					t.Fatalf("unexpected child or parent terminal: %+v, %+v", end, finish)
				}
				scope, cause = end.ReclaimScope, end.ReclaimError
			}
			if tc.record && (scope != proctree.Unconfirmed || cause != "turn_failed") || !tc.record && (scope != "" || cause != "") {
				t.Fatalf("recorded reclamation = %q, %q", scope, cause)
			}
			if err := c.Close(); tc.record && err != nil || !tc.record && !errors.Is(err, closeErr) {
				t.Fatalf("Core.Close = %v", err)
			}
			cold := startRegistryCore(t, config, startOptions{log: log, history: history})
			requireStatus(t, cold, localipc.RunParams(run), want)
			if tc.record {
				// The same evidence without the publication rule is a forgery.
				unqualified := startTestCore(t, config, newTestListener(), log, noACPBackend(t))
				_, err := unqualified.Status(localipc.RunParams(run))
				requireCode(t, err, errStorage)
			}
		})
	}
}

func TestUnconfirmedStartClosesAndPreservesCleanupError(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(3, 16, 0))
	synctest.Test(t, func(t *testing.T) {
		log := session.NewMemoryTreeLog()
		mock := logHook{TreeLog: log, append: func(_ context.Context, _ string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
			return session.TreeEvent{Seq: seq + 1, Type: typ, Payload: raw, At: "2026-01-01T00:00:00Z"}, session.ErrTreeCommitUnknown
		}}
		backend := &countingDriver{caps: driver.Capabilities{Modes: []driver.Mode{driver.Agent}, Effects: driver.AllEffects}}
		closeErr := errors.New("fixture cleanup failed")
		h := &reportingStartHandle{countingHandle: countingHandle{backend: backend, ref: "fixture-reference"}, err: closeErr}
		c, err := start(t.Context(), config, startOptions{
			listen: newTestListener().listen, log: mock,
			drivers: []driverAdapter{testAdapter("reporter", reportingStartDriver{backend, h})},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		at := time.Now()
		start, err := c.StartTurn(localipc.StartTurnParams{
			Workspace: dir, Input: "never dispatched", Driver: new("reporter"), TimeoutMS: new(1000),
		})
		requireCode(t, err, errStorage)
		if !errors.Is(err, closeErr) || start != (localipc.StartTurnResult{}) ||
			backend.run.Load() != 0 || backend.close.Load() != 1 || h.reports != 1 || !h.deadline.Equal(at.Add(time.Second+closeGrace)) {
			t.Fatalf("unconfirmed start = %+v, %v, run %d, close %d, reports %d, deadline %v",
				start, err, backend.run.Load(), backend.close.Load(), h.reports, h.deadline)
		}
	})
}
