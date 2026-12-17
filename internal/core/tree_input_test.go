package core

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Remove the exact private values from the committed bytes independently
// of Core's typed projection. All remaining public bytes must match.
func expectedTreePayload(t *testing.T, row session.TreeEvent) json.RawMessage {
	t.Helper()
	if row.Type == backendProgress || row.Type == contextChanged || row.Type == modelCalled || row.Type == modelMeasured {
		return json.RawMessage(`{}`)
	}
	if row.Type != runStarted && row.Type != taskAdmitted && row.Type != driverOutput {
		return row.Payload
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(row.Payload, &fields); err != nil {
		t.Fatal(err)
	}
	payload := row.Payload
	for _, name := range []string{"prompt_language", "official_scope", "session_binding", "candidate_count", "codex_tools_sha256", "shared"} {
		if value := fields[name]; value != nil {
			before, after, found := bytes.Cut(payload, []byte(`,"`+name+`":`+string(value)))
			if !found {
				t.Fatalf("invalid %s at seq %d", name, row.Seq)
			}
			payload = append(bytes.Clone(before), after...)
		}
	}
	input := fields["input"]
	if input == nil && fields["input_version"] == nil {
		return payload
	}
	suffix := `,"input":` + string(input) + "}"
	if row.Type == runStarted {
		suffix = `,"input_version":1` + suffix
	}
	public, ok := bytes.CutSuffix(payload, []byte(suffix))
	if !ok || len(input) == 0 || input[0] != '{' || row.Type == taskAdmitted && fields["input_version"] != nil {
		t.Fatalf("invalid private fields at seq %d", row.Seq)
	}
	return append(bytes.Clone(public), '}')
}

func treeInputFixture(t *testing.T, treeID string, seq int64) (startRecord, taskAdmissionRecord) {
	t.Helper()
	root := latestRootStart(t, t.TempDir())
	root.Selection = recordedRuleSelection(treeID, driver.AllEffects)
	root.Rules = new(rulesRecord(emptyTaskRules()))
	root.Limits, root.Budget = &treeLimits{MaxDepth: 2, MaxTreeNodes: 4}, &budgetRecord{Duration: time.Minute}
	root.SchedulerVersion, root.WorktreeVersion, root.InteractionVersion = schedulerVersion, worktreeVersion, interactionVersion
	root.InputVersion = inputVersion
	body, err := session.NewTreeInput(treeID, root.RunID, treeID, seq, "SENSITIVE-用户输入")
	if err != nil {
		t.Fatal(err)
	}
	root.Input = inputWithBody(inputUser, inputRecorded, body)
	id := session.NewID()
	body, err = session.NewTreeInput(treeID, root.RunID, id, seq+2, "SENSITIVE-委派指令")
	if err != nil {
		t.Fatal(err)
	}
	return root, taskAdmissionRecord{
		RunID: root.RunID, TaskID: id, ParentID: treeID, ParentSeq: seq, Depth: 1, Op: "create", Source: hostTask,
		Selection: recordedRuleSelection(id, driver.FileWrite), SampledAt: utcTime(time.Now().UTC()),
		Remaining: *root.Budget, Budget: *root.Budget, WorktreeMode: inheritWorktree,
		Input: inputWithBody(inputDelegation, inputRecorded, body),
	}
}

func TestTreeInputStrictFields(t *testing.T) {
	root, child := treeInputFixture(t, session.NewID(), 1)
	root.PromptLanguage = "zh"
	for typ, record := range map[string]any{runStarted: root, taskAdmitted: child} {
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		reject := func(from, to string) {
			t.Helper()
			at := bytes.LastIndex(raw, []byte(from))
			if at < 0 {
				t.Fatalf("missing %s field %s", typ, from)
			}
			bad := append(bytes.Clone(raw[:at]), to...)
			bad = append(bad, raw[at+len(from):]...)
			if !json.Valid(bad) {
				t.Fatalf("invalid %s mutation %s", typ, to)
			}
			if _, err := decodeTreeRecord(session.TreeEvent{Type: typ, Payload: bad}); err == nil {
				t.Fatalf("%s accepted %s", typ, to)
			}
		}
		for _, key := range []string{"input", "kind", "state", "ref", "tree_id", "run_id", "task_id", "admission_seq", "bytes", "sha256"} {
			field := `"` + key + `":`
			var value json.RawMessage
			if err := json.NewDecoder(bytes.NewReader(raw[bytes.LastIndex(raw, []byte(field))+len(field):])).Decode(&value); err != nil {
				t.Fatal(err)
			}
			pair := field + string(value)
			reject(field, `"`+strings.ToUpper(key)+`":`)
			reject(field, pair+`,`+field)
			reject(field, `"unknown":0,`+field)
			reject(pair, field+`null`)
			if key != "input" && key != "ref" {
				if key == "sha256" {
					reject(","+pair, "")
				} else {
					reject(pair+",", "")
				}
			}
		}
		if typ == runStarted {
			for _, value := range []string{`""`, "null", "0", `"system"`, `"zh-CN"`, `"en","prompt_language":"zh"`} {
				reject(`"prompt_language":"zh"`, `"prompt_language":`+value)
			}
			for _, value := range []string{"0", "2", "-1", "null", "1.0", `"1"`, `1,"input_version":1`} {
				reject(`"input_version":1`, `"input_version":`+value)
			}
		} else {
			reject(`"input":`, `"input_version":1,"input":`)
		}
	}
}

func TestTreeInputAdmissionChecks(t *testing.T) {
	treeID := session.NewID()
	root, child := treeInputFixture(t, treeID, 1)
	empty := emptyTree(treeID)
	history := publishedV2DriverRules
	advance := func(s *treeState, record any) {
		t.Helper()
		view, err := s.project(s.view.Seq+1, record, history)
		if err != nil {
			t.Fatal(err)
		}
		s.apply(view, record, history)
	}
	check := func(t *testing.T, s *treeState, typ string, record any, valid bool) {
		t.Helper()
		seq := s.view.Seq + 1
		_, hot := s.project(seq, record, history)
		payload, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		row := session.TreeEvent{Seq: seq, Type: typ, Payload: payload}
		decoded, cold := decodeVersionedTreeRecord(row, s.interactionVersion)
		if cold == nil {
			_, cold = s.project(seq, decoded, history)
		}
		if (hot == nil) != valid || (cold == nil) != valid {
			t.Fatalf("%s valid=%t, hot=%v cold=%v", typ, valid, hot, cold)
		}
		if seq == 1 {
			if _, err := decodeFirstRoot(row, history); (err == nil) != valid {
				t.Fatalf("first root valid=%t, err=%v", valid, err)
			}
		}
	}
	started := func(first startRecord) *treeState {
		s := emptyTree(treeID)
		advance(s, first)
		advance(s, taskStateRecord{RunID: first.RunID, TaskID: treeID, Seq: 1, State: running})
		return s
	}
	current := started(root)
	check(t, empty, runStarted, root, true)
	check(t, current, taskAdmitted, child, true)
	for name, mutate := range map[string]func(*inputRecord){
		"unknown kind":    func(in *inputRecord) { in.Kind = "rules" },
		"unknown state":   func(in *inputRecord) { in.State = "other" },
		"missing ref":     func(in *inputRecord) { in.Ref = nil },
		"withheld ref":    func(in *inputRecord) { in.State = inputWithheld },
		"unrecorded ref":  func(in *inputRecord) { in.State = inputUnrecorded },
		"other tree":      func(in *inputRecord) { in.Ref.TreeID = session.NewID() },
		"other run":       func(in *inputRecord) { in.Ref.RunID = session.NewID() },
		"other task":      func(in *inputRecord) { in.Ref.TaskID = session.NewID() },
		"other admission": func(in *inputRecord) { in.Ref.AdmissionSeq++ },
		"empty body":      func(in *inputRecord) { in.Ref.Bytes = 0 },
		"oversize body":   func(in *inputRecord) { in.Ref.Bytes = session.MaxTreeInputBytes + 1 },
		"bad digest":      func(in *inputRecord) { in.Ref.SHA256 = strings.Repeat("A", 64) },
	} {
		t.Run(name, func(t *testing.T) {
			bad, task := root, child
			bad.Input = inputWithBody(inputUser, inputRecorded, *root.Input.body)
			task.Input = inputWithBody(inputDelegation, inputRecorded, *child.Input.body)
			mutate(bad.Input)
			mutate(task.Input)
			check(t, empty, runStarted, bad, false)
			check(t, current, taskAdmitted, task, false)
		})
	}
	bad := root
	bad.Input = inputWithBody(inputDelegation, inputRecorded, *root.Input.body)
	check(t, empty, runStarted, bad, false)
	bad.Input = inputWithBody(inputUser, inputTruncated, *root.Input.body)
	check(t, empty, runStarted, bad, false)
	bad.Input.Ref.TreeID, bad.Input.Ref.TaskID = child.TaskID, child.TaskID
	bad.Input.State = inputRecorded
	check(t, empty, runStarted, bad, false)
	bad.Input = nil
	check(t, empty, runStarted, bad, false)
	bad = root
	bad.InputVersion = 2
	check(t, empty, runStarted, bad, false)
	bad.InputVersion = 0
	check(t, empty, runStarted, bad, false)
	legacy := bad
	legacy.Input = nil
	check(t, empty, runStarted, legacy, true)
	previous := started(legacy)
	check(t, previous, taskAdmitted, child, false)
	task := child
	task.Input = nil
	check(t, previous, taskAdmitted, task, true)
	check(t, current, taskAdmitted, task, false)
	task.Input = inputWithBody(inputUser, inputRecorded, *child.Input.body)
	check(t, current, taskAdmitted, task, false)
	task.Input = &inputRecord{Kind: inputDelegation, State: inputTruncated}
	check(t, current, taskAdmitted, task, false)
	task.Input.State = inputUnrecorded
	check(t, current, taskAdmitted, task, true)
	advance(current, finishRecord{RunID: root.RunID, State: completed})
	legacy.RunID = session.NewID()
	check(t, current, runStarted, legacy, false)
	legacy.InputVersion, legacy.Input = inputVersion, &inputRecord{Kind: inputUser, State: inputWithheld}
	check(t, current, runStarted, legacy, true)
}

func TestTreeInputCommitAndReplay(t *testing.T) {
	treeID := session.NewID()
	root, child := treeInputFixture(t, treeID, 3)
	root.PromptLanguage = "zh"
	text := "SENSITIVE-中文" + strings.Repeat("<\n", session.MaxTreeInputBytes/2-10)
	prompt := strings.Repeat("界", session.MaxTreeInputBytes/3)
	body, err := session.NewTreeInput(treeID, root.RunID, treeID, 3, text)
	if err != nil {
		t.Fatal(err)
	}
	root.Input = inputWithBody(inputUser, inputRecorded, body)
	body, err = session.NewTreeInput(treeID, root.RunID, child.TaskID, 5, prompt)
	if err != nil {
		t.Fatal(err)
	}
	child.Input = inputWithBody(inputDelegation, inputTruncated, body)
	config, listener := configHome(t), newTestListener()
	log := historyDiskLog(t, config)
	var confirmed []session.TreeEvent
	hook := logHook{TreeLog: log}
	hook.append = func(ctx context.Context, id string, seq int64, typ string, payload json.RawMessage) (session.TreeEvent, error) {
		row, err := log.AppendEvent(ctx, id, seq, typ, payload)
		if err == nil && (typ == runStarted || typ == taskAdmitted) {
			return row, session.ErrTreeCommitUnknown
		}
		return row, err
	}
	hook.confirm = func(ctx context.Context, id string, candidate session.TreeEvent) (session.TreeEvent, error) {
		confirmed = append(confirmed, candidate)
		return log.ConfirmEvent(ctx, id, candidate)
	}
	hot := startTestCore(t, config, listener, handoffSeedLog{hook}, nil)
	tree := hot.tree(treeID)
	defer hot.releaseTree(tree)
	tree.state = emptyTree(treeID)
	commit := func(typ string, record any) {
		t.Helper()
		tree.mu.Lock()
		defer tree.mu.Unlock()
		if err := hot.commit(t.Context(), tree, typ, record); err != nil {
			t.Fatal(err)
		}
	}
	old := rootViewRecordedStart(t, root.Workspace, treeID)
	old.Selection = root.Selection
	old.PromptLanguage = "en" // Also redact a start with no other private fields.
	commit(runStarted, old)
	commit(runFinished, finishRecord{RunID: old.RunID, State: completed})
	warm, live := startRootViewReader(t, t.TempDir(), log, hook.confirm)
	requireStatus(t, warm, localipc.RunParams{TreeID: treeID, RunID: old.RunID}, completed)
	if got := subscribeWire(t, live, "live", treeID, 2); got.HeadSeq != 2 || got.Mode != "replay" {
		t.Fatalf("seeded boundary = %+v", got)
	}
	commit(runStarted, root)
	commit(taskState, taskStateRecord{RunID: root.RunID, TaskID: treeID, Seq: 3, State: running})
	commit(taskAdmitted, child)
	rows := readTree(t, log, treeID)
	if len(rows) != 5 || !reflect.DeepEqual(taskTreeView(t, warm, treeID), tree.state.view) {
		t.Fatal("incremental projection did not reach the committed child")
	}
	if !reflect.DeepEqual(confirmed, []session.TreeEvent{rows[0], rows[1], rows[2], rows[4], rows[4]}) {
		t.Fatal("append or incremental confirmation lost the original candidate")
	}
	for i, want := range map[int]struct {
		input *inputRecord
		text  string
	}{2: {root.Input, text}, 4: {child.Input, prompt}} {
		row := rows[i]
		if bytes.Contains(row.Payload, []byte("SENSITIVE")) || len(row.Payload) > 4096 {
			t.Fatalf("body in admission at %d", row.Seq)
		}
		record, err := decodeTreeRecord(row)
		if err != nil {
			t.Fatal(err)
		}
		var got *inputRecord
		switch r := record.(type) {
		case startRecord:
			if r.InputVersion != 1 || r.PromptLanguage != root.PromptLanguage {
				t.Fatal("missing private root version or prompt language")
			}
			got = r.Input
		case taskAdmissionRecord:
			got = r.Input
		}
		if got == nil || got.body != nil || got.Kind != want.input.Kind || got.State != want.input.State || !reflect.DeepEqual(got.Ref, want.input.Ref) {
			t.Fatalf("wrong input description at %d", row.Seq)
		}
		if stored, err := log.ReadTreeInput(t.Context(), *got.Ref); err != nil || stored != want.text {
			t.Fatalf("private input at %d differs: %v", row.Seq, err)
		}
	}
	checkWire := func(peer *localipc.Client, id string, events []session.TreeEvent) {
		t.Helper()
		for _, row := range events {
			got, ok := readWire(t, peer).(localipc.Event)
			if !ok || got.SubscriptionID != id || got.Event.TreeID != treeID || got.Event.At != row.At ||
				got.Event.Seq != row.Seq || got.Event.Type != row.Type || !bytes.Equal(got.Event.Payload, expectedTreePayload(t, row)) {
				t.Fatalf("%s published the wrong event at seq %d", id, row.Seq)
			}
		}
	}
	checkWire(live, "live", rows[2:])
	for _, source := range []struct {
		peer *localipc.Client
		from int64
	}{{versionedPeer(t, listener, 6, "tree"), 0}, {live, 2}} {
		if got := subscribeWire(t, source.peer, "cached", treeID, source.from); got.HeadSeq != 5 || got.Mode != "replay" {
			t.Fatalf("cached boundary = %+v", got)
		}
		checkWire(source.peer, "cached", rows[source.from:])
	}
	// Copy only the committed events. Ordinary replay must not read a body.
	coldLog := session.NewMemoryTreeLog()
	for _, row := range rows {
		appendSelectionTestRow(t, coldLog, treeID, row.Seq-1, row.Type, row.Payload)
	}
	cold, peer := startRootViewReader(t, t.TempDir(), coldLog, nil)
	if !reflect.DeepEqual(taskTreeView(t, cold, treeID), tree.state.view) {
		t.Fatal("cold projection changed without body files")
	}
	if got := subscribeWire(t, peer, "cold", treeID, 0); got.Mode != "snapshot" || got.HeadSeq != 5 {
		t.Fatalf("cold boundary = %+v", got)
	}
	snapshot, ok := readWire(t, peer).(localipc.Snapshot)
	if !ok || snapshot.View.TreeID != treeID || snapshot.View.Seq != 5 || len(snapshot.View.PartialText) != 0 ||
		len(snapshot.View.Pending) != 0 || !reflect.DeepEqual(snapshot.View.TreeState, tree.state.view.TreeState) {
		t.Fatal("unexpected cold subscription snapshot")
	}
	commit(taskState, taskStateRecord{RunID: root.RunID, TaskID: child.TaskID, Seq: 5, State: failed})
	commit(runFinished, finishRecord{RunID: root.RunID, State: completed})
	result, err := hot.RootHistory(t.Context(), localipc.RootHistoryParams{Workspace: root.Workspace, TreeID: treeID, RunID: root.RunID, HeadSeq: 7})
	records := result.RootHistory.Records
	if err != nil || len(records) != 2 || !reflect.DeepEqual(records[0], localipc.RootHistoryRecord{
		RunID: root.RunID, Seq: 3, At: rows[2].At, Type: runStarted,
	}) || records[1].State != completed {
		t.Fatalf("default root history changed: %v", err)
	}
	okCommit := turnDiagnostic{op: diagnostics.TreeCommit, result: diagnostics.OK}
	requireTurnDiagnostics(t, hot, okCommit, okCommit, okCommit, okCommit, okCommit, okCommit, okCommit)
}

func TestTreeInputOnlyConfirmsOriginalPayload(t *testing.T) {
	for _, phase := range []string{"append", "confirm"} {
		t.Run(phase, func(t *testing.T) {
			treeID := session.NewID()
			root, _ := treeInputFixture(t, treeID, 1)
			log, listener := session.NewMemoryTreeLog(), newTestListener()
			alter := func(row session.TreeEvent) session.TreeEvent {
				row.Payload = bytes.Replace(row.Payload, []byte(root.Input.Ref.SHA256), bytes.Repeat([]byte("a"), 64), 1)
				return row
			}
			appends, confirms := 0, 0
			hook := logHook{TreeLog: log}
			hook.append = func(ctx context.Context, id string, seq int64, typ string, raw json.RawMessage) (session.TreeEvent, error) {
				appends++
				event, err := log.AppendEvent(ctx, id, seq, typ, raw)
				if err != nil {
					t.Fatal(err)
				}
				if phase == "append" {
					event = alter(event)
				}
				return event, session.ErrTreeCommitUnknown
			}
			hook.confirm = func(ctx context.Context, id string, candidate session.TreeEvent) (session.TreeEvent, error) {
				confirms++
				event, err := log.ConfirmEvent(ctx, id, candidate)
				return alter(event), err
			}
			c := startTestCore(t, t.TempDir(), listener, hook, nil)
			tree := c.tree(treeID)
			defer c.releaseTree(tree)
			tree.mu.Lock()
			defer tree.mu.Unlock()
			tree.state = emptyTree(treeID)
			for _, invalid := range []*inputRecord{
				{Kind: inputUser, State: inputRecorded, Ref: root.Input.Ref},
				{Kind: inputUser, State: inputWithheld, body: root.Input.body},
				inputWithBody(inputUser, inputRecorded, *root.Input.body),
			} {
				if invalid.Ref != nil && invalid.body != nil {
					invalid.Ref.Bytes++
				}
				bad := root
				bad.Input = invalid
				requireCode(t, c.commit(t.Context(), tree, runStarted, bad), errStorage)
			}
			if appends != 0 || tree.problem != nil || tree.state.view.Seq != 0 {
				t.Fatal("body mismatch reached storage or advanced the tree")
			}
			requireCode(t, c.commit(t.Context(), tree, runStarted, root), errStorage)
			if appends != 1 || (phase == "append" && confirms != 0) || (phase == "confirm" && confirms != 1) ||
				tree.problem == nil || tree.state.view.Seq != 0 || tree.seeded {
				t.Fatal("changed input reference confirmed or published")
			}
			cold, reader := startRootViewReader(t, t.TempDir(), log, hook.confirm)
			_, err := cold.Status(localipc.RunParams{TreeID: treeID, RunID: root.RunID})
			requireCode(t, err, errStorage)
			for _, peer := range []*localipc.Client{connectTest(t, listener), reader} {
				if _, err := peer.Subscribe("blocked", treeID, 0); err != nil {
					t.Fatal(err)
				}
				if got := readWire(t, peer); got != (localipc.Error{RequestID: "blocked", Code: "tree_not_found"}) {
					t.Fatal("unconfirmed row became visible")
				}
			}
		})
	}
}
