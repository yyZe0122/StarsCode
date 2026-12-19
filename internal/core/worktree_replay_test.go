package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func appendWorktreePrefix(t *testing.T, log *session.SQLiteStore, treeID, path, identity, unrecordedChild, legacyChild string) string {
	t.Helper()
	var seq int64
	add := func(typ string, value any) {
		appendSelectionTestRow(t, log, treeID, seq, typ, value)
		seq++
	}
	older, previous, instance := session.NewID(), session.NewID(), session.NewID()
	add(runStarted, startRecord{RunID: older, InstanceID: instance, Workspace: path, WorkspaceID: identity})
	add(driverOutput, outputRecord{RunID: older, Event: driver.Event{Type: "task_start", TaskID: unrecordedChild, Text: driver.RoleGeneral}})
	add(driverOutput, outputRecord{RunID: older, Event: driver.Event{Type: "task_end", TaskID: unrecordedChild, Text: completed}})
	add(runFinished, finishRecord{RunID: older, State: completed})
	limits := treeLimits{MaxDepth: 3, MaxTreeNodes: 12}
	budget := budgetRecord{Steps: 32, LimitedSteps: true, Duration: 2 * time.Minute}
	rules := rulesRecord(emptyTaskRules())
	rootSeq := seq + 1
	add(runStarted, startRecord{
		RunID: previous, InstanceID: instance, Workspace: path, WorkspaceID: identity,
		Selection: recordedRuleSelection(treeID, driver.FileWrite|driver.Shell|driver.Task),
		Rules:     &rules, Limits: &limits, Budget: &budget, SchedulerVersion: schedulerVersion,
	})
	add(taskState, taskStateRecord{RunID: previous, TaskID: treeID, Seq: rootSeq, State: running})
	admissionSeq := seq + 1
	childSelection := recordedRuleSelection(legacyChild, driver.FileWrite|driver.Shell)
	add(taskAdmitted, taskAdmissionRecord{
		RunID: previous, TaskID: legacyChild, ParentID: treeID, ParentSeq: rootSeq, Depth: 1, Op: "create", Source: hostTask,
		Selection: childSelection, SampledAt: utcTime(time.Now().UTC()), Budget: budget, Remaining: budget,
	})
	add(taskState, taskStateRecord{RunID: previous, TaskID: treeID, Seq: rootSeq, State: waiting, Children: []int64{admissionSeq}})
	add(driverOutput, outputRecord{
		RunID: previous, Event: driver.Event{Type: "task_start", TaskID: legacyChild, Text: driver.RoleGeneral},
		Selection: childSelection, AdmissionSeq: &admissionSeq, Rules: &rules,
	})
	add(driverOutput, outputRecord{
		RunID: previous, Event: driver.Event{Type: "task_end", TaskID: legacyChild, State: driver.TaskCompleted}, AdmissionSeq: &admissionSeq,
	})
	add(taskState, taskStateRecord{RunID: previous, TaskID: treeID, Seq: rootSeq, State: running})
	add(runFinished, finishRecord{RunID: previous, State: completed})
	return previous
}

func worktreeProjection(t *testing.T, c *Core, id string) (localipc.TreeView, map[string]taskNode, int) {
	t.Helper()
	tree := c.tree(id)
	defer c.releaseTree(tree)
	tree.mu.Lock()
	defer tree.mu.Unlock()
	state, err := c.loadTree(tree)
	if err != nil {
		t.Fatal(err)
	}
	return state.view, maps.Clone(state.nodes), state.worktreeVersion
}

func TestWorktreeMixedHistoryRejectsCorruptProjectionAndDoesNotTouchGit(t *testing.T) {
	config, repo := t.TempDir(), t.TempDir()
	worktreeFixtureRepo(t, repo, map[string]string{"fixture.txt": "base"})
	path, _, identity, err := resolveWorkspace(repo)
	if err != nil {
		t.Fatal(err)
	}
	store := nativeV2Store(t, config)
	oldRoot, err := store.Create(t.Context(), session.Session{Workspace: path, Model: "test/model", Mode: session.Agent, Kind: driver.RoleGeneral})
	if err != nil {
		t.Fatal(err)
	}
	legacyChild := session.NewID()
	if _, err := store.CreateChild(t.Context(), legacyChild, session.Session{
		ParentID: oldRoot.ID, Workspace: path, Model: "test/model", Mode: session.Agent, Kind: driver.RoleGeneral,
	}); err != nil {
		t.Fatal(err)
	}
	unrecordedChild := session.NewID()
	if _, err := store.CreateChild(t.Context(), unrecordedChild, session.Session{
		ParentID: oldRoot.ID, Workspace: path, Model: "test/old-model", Mode: session.Plan, Kind: driver.RoleGeneral,
	}); err != nil {
		t.Fatal(err)
	}
	log := worktreeFixtureLog(t, config)
	oldRun := appendWorktreePrefix(t, log, oldRoot.ID, path, identity, unrecordedChild, legacyChild)
	var sharedChild, planChild string
	boundReady := make(chan struct{})
	server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, req selectionWireRequest, input string, last providerapi.Message) {
		select {
		case <-boundReady:
		default:
			t.Error("read-only history reached the provider")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if input == "upgrade" && last.Role == providerapi.RoleUser {
			writeSelectionReply(w, "", worktreeTask("isolated", `{"prompt":"isolated","worktree":true,"independent":true}`),
				worktreeTask("shared", fmt.Sprintf(`{"prompt":"shared","task_id":%q,"independent":true}`, sharedChild)),
				worktreeTask("plan", fmt.Sprintf(`{"prompt":"plan","task_id":%q}`, planChild)))
			return
		}
		if input == "isolated" && last.Role == providerapi.RoleUser {
			writeSelectionReply(w, "", worktreeTask("wrong-parent", fmt.Sprintf(`{"prompt":"must not run","task_id":%q}`, planChild)))
			return
		}
		if input == "shared" && (!hasSchedulerTool(req, "shell") || !strings.Contains(req.Messages[1].Content, "Workspace: "+path)) {
			t.Errorf("child did not keep the shared execution context: %+v", req)
		}
		if input == "plan" && (hasSchedulerTool(req, "task") || hasSchedulerTool(req, "write") || hasSchedulerTool(req, "shell") ||
			!strings.Contains(req.Messages[1].Content, "Workspace: "+path) || !strings.Contains(req.Messages[1].Content, "Model: test/old-model\nMode: plan.\nRole: general.")) {
			t.Errorf("plan child did not keep its model and permissions: %+v", req)
		}
		if input == "must not run" {
			t.Error("a different parent resumed the plan child")
		}
		writeSelectionReply(w, input+" done")
	})
	writeTaskTreeConfig(t, config, server.URL, schedulerChat(2, 3, 12, 32))
	configPath := filepath.Join(config, "agent.json")
	writeWorktreeFixture(t, configPath, strings.Replace(worktreeFile(t, configPath), `"models":{"model":{}}`, `"models":{"model":{},"old-model":{}}`, 1))
	c, l := startWorktreeFixtureCore(t, config, log, worktreeTestHooks{systemDirectories: worktreeTestDirectories})
	requireStatus(t, c, localipc.RunParams{TreeID: oldRoot.ID, RunID: oldRun}, completed)
	_, prefix, _ := worktreeProjection(t, c, oldRoot.ID)
	if old := prefix[unrecordedChild]; old.parent != oldRoot.ID || !old.started || old.selection != (driver.Selection{}) {
		t.Fatalf("M1.3 child fixture projected a recorded selection: %+v", old)
	}
	before := readTree(t, log, oldRoot.ID)
	_, err = c.StartTurn(localipc.StartTurnParams{Workspace: repo, Input: "upgrade", SessionID: &oldRoot.ID})
	requireCode(t, err, errBindingMissing)
	if c.snapshot != nil || len(c.workspaces) != 0 || !reflect.DeepEqual(before, readTree(t, log, oldRoot.ID)) {
		t.Fatal("legacy history was rebound or initialized inference")
	}

	seed, _, calls := startTaskTreeCore(t, config, log, store)
	bound, parent, finish := startTaskTreeRun(t, seed, calls, localipc.StartTurnParams{Workspace: repo})
	seedChild := func(spec NodeSpec) string {
		t.Helper()
		child, stop := startHostedCall(t, parent.ctx, parent.tasks, spec)
		defer stop()
		s := child.node.Selection
		if _, err := store.CreateChild(t.Context(), child.node.TaskID, session.Session{
			ParentID: bound.TreeID, Workspace: path, Mode: session.Mode(s.Mode), Model: s.Model, Kind: s.Role,
		}); err != nil {
			t.Fatal(err)
		}
		return child.node.TaskID
	}
	shared := taskSpec(driver.NativeID, driver.Agent)
	shared.Permission = new(driver.FileWrite | driver.Shell)
	sharedChild = seedChild(shared)
	plan := taskSpec(driver.NativeID, driver.Plan)
	plan.Selection.Model, plan.Permission = "test/old-model", new(driver.Permission(0))
	planChild = seedChild(plan)
	finish()
	waitTaskLease(t, seed, bound)
	requireStatus(t, seed, localipc.RunParams(bound), completed)
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	close(boundReady)
	run := worktreeStart(t, c, repo, "upgrade", &bound.TreeID)
	awaitTurn(t, l, run, completed)
	view, nodes, version := worktreeProjection(t, c, bound.TreeID)
	_, retained := worktreeRows(t, log, bound.TreeID)
	results := worktreeResults(t, store, bound.TreeID)
	if version != 1 || len(retained) != 1 || len(nodes) != 4 || nodes[sharedChild].worktreeOwner != "" ||
		nodes[retained[0].TaskID].retained != retained[0] || nodes[planChild].selection.Permission != 0 ||
		!strings.Contains(results["shared"], "shared done") || !strings.Contains(results["plan"], "plan done") {
		t.Fatalf("mixed tree projection = %+v / %+v / %d", nodes, retained, version)
	}
	if got := worktreeResults(t, store, retained[0].TaskID)["wrong-parent"]; !strings.Contains(got, string(driver.TaskParentMismatch)) {
		t.Fatalf("wrong-parent resume = %s", got)
	}
	rows := readTree(t, log, bound.TreeID)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	allocated := retained[0]
	deleted := worktreePath(config, allocated.Key)
	worktreeFixtureGit(t, repo, "worktree", "remove", deleted)
	var gitCalls atomic.Int32
	readonly := worktreeTestHooks{command: func(*exec.Cmd) { gitCalls.Add(1) }}
	cold, listener := startWorktreeFixtureCore(t, config, log, readonly)
	// Cold replay reconstructs optional binding values at new addresses.
	if actual, saved, v := worktreeProjection(t, cold, bound.TreeID); !reflect.DeepEqual(view, actual) || !reflect.DeepEqual(nodes, saved) || v != version {
		t.Fatalf("cold replay changed the permanent worktree state: %+v / %+v / %d", actual, saved, v)
	}
	clientSide, serverSide := net.Pipe()
	listener.incoming <- serverSide
	old, err := localipc.NewClient(clientSide, localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore}})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if got := subscribeWire(t, old, "old-client", bound.TreeID, 0); got.Mode != "snapshot" {
		t.Fatalf("old client subscription = %+v", got)
	}
	if snap, ok := readWire(t, old).(localipc.Snapshot); !ok || snap.View.TreeID != view.TreeID || snap.View.Seq != view.Seq ||
		!slices.Equal(snap.View.TreeState, view.TreeState) || !slices.Equal(snap.View.PartialText, view.PartialText) || len(snap.View.Pending) != 0 {
		t.Fatalf("old IPC snapshot = %+v", snap)
	}
	requireWorktreeAbsent(t, repo, deleted, allocated.Key)
	if gitCalls.Load() != 0 || len(cold.workspaces) != 0 {
		t.Fatalf("historical replay touched Git or Native: %d calls, %d engines", gitCalls.Load(), len(cold.workspaces))
	}

	type mutation struct {
		name, kind string
		change     func(map[string]any)
	}
	for _, bad := range []mutation{
		{"key", worktreeAllocated, func(row map[string]any) { row["key"] = "../wrong" }},
		{"parent", taskAdmitted, func(row map[string]any) { row["parent_task_id"] = sharedChild }},
		{"oid", worktreeAllocated, func(row map[string]any) { row["oid"] = strings.Repeat("a", len(allocated.OID)) }},
		{"version", runStarted, func(row map[string]any) { row["worktree_version"] = 2 }},
		{"removed version", runStarted, func(row map[string]any) { delete(row, "worktree_version") }},
		{"admission seq", worktreeAllocated, func(row map[string]any) { row["admission_seq"] = allocated.AdmissionSeq + 1 }},
		{"null mode", taskAdmitted, func(row map[string]any) { row["worktree_mode"] = nil }},
		{"missing common identity", taskAdmitted, func(row map[string]any) { delete(row["worktree"].(map[string]any), "common_id") }},
		{"changed retained binding", taskAdmitted, func(row map[string]any) { row["worktree_mode"] = inheritWorktree }},
		{"null registration identity", worktreeAllocated, func(row map[string]any) { row["registration_id"] = nil }},
		{"registration equals source identity", worktreeAllocated, func(row map[string]any) { row["registration_id"] = nodes[allocated.TaskID].worktree.RepoID }},
		{"checkout equals common identity", worktreeAllocated, func(row map[string]any) { row["directory_id"] = nodes[allocated.TaskID].worktree.CommonID }},
		{"non-canonical unix identity", worktreeAllocated, func(row map[string]any) { row["directory_id"] = "unix:a:0b" }},
		{"duplicate allocation", worktreeAllocated, nil},
	} {
		t.Run(bad.name, func(t *testing.T) {
			damaged := memorySQLite(t)
			hot, _ := startWorktreeFixtureCore(t, config, damaged, readonly)
			for _, rec := range rows {
				matches := rec.Type == bad.kind && bytes.Contains(rec.Payload, []byte(run.RunID)) &&
					(rec.Type != taskAdmitted || rec.Seq == allocated.AdmissionSeq)
				if !matches {
					if _, err := appendFixtureEvent(damaged, t.Context(), bound.TreeID, rec.Seq-1, rec.Type, rec.Payload); err != nil {
						t.Fatal(err)
					}
					continue
				}
				expectSeq := rec.Seq - 1
				if bad.change == nil {
					if _, err := appendFixtureEvent(damaged, t.Context(), bound.TreeID, expectSeq, rec.Type, rec.Payload); err != nil {
						t.Fatal(err)
					}
					expectSeq++
				}
				before, beforeNodes, _ := worktreeProjection(t, hot, bound.TreeID)
				record := make(map[string]any)
				if err := json.Unmarshal(rec.Payload, &record); err != nil {
					t.Fatal(err)
				}
				if bad.change != nil {
					bad.change(record)
				}
				raw, err := json.Marshal(record)
				if err != nil {
					t.Fatal(err)
				}
				if bad.name == "admission seq" || bad.name == "non-canonical unix identity" {
					badRow, err := decodeTreeRecord(session.TreeEvent{Type: rec.Type, Payload: raw})
					if err != nil {
						t.Fatal(err)
					}
					entry := hot.tree(bound.TreeID)
					entry.mu.Lock()
					preserve, err := hot.commitTreeRecord(t.Context(), entry, rec.Type, badRow, nil)
					head := entry.state.view.Seq
					entry.mu.Unlock()
					hot.releaseTree(entry)
					if !errors.Is(err, errStorage) || preserve || head != expectSeq || int64(len(readTree(t, damaged, bound.TreeID))) != expectSeq {
						t.Fatalf("hot commit published or misclassified an invalid allocation: preserve %t, head %d, error %v", preserve, head, err)
					}
				}
				if _, err := appendFixtureEvent(damaged, t.Context(), bound.TreeID, expectSeq, rec.Type, raw); err != nil {
					t.Fatal(err)
				}
				if bad.name == "removed version" {
					for _, tail := range rows[rec.Seq:allocated.AdmissionSeq] {
						if _, err := appendFixtureEvent(damaged, t.Context(), bound.TreeID, tail.Seq-1, tail.Type, tail.Payload); err != nil {
							t.Fatal(err)
						}
					}
				}
				newReader, _ := startWorktreeFixtureCore(t, config, damaged, readonly)
				for _, reader := range []*Core{hot, newReader} {
					entry := reader.tree(bound.TreeID)
					entry.mu.Lock()
					_, err := reader.loadTree(entry)
					seeded, state := entry.seeded, entry.state
					entry.mu.Unlock()
					reader.releaseTree(entry)
					if !errors.Is(err, errStorage) {
						t.Errorf("%s accepted a damaged prefix: %v", bad.name, err)
					}
					if reader == hot && (!seeded || !reflect.DeepEqual(state.view, before) || !maps.Equal(state.nodes, beforeNodes)) ||
						reader == newReader && (seeded || state != nil) {
						t.Errorf("bad %s prefix was published", bad.name)
					}
				}
				return
			}
			t.Fatal("did not exercise the requested mutation")
		})
	}
	if gitCalls.Load() != 0 {
		t.Errorf("damaged or deleted history ran %d Git commands", gitCalls.Load())
	}
}

func TestWorktreeRemovedSiblingAllowsReusedDirectoryIDs(t *testing.T) {
	config, repo := t.TempDir(), t.TempDir()
	worktreeFixtureRepo(t, repo, map[string]string{"fixture.txt": "base"})
	server := worktreeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ selectionWireRequest, input string, last providerapi.Message) {
		if (input == "first" || input == "second") && last.Role == providerapi.RoleUser {
			writeSelectionReply(w, "", worktreeTask(input, `{"prompt":"child","worktree":true}`))
			return
		}
		writeSelectionReply(w, "done")
	})
	writeTaskTreeConfig(t, config, server.URL, schedulerChat(1, 3, 8, 32))
	log := worktreeFixtureLog(t, config)
	hooks := worktreeTestHooks{systemDirectories: worktreeTestDirectories}
	c, l := startWorktreeFixtureCore(t, config, log, hooks)
	first := worktreeStart(t, c, repo, "first", nil)
	awaitTurn(t, l, first, completed)
	_, allocations := worktreeRows(t, log, first.TreeID)
	if len(allocations) != 1 {
		t.Fatalf("initial sibling allocation = %+v", allocations)
	}
	original := allocations[0]
	removed := worktreePath(config, original.Key)
	worktreeFixtureGit(t, repo, "worktree", "remove", removed)
	requireWorktreeAbsent(t, repo, removed, original.Key)
	second := worktreeStart(t, c, repo, "second", &first.TreeID)
	awaitTurn(t, l, second, completed)
	_, allocations = worktreeRows(t, log, first.TreeID)
	if len(allocations) != 2 || allocations[1].Key == original.Key {
		t.Fatalf("later sibling did not get its own registration: %+v", allocations)
	}
	// Model a filesystem that reuses both IDs after the first removal.
	reused := allocations[1]
	reused.DirectoryID, reused.RegistrationID = original.DirectoryID, original.RegistrationID
	modeled := memorySQLite(t)
	rows := readTree(t, log, first.TreeID)
	i := slices.IndexFunc(rows, func(row session.TreeEvent) bool {
		return row.Type == worktreeAllocated && bytes.Contains(row.Payload, []byte(reused.TaskID))
	})
	if i < 0 {
		t.Fatal("no allocation event for the later sibling")
	}
	add := func(row session.TreeEvent) {
		t.Helper()
		if _, err := appendFixtureEvent(modeled, t.Context(), first.TreeID, row.Seq-1, row.Type, row.Payload); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range rows[:i] {
		add(row)
	}
	hot, _ := startWorktreeFixtureCore(t, config, modeled, hooks)
	worktreeProjection(t, hot, first.TreeID)
	entry := hot.tree(first.TreeID)
	entry.mu.Lock()
	duplicate := reused
	duplicate.Key = original.Key
	preserved, keyErr := hot.commitTreeRecord(t.Context(), entry, worktreeAllocated, duplicate, nil)
	_, reuseErr := hot.commitTreeRecord(t.Context(), entry, worktreeAllocated, reused, nil)
	entry.mu.Unlock()
	hot.releaseTree(entry)
	if !errors.Is(keyErr, errStorage) || preserved || reuseErr != nil {
		t.Fatalf("duplicate key = %v (preserved %t), fresh key with reused directory identities = %v", keyErr, preserved, reuseErr)
	}
	for _, row := range rows[i+1:] {
		add(row)
	}
	view, nodes, version := worktreeProjection(t, hot, first.TreeID)
	cold, _ := startWorktreeFixtureCore(t, config, modeled, hooks)
	actual, saved, v := worktreeProjection(t, cold, first.TreeID)
	if !reflect.DeepEqual(view, actual) || !reflect.DeepEqual(nodes, saved) || v != version ||
		saved[original.TaskID].retained != original || saved[reused.TaskID].retained != reused {
		t.Fatalf("replay lost distinct registrations with reused identities: %+v", saved)
	}
}
