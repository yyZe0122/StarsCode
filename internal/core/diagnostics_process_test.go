package core

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type processDiagnostic struct {
	op     diagnostics.Operation
	result diagnostics.Result
	scope  string
	driver string
}

func requireProcessDiagnostics(t *testing.T, c *Core, want ...processDiagnostic) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(c.configDir, "platform", "v2", "logs", "diag-1.jsonl"))
	if err != nil || bytes.Contains(data, []byte("SENSITIVE")) {
		t.Fatalf("missing or unredacted process diagnostics: %v", err)
	}
	var got []processDiagnostic
	for line := range bytes.Lines(data) {
		e, err := diagnostics.DecodeLine(line)
		if err != nil {
			t.Fatal(err)
		}
		if e.Operation != diagnostics.WorktreeGit && e.Operation != diagnostics.Reclaim {
			continue
		}
		live, err := c.LogsLive(e.Seq)
		fields := diagnostics.Fields{InstanceID: c.InstanceID(), Attrs: diagnostics.Attrs{ReclaimScope: e.Attrs.ReclaimScope, Driver: e.Attrs.Driver}}
		if err != nil || live.IngressDropped != 0 || live.Entry != e || e.Fields != fields {
			t.Fatalf("unexpected stored or live entry at %d: %v", e.Seq, err)
		}
		got = append(got, processDiagnostic{e.Operation, e.Result, e.Attrs.ReclaimScope, e.Attrs.Driver})
	}
	if !slices.Equal(got, want) {
		t.Fatalf("process diagnostics = %+v, want %+v", got, want)
	}
}

func TestProcessDiagnosticsGit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "SENSITIVE-repo")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	startErr := errors.New("SENSITIVE-git-start")
	c, _ := startWorktreeFixtureCore(t, configHome(t), session.NewMemoryTreeLog(), worktreeTestHooks{
		command: func(cmd *exec.Cmd) {
			switch cmd.Args[len(cmd.Args)-1] {
			case "SENSITIVE-cancel":
				cancel()
			case "SENSITIVE-start":
				cmd.Err = startErr
			}
		},
	})
	if _, err := c.worktreeGit(t.Context(), dir, nil, "init", "-q", "--template="); err != nil {
		t.Fatal(err)
	}
	out, err := c.worktreeGit(t.Context(), dir, nil, "rev-parse", "--show-toplevel")
	if err != nil || !bytes.Contains(out, []byte("SENSITIVE-repo")) {
		t.Fatalf("Git output = %q, %v", out, err)
	}
	_, err = c.worktreeGit(t.Context(), dir, nil, "show", "SENSITIVE-revision")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || !strings.Contains(err.Error(), "SENSITIVE-revision") || errors.Is(err, errGitWritersUnconfirmed) {
		t.Fatalf("Git failure changed: %v", err)
	}
	if _, err := c.worktreeGit(t.Context(), dir, nil, "show", "SENSITIVE-start"); !errors.Is(err, startErr) {
		t.Fatalf("start failure changed: %v", err)
	}
	// The first call is cancelled at launch. The second never attempts a command.
	for range 2 {
		if _, err := c.worktreeGit(ctx, dir, nil, "show", "SENSITIVE-cancel"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Git cancellation changed: %v", err)
		}
	}
	call := &scheduledCall{cleanup: &callCleanup{core: c, done: make(chan struct{})}}
	call.cleanup.tightenLocked(time.Now().Add(-time.Second))
	_, err = c.runWorktreeGit(t.Context(), call, dir, nil, "rev-parse", "--show-toplevel")
	if !errors.Is(err, errGitWritersUnconfirmed) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("missing checkout cutoff failure: %v", err)
	}
	tree := processDiagnostic{diagnostics.Reclaim, diagnostics.OK, proctree.Tree, ""}
	ok := processDiagnostic{op: diagnostics.WorktreeGit, result: diagnostics.OK}
	failedGit := processDiagnostic{op: diagnostics.WorktreeGit, result: diagnostics.Failed}
	requireProcessDiagnostics(t, c, tree, ok, tree, ok, tree, failedGit, failedGit,
		tree, processDiagnostic{op: diagnostics.WorktreeGit, result: diagnostics.Cancelled},
		processDiagnostic{diagnostics.Reclaim, diagnostics.ReclaimIncomplete, proctree.Unconfirmed, ""},
		processDiagnostic{op: diagnostics.WorktreeGit, result: diagnostics.DeadlineExceeded})
}

type processDiagnosticDriver struct {
	*countingDriver
	handle    *reportingStartHandle
	err       error
	resumeErr error
}

func (d processDiagnosticDriver) Open(_ context.Context, spec driver.TurnSpec) (driver.Handle, error) {
	d.open.Add(1)
	if d.handle == nil {
		return nil, d.err
	}
	if spec.Selection.BackendRef != "" {
		d.handle.ref = spec.Selection.BackendRef
	}
	return d.handle, d.err
}

func (d processDiagnosticDriver) Resume(_ context.Context, ref string, _ driver.TurnSpec) (driver.Handle, error) {
	d.resume.Add(1)
	return countingHandle{backend: d.countingDriver, ref: ref}, d.resumeErr
}

func TestProcessDiagnosticsDriver(t *testing.T) {
	cleanup := &proctree.CleanupError{Process: "SENSITIVE-probe", Result: proctree.Termination{
		Scope: proctree.Unconfirmed, Err: errors.New("SENSITIVE-process"),
	}}
	startErr := errors.Join(errors.New("SENSITIVE-launch"), cleanup)
	for _, tc := range []struct {
		name   string
		child  bool
		start  error
		close  error
		report bool
	}{
		{"root closed then failed resume", false, nil, nil, true},
		{"child closed", true, nil, cleanup, true},
		{"root startup", false, startErr, nil, false},
		{"child startup", true, startErr, nil, false},
		{"root startup with handle", false, startErr, cleanup, true},
		{"child startup with handle", true, startErr, cleanup, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(3, 16, 0))
			backend := &countingDriver{caps: driver.Capabilities{
				Modes: []driver.Mode{driver.Agent}, Effects: driver.AllEffects, CanBeChild: true, NativeResume: true,
			}}
			d := processDiagnosticDriver{countingDriver: backend, err: tc.start, resumeErr: startErr}
			h := &reportingStartHandle{countingHandle: countingHandle{backend: backend, ref: "SENSITIVE-ref"}, err: tc.close}
			if tc.report {
				d.handle = h
			}
			adapter := testAdapter("SENSITIVE-driver", d)
			calls := make(chan driverCall, 1)
			c := startRegistryCore(t, config, startOptions{
				log: session.NewMemoryTreeLog(), drivers: []driverAdapter{adapter}, factory: registryTestEngine(calls),
				history: v2DriverRules{adapter.id: {canBeChild: true, reclaim: true}},
			})
			var rootID string
			if tc.child {
				run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
				results, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Spec: taskSpec(adapter.id, driver.Agent), Prompt: "SENSITIVE-child"}})
				finish()
				if err != nil || len(results) != 1 || !errors.Is(results[0].Err, cleanup) ||
					errors.Is(results[0].Err, errStorage) || errors.Is(results[0].Err, driver.BindingMismatch) {
					t.Fatalf("child outcome = %+v, %v", results, err)
				}
				waitTaskLease(t, c, run)
				requireStatus(t, c, localipc.RunParams(run), completed)
			} else {
				run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "SENSITIVE-root", Driver: &adapter.id})
				if tc.start == nil {
					if err != nil {
						t.Fatal(err)
					}
					waitTaskLease(t, c, run)
					requireStatus(t, c, localipc.RunParams(run), completed)
					rootID = run.TreeID
				} else if !errors.Is(err, tc.start) || run != (localipc.StartTurnResult{}) {
					t.Fatalf("failed start = %+v, %v", run, err)
				}
			}
			var runs, closes int32
			if tc.start == nil {
				runs = 1
			}
			if tc.report {
				closes = 1
			}
			if backend.open.Load() != 1 || backend.run.Load() != runs || backend.close.Load() != closes || h.reports != int(closes) {
				t.Fatalf("open %d, run %d, close %d, reports %d", backend.open.Load(), backend.run.Load(), backend.close.Load(), h.reports)
			}
			want := processDiagnostic{diagnostics.Reclaim, diagnostics.ReclaimIncomplete, proctree.Unconfirmed, ""}
			if rootID != "" {
				// Resume returns a plain handle and startup evidence. Its Close
				// cannot supply a scope, so retain the only typed result.
				run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "SENSITIVE-resume", SessionID: &rootID})
				if !errors.Is(err, startErr) || run != (localipc.StartTurnResult{}) || backend.resume.Load() != 1 ||
					backend.run.Load() != 1 || backend.close.Load() != 2 {
					t.Fatalf("resume = %+v, %v, runs %d, closes %d", run, err, backend.run.Load(), backend.close.Load())
				}
				requireProcessDiagnostics(t, c, processDiagnostic{diagnostics.Reclaim, diagnostics.OK, proctree.Tree, ""}, want)
				return
			}
			requireProcessDiagnostics(t, c, want)
		})
	}
}

type processDiagnosticHandle struct {
	plainStartHandle
	scope string
}

func (h *processDiagnosticHandle) ReclaimScope() string { return h.scope }

func TestProcessDiagnosticsCloseEvidence(t *testing.T) {
	c := startRegistryCore(t, configHome(t), startOptions{log: session.NewMemoryTreeLog()})
	stream := errors.New("SENSITIVE-stream: reclaim fake (root_only)")
	h := &processDiagnosticHandle{plainStartHandle: plainStartHandle{countingHandle: countingHandle{backend: &countingDriver{}}, err: stream}, scope: proctree.Tree}
	var finish finishRecord
	if err := c.closeHandle(t.Context(), h, "acp", &finish); err != stream || finish.ReclaimScope != proctree.Tree || finish.ReclaimError != "" {
		t.Fatalf("stream error changed reclamation: %+v, %v", finish, err)
	}
	drain := &proctree.CleanupError{Process: "SENSITIVE-drain", Result: proctree.Termination{Scope: proctree.Tree, Err: context.DeadlineExceeded}}
	h.err = errors.Join(stream, drain)
	if err := c.closeHandle(t.Context(), h, "claude", &finish); err != h.err || finish.ReclaimError != drain.Error() {
		t.Fatalf("lost drain evidence: %+v, %v", finish, err)
	}
	h.scope, h.err = proctree.RootOnly, stream
	if err := c.closeHandle(t.Context(), h, "codex", &finish); err != stream || finish.ReclaimError != stream.Error() {
		t.Fatalf("lost root-only evidence: %+v, %v", finish, err)
	}
	if err := c.closeHandle(t.Context(), &h.plainStartHandle, driver.NativeID, nil); err != stream {
		t.Fatalf("plain handle error changed: %v", err)
	}
	h.err = errors.Join(stream, drain)
	if err := c.closeHandle(t.Context(), &h.plainStartHandle, "acp", nil); err != h.err {
		t.Fatalf("plain handle cleanup changed: %v", err)
	}
	requireProcessDiagnostics(t, c,
		processDiagnostic{diagnostics.Reclaim, diagnostics.OK, proctree.Tree, "acp"},
		processDiagnostic{diagnostics.Reclaim, diagnostics.ReclaimIncomplete, proctree.Tree, "claude"},
		processDiagnostic{diagnostics.Reclaim, diagnostics.ReclaimIncomplete, proctree.RootOnly, "codex"},
		processDiagnostic{diagnostics.Reclaim, diagnostics.ReclaimIncomplete, proctree.Tree, "acp"})
}
