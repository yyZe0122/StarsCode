package core

import (
	"encoding/json"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func openTaskHistoryClient(t *testing.T, config string, ephemeral bool) (*Core, *coreclient.Client) {
	t.Helper()
	var c *Core
	var conn net.Conn
	if ephemeral {
		var err error
		c, conn, err = StartEphemeral(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		c.factory = memoryFactory
	} else {
		listener := newTestListener()
		c = startTestCore(t, config, listener, nil, memoryFactory)
		server, peer := net.Pipe()
		listener.incoming <- server
		conn = peer
	}
	client, err := coreclient.Open(t.Context(), conn, coreclient.Handshake{
		MinMinor: 7, MaxMinor: 7, Capabilities: []string{"tree", localipc.RootHistory, localipc.TaskHistory, localipc.TurnRules},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return c, client
}

func TestTaskHistoryIPCInputAndRestart(t *testing.T) {
	for _, mode := range []string{"persistent", "ephemeral"} {
		t.Run(mode, func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeCoreConfig(t, config, "http://127.0.0.1")
			before := indexFiles(t, config)
			memory := mode == "ephemeral"
			c, client := openTaskHistoryClient(t, config, memory)
			ctx := t.Context()
			// The first 64 KiB boundary splits a rune. Include JSON expansion
			// while staying within a single legal start_turn request.
			text := strings.Repeat("x", 65535) + "🌟" + strings.Repeat("界", 320000) + "<\x01&\n"
			run, _, err := client.StartTurn(ctx, localipc.StartTurnParams{Workspace: dir, Input: text})
			if err != nil {
				t.Fatal(err)
			}
			waitTaskLease(t, c, run)
			head := taskTreeView(t, c, run.TreeID).Seq
			if !memory {
				_ = client.Close()
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
				c, client = openTaskHistoryClient(t, config, false)
			}
			rp := localipc.RootHistoryParams{TreeID: run.TreeID, Workspace: dir, HeadSeq: head, RunID: run.RunID}
			plain, err := client.RootHistory(ctx, rp)
			if err != nil || len(plain.RootHistory.Records) != 2 || plain.RootHistory.Records[0].Input != nil {
				t.Fatalf("default history changed: %v", err)
			}
			rp.IncludeInput = true
			enhanced, err := client.RootHistory(ctx, rp)
			if err != nil || len(enhanced.RootHistory.Records) != 2 {
				t.Fatalf("enhanced history failed: %v", err)
			}
			want := localipc.HistoryInput{Kind: inputUser, State: inputRecorded, Bytes: len(text)}
			plain.RootHistory.Records[0].Input = &want
			if !reflect.DeepEqual(enhanced, plain) {
				t.Fatal("enhancement changed more than the original run.started input")
			}
			tp := localipc.TaskHistoryParams{TreeID: run.TreeID, TaskID: run.TreeID, Workspace: dir, HeadSeq: head, AdmissionSeq: new(int64(1))}
			result, err := client.TaskHistory(ctx, tp)
			if err != nil || !slices.Equal(taskHistoryTypes(result.TaskHistory.Records), []string{runStarted, taskState, runFinished}) ||
				*result.TaskHistory.Records[0].Input != want {
				t.Fatalf("root task history lost its input or lifecycle: %v", err)
			}
			ip := localipc.HistoryInputReadParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, TaskID: run.TreeID, AdmissionSeq: 1, HeadSeq: head}
			for {
				part, err := client.HistoryInputRead(ctx, ip)
				if err != nil || part.NextOffset <= ip.Offset || part.NextOffset > len(text) ||
					part.Text != text[ip.Offset:part.NextOffset] || part.EOF != (part.NextOffset == len(text)) {
					t.Fatalf("invalid input chunk at %d: %v", ip.Offset, err)
				}
				if part.EOF {
					break
				}
				ip.Offset = part.NextOffset
			}
			ip.Offset = 65536
			_, err = client.HistoryInputRead(ctx, ip)
			requireIndexError(t, err, "invalid_cursor")
			ip.Workspace = t.TempDir()
			_, err = client.HistoryInputRead(ctx, ip)
			requireIndexError(t, err, "not_found")
			if !memory && (c.snapshot != nil || len(c.workspaces) != 0) {
				t.Fatal("cold history opened configuration or an engine")
			}
			if memory && !reflect.DeepEqual(indexFiles(t, config), before) {
				t.Fatal("ephemeral history changed the configuration directory")
			}
		})
	}
}

// Use the published v2 bindings without opening any official executable.
func TestTaskHistoryIPCMixedDriverReplay(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	tree, middle, leaf := session.NewID(), session.NewID(), session.NewID()
	root := acpJournalStart(t, config, dir, tree, driver.NativeID)
	branch := acpJournalStart(t, config, dir, tree, codex.ID)
	branch.Selection.Permission = driver.AllEffects
	end := acpJournalStart(t, config, dir, tree, claude.ID)
	log := historyDiskLog(t, config)
	seq := int64(0)
	add := func(typ string, value any, in *inputRecord) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		if in != nil {
			ctx = session.WithTreeInput(ctx, *in.body)
		}
		if _, err := log.AppendEvent(ctx, tree, seq, typ, raw); err != nil {
			t.Fatal(err)
		}
		seq++
	}
	body := func(id, kind, text string) *inputRecord {
		t.Helper()
		in, err := session.NewTreeInput(tree, root.RunID, id, seq+1, text)
		if err != nil {
			t.Fatal(err)
		}
		return inputWithBody(kind, inputRecorded, in)
	}
	state := func(id string, admission int64, state string, children ...int64) {
		add(taskState, taskStateRecord{RunID: root.RunID, TaskID: id, Seq: admission, State: state, Children: children}, nil)
	}
	child := func(id, parent string, parentSeq int64, depth int, selection startRecord, prompt string) {
		in := body(id, inputDelegation, prompt)
		r := taskAdmissionRecord{
			RunID: root.RunID, TaskID: id, ParentID: parent, ParentSeq: parentSeq, Depth: depth,
			Op: "create", Source: hostTask, Selection: selection.Selection, WorktreeMode: inheritWorktree,
			SampledAt: utcTime(time.Now().UTC()), Remaining: *root.Budget, Budget: *root.Budget, Input: in,
		}
		r.Selection.BackendRef = ""
		add(taskAdmitted, r, in)
		admission := seq
		state(parent, parentSeq, waiting, admission)
		add(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &admission, Selection: selection.Selection, Rules: selection.Rules,
			Event: driver.Event{Type: "task_start", TaskID: id, Text: driver.RoleGeneral}}, nil)
	}
	root.InputVersion, root.Input = inputVersion, body(tree, inputUser, "用户提问")
	add(runStarted, root, root.Input)
	state(tree, 1, running)
	child(middle, tree, 1, 1, branch, "交给 Codex")
	child(leaf, middle, 3, 2, end, "交给 Claude")
	interaction := interactionRecord{
		RunID: root.RunID, TaskID: leaf, ID: "9", Kind: localipc.ApprovalKind,
		Lineage: []localipc.LineageEntry{{TaskID: tree, AdmissionSeq: 1}, {TaskID: middle, AdmissionSeq: 3}, {TaskID: leaf, AdmissionSeq: 6}},
	}
	add(interactionRequested, interactionRequestRecord{interactionRecord: interaction, Effects: new(driver.FileWrite)}, nil)
	add(interactionAnswered, interactionAnswerRecord{interactionRecord: interaction, Decision: new(driver.Deny)}, nil)
	state(leaf, 6, running)
	interaction.ID, interaction.Kind = "12", localipc.QuestionKind
	add(interactionRequested, interactionRequestRecord{interactionRecord: interaction, OptionCount: new(2), Multiple: new(false)}, nil)
	add(interactionAnswered, interactionAnswerRecord{interactionRecord: interaction}, nil)
	state(leaf, 6, running)
	for _, event := range []driver.Event{
		{Type: "tool_start", Tool: "ask_user", Text: "private question"},
		{Type: "tool_end", Tool: "ask_user", Text: "private answer"},
		{Type: "tool_end", Tool: "read", Text: "display"},
		{Type: "delta", Text: "leaf reply"},
	} {
		event.TaskID = leaf
		add(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: new(int64(6)), Event: event}, nil)
	}
	add(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: new(int64(6)), ReclaimScope: proctree.RootOnly, ReclaimError: "private reclaim",
		Event: driver.Event{Type: "task_end", TaskID: leaf, State: driver.TaskFailed, Text: "private raw failure"}}, nil)
	state(middle, 3, running)
	add(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: new(int64(3)), ReclaimScope: proctree.Tree,
		Event: driver.Event{Type: "task_end", TaskID: middle, State: driver.TaskCompleted, Text: completed}}, nil)
	state(tree, 1, running)
	add(runFinished, finishRecord{RunID: root.RunID, State: completed}, nil)

	c, client := openTaskHistoryClient(t, config, false)
	ctx := t.Context()
	p := localipc.TaskHistoryParams{TreeID: tree, TaskID: middle, Workspace: dir, HeadSeq: seq, AdmissionSeq: new(int64(3))}
	for _, tc := range []struct {
		change func(*localipc.TaskHistoryParams)
		code   string
	}{
		{func(p *localipc.TaskHistoryParams) { p.Workspace, p.HeadSeq = t.TempDir(), 0 }, "not_found"},
		{func(p *localipc.TaskHistoryParams) { p.HeadSeq, p.TaskID = seq+1, session.NewID() }, "invalid_cursor"},
		{func(p *localipc.TaskHistoryParams) { p.TaskID, p.BeforeSeq = leaf, new(seq+1) }, "not_found"},
		{func(p *localipc.TaskHistoryParams) { p.AdmissionSeq = new(int64(5)) }, "not_found"},
		{func(p *localipc.TaskHistoryParams) { p.HeadSeq = 2 }, "not_found"},
		{func(p *localipc.TaskHistoryParams) { p.AfterSeq = new(seq + 1) }, "invalid_cursor"},
	} {
		bad := p
		tc.change(&bad)
		_, err := client.TaskHistory(ctx, bad)
		requireIndexError(t, err, tc.code)
	}
	for _, node := range []struct {
		id, prompt string
		seq        int64
		types      []string
	}{
		{tree, "用户提问", 1, []string{runStarted, taskState, "child.admitted", taskState, taskState, runFinished}},
		{middle, "交给 Codex", 3, []string{taskAdmitted, "task_start", "child.admitted", taskState, taskState, "task_end"}},
		{leaf, "交给 Claude", 6, []string{taskAdmitted, "task_start", taskState, taskState, "tool_start", "tool_end", "tool_end", "delta", "task_end"}},
	} {
		p.TaskID, p.AdmissionSeq = node.id, &node.seq
		result, err := client.TaskHistory(ctx, p)
		got := result.TaskHistory.Records
		if err != nil || !slices.Equal(taskHistoryTypes(got), node.types) || got[0].Input.Text != node.prompt {
			t.Fatalf("history at %d: types=%v err=%v", node.seq, taskHistoryTypes(got), err)
		}
		raw, err := json.Marshal(result)
		if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), branch.Selection.BackendRef) ||
			strings.Contains(string(raw), "workspace") || strings.Contains(string(raw), "sha256") || strings.Contains(string(raw), "decision") {
			t.Fatal("non-display fields reached the history client")
		}
		if node.id == leaf && (got[6].Text != "display" || got[6].Tool != "read" || got[7].Text != "leaf reply" || got[8].State != failed) {
			t.Fatal("missing public tool result, assistant text or terminal state")
		}
		ip := localipc.HistoryInputReadParams{Workspace: dir, TreeID: tree, RunID: root.RunID, TaskID: node.id, AdmissionSeq: node.seq, HeadSeq: seq}
		part, err := client.HistoryInputRead(ctx, ip)
		if err != nil || !part.EOF || part.Text != node.prompt {
			t.Fatalf("input at %d did not round-trip: %v", node.seq, err)
		}
		ip.RunID = session.NewID()
		_, err = client.HistoryInputRead(ctx, ip)
		requireIndexError(t, err, "not_found")
	}
	rp := localipc.RootHistoryParams{Workspace: dir, TreeID: tree, HeadSeq: seq, IncludeInput: true}
	got, err := client.RootHistory(ctx, rp)
	if err != nil || len(got.RootHistory.Records) != 2 || got.RootHistory.Records[0].Input.Text != "用户提问" {
		t.Fatalf("inline enhanced root: %v", err)
	}
	if c.snapshot != nil || len(c.workspaces) != 0 {
		t.Fatal("cold task history initialized a backend")
	}
}

func TestTaskHistoryIPCMissingInlineBody(t *testing.T) {
	config := t.TempDir()
	c, client := openTaskHistoryClient(t, config, true)
	log := c.log.(*session.TreeLog)
	tree := session.NewID()
	root, _ := treeInputFixture(t, tree, 1)
	appendSelectionTestRow(t, log, tree, 0, runStarted, root)
	appendSelectionTestRow(t, log, tree, 1, taskState, taskStateRecord{RunID: root.RunID, TaskID: tree, Seq: 1, State: running})
	appendSelectionTestRow(t, log, tree, 2, runFinished, finishRecord{RunID: root.RunID, State: completed})
	rp := localipc.RootHistoryParams{Workspace: root.Workspace, TreeID: tree, HeadSeq: 3}
	plain, err := client.RootHistory(t.Context(), rp)
	if err != nil || len(plain.RootHistory.Records) != 2 || plain.RootHistory.Records[0].Input != nil {
		t.Fatal("default history depended on a private body")
	}
	rp.IncludeInput = true
	_, err = client.RootHistory(t.Context(), rp)
	requireIndexError(t, err, "storage_error")
	p := localipc.TaskHistoryParams{Workspace: root.Workspace, TreeID: tree, TaskID: tree, HeadSeq: 3}
	_, err = client.TaskHistory(t.Context(), p)
	requireIndexError(t, err, "storage_error")
	p.AfterSeq = new(int64(1))
	if _, err = client.TaskHistory(t.Context(), p); err != nil {
		t.Fatalf("excluded admission still read a private body: %v", err)
	}
}
