package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type historyInputProbe struct {
	*historyLogProbe
	reads int
}

func (l *historyInputProbe) ReadTreeInput(ctx context.Context, ref session.TreeInputRef) (string, error) {
	l.reads++
	return l.treeLog.ReadTreeInput(ctx, ref)
}

func historyInputParams(dir string, ref ParentRef) localipc.HistoryInputReadParams {
	return localipc.HistoryInputReadParams{
		Workspace: dir, TreeID: ref.TreeID, RunID: ref.RunID, TaskID: ref.TaskID, AdmissionSeq: ref.Seq, HeadSeq: ref.Seq,
	}
}

func requireHistoryInputError(t *testing.T, c *Core, p localipc.HistoryInputReadParams, want error) {
	t.Helper()
	if got, err := c.HistoryInputRead(t.Context(), p); err != want || got != (localipc.HistoryInputReadResult{}) {
		t.Fatalf("input at %d returned %d bytes, %v, want only %v", p.AdmissionSeq, len(got.Text), err, want)
	}
}

func requireHistoryInput(t *testing.T, c *Core, p localipc.HistoryInputReadParams, kind, state, text string) {
	t.Helper()
	if text == "" {
		requireHistoryInputError(t, c, p, errNotFound)
	} else {
		for p.Offset < len(text) {
			v, err := c.HistoryInputRead(t.Context(), p)
			if err != nil || !v.Matches(p) || !utf8.ValidString(v.Text) || len(v.Text) == 0 || len(v.Text) > 64<<10 ||
				v.NextOffset > len(text) || v.EOF != (v.NextOffset == len(text)) || v.Text != text[p.Offset:v.NextOffset] {
				t.Fatalf("chunk at %d returned %d bytes, next %d, eof %t, %v", p.Offset, len(v.Text), v.NextOffset, v.EOF, err)
			}
			p.Offset = v.NextOffset
		}
		v, err := c.HistoryInputRead(t.Context(), p)
		if err != nil || v != (localipc.HistoryInputReadResult{NextOffset: len(text), EOF: true}) {
			t.Fatalf("expected empty EOF at %d, got %d bytes, %v", len(text), len(v.Text), err)
		}
	}

	rows, err := c.log.ReadPage(t.Context(), p.TreeID, p.HeadSeq, p.AdmissionSeq, 1)
	if err != nil {
		t.Fatal(err)
	}
	record, err := decodeTreeRecord(rows[0])
	if err != nil {
		t.Fatal(err)
	}
	want := localipc.HistoryInput{Kind: kind, State: state, Bytes: len(text)}
	if len(text) <= 8<<10 {
		want.Text = text
	}
	got, err := c.projectHistoryInput(t.Context(), p.TreeID, rows[0].Seq, record)
	if err != nil || got == nil || *got != want {
		t.Fatalf("incorrect %s/%s projection at %d: %v", kind, state, p.AdmissionSeq, err)
	}
}

func TestHistoryInputReadColdRootAndFixedHead(t *testing.T) {
	for _, disk := range []bool{false, true} {
		t.Run(fmt.Sprintf("disk=%t", disk), func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeCoreConfig(t, config, "http://127.0.0.1")
			log := session.NewMemoryTreeLog()
			if disk {
				log = historyDiskLog(t, config)
			}
			hot := startTestCore(t, config, newTestListener(), handoffSeedLog{log}, memoryFactory)
			begin := func(input string, id *string) localipc.StartTurnResult {
				t.Helper()
				run, err := hot.StartTurn(localipc.StartTurnParams{Workspace: dir, SessionID: id, Input: input})
				if err != nil {
					t.Fatal(err)
				}
				waitTaskLease(t, hot, run)
				requireStatus(t, hot, localipc.RunParams(run), completed)
				return run
			}
			// The first 64 KiB boundary lands inside a four-byte rune.
			text := strings.Repeat("<", 65535) + "🌟" + strings.Repeat("界\x01\n\\\"&", 120000)
			root := begin(text, nil)
			first := historyInputParams(dir, ParentRef{TreeID: root.TreeID, RunID: root.RunID, TaskID: root.TreeID, Seq: 1})
			nextSeq := taskTreeView(t, hot, root.TreeID).Seq + 1
			next := begin("Authorization: Bearer private", &root.TreeID)
			last := historyInputParams(dir, ParentRef{TreeID: root.TreeID, RunID: next.RunID, TaskID: root.TreeID, Seq: nextSeq})
			if err := hot.Close(); err != nil {
				t.Fatal(err)
			}
			if disk {
				log = historyDiskLog(t, config)
			}
			probe := &historyInputProbe{historyLogProbe: &historyLogProbe{treeLog: log}}
			c := startTestCore(t, config, newTestListener(), probe, nil)
			bad := first
			bad.Workspace, bad.HeadSeq, bad.Offset = t.TempDir(), 999, -1
			requireHistoryInputError(t, c, bad, errNotFound)
			if probe.replays.Load() != 0 || probe.pages.Load() != 0 || probe.reads != 0 {
				t.Fatal("foreign workspace reached replay or input storage")
			}
			bad = last
			bad.HeadSeq = first.HeadSeq
			requireHistoryInputError(t, c, bad, errNotFound)
			requireHistoryInput(t, c, last, inputUser, inputWithheld, "")
			if probe.reads != 0 {
				t.Fatal("replay or unavailable input opened a private body")
			}
			requireHistoryInput(t, c, first, inputUser, inputRecorded, text)
			if probe.replays.Load() != 1 || probe.confirmations.Load() != 1 || c.snapshot != nil || len(c.workspaces) != 0 {
				t.Fatal("chunk reads repeated cold work or loaded runtime configuration")
			}
			for _, offset := range []int{-1, 65536, 65537, 65538, len(text) + 1} {
				bad = first
				bad.Offset = offset
				requireHistoryInputError(t, c, bad, errInvalidHistoryCursor)
			}
			bad = first
			bad.HeadSeq = 999
			requireHistoryInputError(t, c, bad, errInvalidHistoryCursor)
			bad.Workspace = "relative"
			requireHistoryInputError(t, c, bad, errInvalidWorkspace)
			if !disk {
				return
			}
			inputs := filepath.Join(config, "platform", "v2", "trees", root.TreeID, "inputs")
			files, err := os.ReadDir(inputs)
			if err != nil || len(files) != 1 {
				t.Fatalf("private files: %d, %v", len(files), err)
			}
			path := filepath.Join(inputs, files[0].Name())
			damaged := []byte(text)
			damaged[len(damaged)-1] = '!'
			if err := os.WriteFile(path, damaged, 0o600); err != nil {
				t.Fatal(err)
			}
			// A damaged final byte invalidates even the first chunk.
			requireHistoryInputError(t, c, first, errStorage)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			requireHistoryInputError(t, c, first, errStorage)
			row, err := log.FirstEvent(t.Context(), root.TreeID)
			if err != nil {
				t.Fatal(err)
			}
			record, err := decodeTreeRecord(row)
			if err != nil {
				t.Fatal(err)
			}
			before := probe.reads
			view, err := c.projectHistoryInput(t.Context(), root.TreeID, 1, record)
			if err != nil || view.Text != "" || view.Bytes != len(text) || probe.reads != before {
				t.Fatal("metadata projection opened a non-inline body")
			}
		})
	}
}

func TestHistoryInputReadReusedTask(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(2, 8, 0))
	log, calls := session.NewMemoryTreeLog(), make(chan driverCall, 1)
	c := startTestCore(t, config, newTestListener(), log, func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
		return inputEchoEngine{&testEngine{dir: dir, store: session.NewMemory(), run: controlledRunner(calls)}}, nil
	})
	dispatch := func(root driverCall, id, prompt string) localipc.HistoryInputReadParams {
		t.Helper()
		spec := taskSpec(driver.NativeID, driver.Agent)
		spec.TaskID = id
		out, err := root.tasks.Dispatch(root.ctx, []driver.TaskWork{{Spec: spec, Prompt: prompt}})
		if err != nil || len(out) != 1 || out[0].Err != nil || !out[0].Executed || id != "" && out[0].Node.TaskID != id {
			t.Fatalf("dispatch failed to admit expected task: %v", err)
		}
		return historyInputParams(dir, out[0].Node.ParentRef)
	}
	run, root, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir})
	inline := strings.Repeat("<", 8192)
	first := dispatch(root, "", inline)
	sibling := dispatch(root, "", "sibling")
	second := dispatch(root, first.TaskID, inline+"!")
	requireHistoryInput(t, c, first, inputDelegation, inputRecorded, inline)
	finish()
	waitTaskLease(t, c, run)
	run2, root2, finish2 := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, SessionID: &run.TreeID})
	prefix := strings.Repeat("界", session.MaxTreeInputBytes/3)
	third := dispatch(root2, first.TaskID, prefix+"🌟")
	hidden := dispatch(root2, first.TaskID, "data:image/png;base64,private")
	noPrompt, err := c.AdmitChild(root2.tasks.Parent, taskSpec(driver.NativeID, driver.Agent))
	if err != nil {
		t.Fatal(err)
	}
	finish2()
	waitTaskLease(t, c, run2)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	probe := &historyInputProbe{historyLogProbe: &historyLogProbe{treeLog: log}}
	cold := startTestCore(t, config, newTestListener(), probe, nil)
	first.HeadSeq = noPrompt.Seq
	for _, mutate := range []func(*localipc.HistoryInputReadParams){
		func(p *localipc.HistoryInputReadParams) { p.TreeID = session.NewID() },
		func(p *localipc.HistoryInputReadParams) { p.RunID = third.RunID },
		func(p *localipc.HistoryInputReadParams) { p.TaskID = sibling.TaskID },
		func(p *localipc.HistoryInputReadParams) { p.TaskID = p.TreeID },
		func(p *localipc.HistoryInputReadParams) { p.AdmissionSeq = sibling.AdmissionSeq },
		func(p *localipc.HistoryInputReadParams) { p.AdmissionSeq = third.AdmissionSeq },
		func(p *localipc.HistoryInputReadParams) { p.AdmissionSeq = 1 },
		func(p *localipc.HistoryInputReadParams) { p.AdmissionSeq = 2 },
	} {
		bad := first
		mutate(&bad)
		bad.Offset = -1
		requireHistoryInputError(t, cold, bad, errNotFound)
	}
	requireHistoryInput(t, cold, hidden, inputDelegation, inputWithheld, "")
	requireHistoryInput(t, cold, historyInputParams(dir, noPrompt.ParentRef), inputDelegation, inputUnrecorded, "")
	if probe.reads != 0 {
		t.Fatal("wrong identity or missing input reached the body store")
	}
	requireHistoryInput(t, cold, first, inputDelegation, inputRecorded, inline)
	requireHistoryInput(t, cold, second, inputDelegation, inputRecorded, inline+"!")
	requireHistoryInput(t, cold, third, inputDelegation, inputTruncated, prefix)
}

func TestHistoryInputReadLegacyAdmissionsIgnoreOrphans(t *testing.T) {
	config := t.TempDir()
	c, pipe, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer pipe.Close()
	log := c.log.(*session.TreeLog)
	id := session.NewID()
	root, child := treeInputFixture(t, id, 1)
	orphan := *root.Input.body
	root.InputVersion, root.Input, child.Input = 0, nil, nil
	raw, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	// Leave an intact body at the exact identity, without a committed reference.
	if _, err := log.AppendEvent(session.WithTreeInput(t.Context(), orphan), id, 0, runStarted, raw); err != nil {
		t.Fatal(err)
	}
	appendSelectionTestRow(t, log, id, 1, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running})
	appendSelectionTestRow(t, log, id, 2, taskAdmitted, child)
	appendSelectionTestRow(t, log, id, 3, taskState, taskStateRecord{RunID: root.RunID, TaskID: child.TaskID, Seq: 3, State: failed})
	appendSelectionTestRow(t, log, id, 4, runFinished, finishRecord{RunID: root.RunID, State: completed})
	if _, err := log.ReadTreeInput(t.Context(), orphan.Ref()); err != nil {
		t.Fatal(err)
	}
	p := historyInputParams(root.Workspace, ParentRef{TreeID: id, RunID: root.RunID, TaskID: id, Seq: 1})
	requireHistoryInput(t, c, p, inputUser, inputUnrecorded, "")
	p.TaskID, p.AdmissionSeq, p.HeadSeq = child.TaskID, 3, 5
	requireHistoryInput(t, c, p, inputDelegation, inputUnrecorded, "")
	if files, err := os.ReadDir(config); err != nil || len(files) != 0 || c.snapshot != nil || len(c.workspaces) != 0 {
		t.Fatalf("ephemeral query accessed disk or engine: %v, %v", files, err)
	}
}

func TestHistoryInputReadMissingInlineAndMismatchedBinding(t *testing.T) {
	id := session.NewID()
	root, child := treeInputFixture(t, id, 1)
	log := session.NewMemoryTreeLog()
	// Copy the committed description only, simulating a missing private file.
	appendSelectionTestRow(t, log, id, 0, runStarted, root)
	appendSelectionTestRow(t, log, id, 1, taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: 1, State: running})
	appendSelectionTestRow(t, log, id, 2, runFinished, finishRecord{RunID: root.RunID, State: completed})
	probe := &historyInputProbe{historyLogProbe: &historyLogProbe{treeLog: log}}
	c := startTestCore(t, t.TempDir(), newTestListener(), probe, nil)
	p := historyInputParams(root.Workspace, ParentRef{TreeID: id, RunID: root.RunID, TaskID: id, Seq: 1})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := c.HistoryInputRead(ctx, p); err != context.Canceled || got != (localipc.HistoryInputReadResult{}) || probe.reads != 0 {
		t.Fatal("cancelled request reached the body store or returned a result")
	}
	requireHistoryInputError(t, c, p, errStorage)
	if got, err := c.projectHistoryInput(t.Context(), id, 1, root); got != nil || err != errStorage || probe.reads != 2 {
		t.Fatal("missing inline body did not fail closed")
	}
	root.Input.Ref = child.Input.Ref
	child.Input.Kind = inputUser
	if got, err := c.projectHistoryInput(t.Context(), id, 1, root); got != nil || err != errStorage || probe.reads != 2 {
		t.Fatal("root projection followed another admission's reference")
	}
	if got, err := c.projectHistoryInput(t.Context(), id, 3, child); got != nil || err != errStorage || probe.reads != 2 {
		t.Fatal("child projection accepted the root source")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	requireHistoryInputError(t, c, p, errClosing)
}
