package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func requireAdmissionInput(t *testing.T, log *session.TreeLog, ref ParentRef, state, text string) {
	t.Helper()
	row := readTree(t, log, ref.TreeID)[ref.Seq-1]
	record, err := decodeTreeRecord(row)
	if err != nil || bytes.Contains(row.Payload, []byte("SENSITIVE")) {
		t.Fatalf("invalid or exposed input at %d: %v", ref.Seq, err)
	}
	var in *inputRecord
	if ref.TaskID == ref.TreeID {
		start, ok := record.(startRecord)
		if !ok || start.RunID != ref.RunID || start.InputVersion != 1 || start.Input == nil || start.Input.Kind != inputUser {
			t.Fatalf("missing root input at %d", ref.Seq)
		}
		in = start.Input
	} else {
		task, ok := record.(taskAdmissionRecord)
		if !ok || task.RunID != ref.RunID || task.TaskID != ref.TaskID || task.Input == nil || task.Input.Kind != inputDelegation {
			t.Fatalf("missing delegation at %d", ref.Seq)
		}
		in = task.Input
	}
	if in.State != state || (in.Ref == nil) != (text == "") {
		t.Fatalf("wrong input state or reference at %d: %s", ref.Seq, in.State)
	}
	if in.Ref != nil {
		r := *in.Ref
		if r.TreeID != ref.TreeID || r.RunID != ref.RunID || r.TaskID != ref.TaskID || r.AdmissionSeq != ref.Seq || r.Bytes != len(text) {
			t.Fatalf("misbound input at %d", ref.Seq)
		}
		if got, err := log.ReadTreeInput(t.Context(), r); err != nil || got != text {
			t.Fatalf("private input at %d returned %d bytes, want %d: %v", ref.Seq, len(got), len(text), err)
		}
	}
}

func TestInputAdmissionRootResumeAndHandoff(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":"http://127.0.0.1","apiKey":"synthetic-test-key"},"models":{"model":{}}}}}`)
	target := &interactionDriver{calls: make(chan interactionInvocation, 1)}
	history := v2DriverRules{"target": {hostTasks: true, handoff: true}}
	c := startRegistryCore(t, config, startOptions{
		log: handoffSeedLog{historyDiskLog(t, config)}, factory: memoryFactory, history: history,
		drivers: []driverAdapter{testAdapter("target", rootViewHandoffDriver{target})},
	})
	begin := func(p localipc.StartTurnParams) localipc.StartTurnResult {
		t.Helper()
		run, err := c.StartTurn(p)
		if err != nil {
			t.Fatal(err)
		}
		if p.Handoff != nil {
			call := <-target.calls
			if err := call.opts.HandoffApplied(call.opts.Handoff.SHA256()); err != nil {
				t.Fatal(err)
			}
			call.finish <- struct{}{}
		}
		waitTaskLease(t, c, run)
		requireStatus(t, c, localipc.RunParams(run), completed)
		return run
	}
	first := " \tSENSITIVE-中文\n\"\\<>&\r\n" + strings.Repeat("<\n", (session.MaxTreeInputBytes-64)/2)
	root := begin(localipc.StartTurnParams{Workspace: dir, Input: first})
	resumeSeq := taskTreeView(t, c, root.TreeID).Seq + 1
	p := localipc.StartTurnParams{Workspace: dir, SessionID: &root.TreeID, Input: strings.Repeat("x", session.MaxTreeInputBytes+1)}
	_, err := c.StartTurn(p)
	requireCode(t, err, "invalid_input")
	p.Input = "SENSITIVE-续轮 synthetic-test-key"
	resumed := begin(p)
	to := localipc.PrepareHandoffParams{Workspace: dir, TreeID: root.TreeID, Driver: "target", Model: "test/model",
		Body: new("SENSITIVE-handoff Authorization: Bearer synthetic")}
	_, err = c.PrepareHandoff(to)
	taskFailure(t, err, driver.InvalidHandoff)
	to.Body = new("SENSITIVE-handoff")
	prepared, err := c.PrepareHandoff(to)
	if err != nil {
		t.Fatal(err)
	}
	const request = "  SENSITIVE-交接后的请求\n"
	switched := begin(confirmedHandoff(to, prepared, request))
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	log := historyDiskLog(t, config)
	cold := startRegistryCore(t, config, startOptions{log: log, history: history})
	requireStatus(t, cold, localipc.RunParams(switched), completed)
	ref := ParentRef{TreeID: root.TreeID, RunID: root.RunID, TaskID: root.TreeID, Seq: 1}
	requireAdmissionInput(t, log, ref, inputRecorded, first)
	ref.RunID, ref.Seq = resumed.RunID, resumeSeq
	requireAdmissionInput(t, log, ref, inputWithheld, "")
	ref.RunID, ref.Seq = switched.RunID, prepared.BaseSeq+1
	requireAdmissionInput(t, log, ref, inputRecorded, request)
	files, err := os.ReadDir(filepath.Join(config, "platform", "v2", "trees", root.TreeID, "inputs"))
	if err != nil || len(files) != 2 {
		t.Fatalf("got %d private files, want only two recorded requests: %v", len(files), err)
	}
}

func TestInputAdmissionNativeRequest(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	provider := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ selectionWireRequest, user string, last providerapi.Message) {
		switch {
		case last.Role == providerapi.RoleTool:
			writeSelectionReply(w, "finished")
		case user == "Expanded SENSITIVE-请求":
			writeSelectionReply(w, "", worktreeTask("delegate", `{"prompt":"SENSITIVE-指令","kind":"explore","independent":true}`))
		case user == "SENSITIVE-指令":
			writeSelectionReply(w, "leaf result")
		default:
			t.Error("unexpected Native request")
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	chat := strings.Replace(taskTreeChat(2, 4, 16), "{", `{"commands":{"edit":{"template":"Expanded $ARGUMENTS"}},`, 1)
	writeTaskTreeConfig(t, config, provider.URL, chat)
	writeCoreRule(t, config, "AGENTS.md", "SENSITIVE-rules")
	log, l := session.NewMemoryTreeLog(), newTestListener()
	c := startTestCore(t, config, l, log, openNative)
	p := localipc.StartTurnParams{Workspace: dir, Input: "/edit SENSITIVE-请求"}
	run := resultWire[localipc.StartTurnResult](t, callWire(t, connectTest(t, l), "start", "start_turn", p), "start")
	awaitTurn(t, l, run, completed)
	ref := ParentRef{TreeID: run.TreeID, RunID: run.RunID, TaskID: run.TreeID, Seq: 1}
	requireAdmissionInput(t, log, ref, inputRecorded, p.Input)
	view := taskTreeView(t, c, run.TreeID)
	if len(view.TreeState) != 2 || view.TreeState[1].State != completed {
		t.Fatal("Native did not finish the delegated task")
	}
	for _, row := range readTree(t, log, run.TreeID) {
		if row.Type == taskAdmitted {
			ref.TaskID, ref.Seq = view.TreeState[1].TaskID, row.Seq
			requireAdmissionInput(t, log, ref, inputRecorded, "SENSITIVE-指令")
			return
		}
	}
	t.Fatal("missing Native task admission")
}

// Echo the prompt that reached the executor, independently of the archive.
type inputEchoEngine struct{ *testEngine }

func (inputEchoEngine) RunHostedTask(_ context.Context, _ driver.AdmittedNode, prompt string, _ bool, opts driver.TurnOptions) (string, error) {
	_, err := opts.TaskStarted(emptyTaskRules())
	return prompt, err
}

func TestInputAdmissionDelegations(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(2, 8, 0))
	log, calls := session.NewMemoryTreeLog(), make(chan driverCall, 1)
	c := startTestCore(t, config, newTestListener(), log, func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
		return inputEchoEngine{&testEngine{dir: dir, store: session.NewMemory(), run: controlledRunner(calls)}}, nil
	})
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	defer finish()
	spec := taskSpec(driver.NativeID, driver.Agent)
	prefix := strings.Repeat("界", session.MaxTreeInputBytes/3)
	exact := prefix + "!"
	for _, tc := range []struct{ prompt, state, stored string }{
		{" SENSITIVE-委派\n", inputRecorded, " SENSITIVE-委派\n"},
		{exact, inputRecorded, exact},
		{prefix + "🌟尾", inputTruncated, prefix},
		{exact + "尾", inputTruncated, exact},
		{exact + "\nAuthorization: Bearer SENSITIVE-hidden", inputWithheld, ""},
	} {
		results, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Spec: spec, Prompt: tc.prompt}})
		if err != nil || len(results) != 1 || results[0].Err != nil || !results[0].Executed || results[0].Text != tc.prompt {
			t.Fatalf("executor did not receive the original %d-byte prompt: %v", len(tc.prompt), err)
		}
		node := results[0].Node
		if spec.TaskID != "" && node.TaskID != spec.TaskID {
			t.Fatal("resume changed task identity")
		}
		spec.TaskID = node.TaskID
		requireAdmissionInput(t, log, node.ParentRef, tc.state, tc.stored)
	}
	only, err := c.AdmitChild(root.tasks.Parent, taskSpec(driver.NativeID, driver.Agent))
	if err != nil {
		t.Fatal(err)
	}
	requireAdmissionInput(t, log, only.ParentRef, inputUnrecorded, "")
	finish()
	waitTaskLease(t, c, run)
	requireStatus(t, c, localipc.RunParams(run), completed)
}

func TestInputAdmissionCancelledBeforeCommit(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(2, 8, 0))
	log := historyDiskLog(t, config)
	c, _, calls := startTaskTreeCore(t, config, handoffSeedLog{log}, session.NewMemory())
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	defer finish()
	before := taskTreeView(t, c, run.TreeID).Seq
	ctx, cancel := context.WithCancel(root.ctx)
	defer cancel()
	// Cancel during budget sampling, after dispatch has checked the context.
	armed := false
	root.tasks.BindMeter(func(ParentRef) (driver.BudgetSample, bool) {
		if armed {
			cancel()
		}
		return driver.BudgetSample{}, false
	})
	armed = true
	results, err := root.tasks.Dispatch(ctx, []driver.TaskWork{{Spec: taskSpec(driver.NativeID, driver.Agent), Prompt: "never run"}})
	if !errors.Is(err, context.Canceled) || len(results) != 1 || !errors.Is(results[0].Err, context.Canceled) || results[0].Executed {
		t.Fatalf("unexpected cancelled dispatch: %+v, %v", results, err)
	}
	files, err := os.ReadDir(filepath.Join(config, "platform", "v2", "trees", run.TreeID, "inputs"))
	if err != nil || len(files) != 1 || taskTreeView(t, c, run.TreeID).Seq != before {
		t.Fatalf("cancelled admission wrote a row or body: %d files, %v", len(files), err)
	}
}

func TestInputAdmissionRootConfirmationFailure(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeCoreConfig(t, config, "http://127.0.0.1")
	log, calls := session.NewMemoryTreeLog(), make(chan driverCall, 1)
	hook := logHook{TreeLog: log}
	hook.append = func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
		row, err := log.AppendEvent(ctx, id, seq, typ, raw)
		if err == nil && typ == runStarted {
			return row, session.ErrTreeCommitUnknown
		}
		return row, err
	}
	failure := errors.New("failed to confirm admission")
	var treeID string
	hook.confirm = func(_ context.Context, id string, candidate session.TreeEvent) (session.TreeEvent, error) {
		treeID = id
		record, err := decodeTreeRecord(candidate)
		start, ok := record.(startRecord)
		if err != nil || !ok || start.Input == nil || start.Input.Ref == nil {
			t.Fatal("confirmation lost the input reference")
		}
		return session.TreeEvent{}, failure
	}
	c := startRegistryCore(t, config, startOptions{log: hook, factory: registryTestEngine(calls)})
	run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "SENSITIVE-pending"})
	requireCode(t, err, errStorage)
	if !errors.Is(err, failure) || run != (localipc.StartTurnResult{}) || len(calls) != 0 {
		t.Fatalf("unconfirmed root dispatched or lost its error: %+v, %v", run, err)
	}
	tree := c.tree(treeID)
	defer c.releaseTree(tree)
	if tree.lease.Load() != nil || tree.seeded || tree.state.view.Seq != 0 || c.active != 0 {
		t.Fatal("unconfirmed root advanced the tree or retained its lease or activity")
	}
}
