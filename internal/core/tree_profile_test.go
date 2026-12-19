package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func treeProfileTemplate(kind agentprofile.Kind, prompt string) agentprofile.ProfileV1 {
	return agentprofile.ProfileV1{
		SchemaVersion: 1, ProfileID: string(kind), DisplayName: "PRIVATE template name",
		State: agentprofile.Active, Kind: kind, Role: driver.RoleGeneral, Mode: driver.Agent,
		Binding: agentprofile.Binding{Slot: agentprofile.DefaultSlot}, Worktree: agentprofile.Inherit,
		PermissionCeiling: []string{"file_write", "shell", "mcp", "task"}, InitialPrompt: prompt,
	}
}

func treeProfileRecords(t *testing.T, p agentprofile.ProfileV1, s selectionRecord, config, workspace string) (profileRecord, *rulesRecord) {
	t.Helper()
	ref, err := p.Ref(driver.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := providerconfig.ResolveRulesWithProfile(config, workspace, driver.Selection(s), ref, p.InitialPrompt, nil)
	if err != nil {
		t.Fatal(err)
	}
	rules := rulesRecord(bundle.Summary())
	if rules.Bytes == 0 {
		rules.Delivery.State = driver.RulesEmpty
	}
	return recordProfile(ref, p), &rules
}

// Compare the typed append with the on-disk decoder and the first-row scan.
// Only accepted records advance the fixture.
func projectProfileRow(t *testing.T, state *treeState, typ string, record any, valid bool) {
	t.Helper()
	event := claudeRow(t, typ, record)
	event.Seq = state.view.Seq + 1
	history := publishedV2DriverRules
	view, hot := state.project(event.Seq, record, history)
	decoded, cold := decodeVersionedTreeRecord(event, state.interactionVersion)
	if cold == nil {
		_, cold = state.project(event.Seq, decoded, history)
	}
	if (hot == nil) != valid || (cold == nil) != valid {
		t.Fatalf("%s at %d valid=%t, hot=%v, cold=%v", typ, event.Seq, valid, hot, cold)
	}
	if event.Seq == 1 {
		if _, err := decodeFirstRoot(event, history); (err == nil) != valid {
			t.Fatalf("first root valid=%t, scan=%v", valid, err)
		}
	}
	if valid {
		state.apply(view, record, history)
	}
}

func TestTreeProfileStrictMetadata(t *testing.T) {
	tree := session.NewID()
	root, child := treeInputFixture(t, tree, 1)
	p := treeProfileTemplate(agentprofile.Star, "")
	p.ProfileID = "../star"
	p.PermissionCeiling = []string{}
	root.Selection.Mode, root.Selection.Permission, root.Selection.PermissionTier = driver.Plan, 0, driver.TierPlan
	root.Profile, root.Rules = treeProfileRecords(t, p, root.Selection, "", "")
	p.Kind = agentprofile.Planet
	child.Profile, _ = treeProfileRecords(t, p, child.Selection, "", "")
	for typ, row := range map[string]any{runStarted: root, taskAdmitted: child} {
		raw := claudeRow(t, typ, row).Payload
		reject := func(from, to string) {
			t.Helper()
			bad := bytes.Replace(raw, []byte(from), []byte(to), 1)
			if bytes.Equal(raw, bad) || !json.Valid(bad) {
				t.Fatalf("bad mutation %q to %q", from, to)
			}
			if _, err := decodeTreeRecord(session.TreeEvent{Type: typ, Payload: bad}); err == nil {
				t.Fatalf("%s accepted %q in place of %q", typ, to, from)
			}
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		profile := string(fields["profile"])
		reject(profile, "null")
		reject(profile, "[]")
		reject(profile, profile+`,"profile":`+profile)
		reject(`"profile":{`, `"profile":{"initial_prompt":"PRIVATE",`)
		reject(`"scope":"global"`, `"scope":"project","\u0073cope":"global"`)
		reject(`"scope":"global"`, `"scope":"repository"`)
		reject(`"profile_id":"../star"`, `"profile_id":"../star\u0000"`)
		reject(`"revision":`, `"path":"PRIVATE","revision":`)
		reject(`"role":"general","mode":`, `"role":null,"mode":`)
		reject(`"permission_ceiling":0,`, "")
		for _, v := range []string{"null", `"0"`, "0.0", "256", "-1", "[]", `0,"permission_ceiling":0`} {
			reject(`"permission_ceiling":0`, `"permission_ceiling":`+v)
		}
		if typ == runStarted {
			ref := string(claudeRow(t, runStarted, root.Profile.Ref).Payload)
			for _, name := range []string{`"ref":`, `"profile_ref":`} {
				reject(name+ref, name+"null")
				reject(name+ref, name+"false")
				reject(name+ref, name+ref+","+name+ref)
			}
			reject(`"profile_ref":{`, `"profile_ref":{"scope":"global",`)
			reject(`"profile_ref":{`, `"profile_ref":{"auth":"PRIVATE",`)
		}
	}
	projectProfileRow(t, emptyTree(tree), runStarted, root, true)
	old := root
	old.Profile, old.Rules = profileRecord{}, new(rulesRecord(emptyTaskRules()))
	if _, err := emptyTree(tree).project(1, old, publishedV2DriverRules); err == nil {
		t.Fatal("unbound root silently changed its requested mode")
	}
	for name, edit := range map[string]func(*startRecord){
		"absent selection": func(r *startRecord) { r.Selection = selectionRecord{} },
		"unknown driver":   func(r *startRecord) { r.Selection.Driver = "other" },
		"scope":            func(r *startRecord) { r.Profile.Ref.Scope = "invalid" },
		"revision":         func(r *startRecord) { r.Profile.Ref.Revision = strings.Repeat("A", 64) },
		"kind":             func(r *startRecord) { r.Profile.Kind = agentprofile.Planet },
		"role":             func(r *startRecord) { r.Selection.Role = "" },
		"declared mode":    func(r *startRecord) { r.Profile.Mode = driver.Plan },
		"effective mode":   func(r *startRecord) { r.Selection.Mode = driver.Agent },
		"permission":       func(r *startRecord) { r.Selection.Permission = driver.Task },
		"unknown bit":      func(r *startRecord) { r.Profile.PermissionCeiling = 16 },
		"root isolation":   func(r *startRecord) { r.Profile.Worktree = agentprofile.Isolated },
		"missing rules":    func(r *startRecord) { r.Rules = nil },
		"missing source":   func(r *startRecord) { r.Rules = new(rulesRecord(emptyTaskRules())) },
		"orphan source":    func(r *startRecord) { r.Profile = profileRecord{} },
	} {
		t.Run(name, func(t *testing.T) {
			bad := root
			edit(&bad)
			projectProfileRow(t, emptyTree(tree), runStarted, bad, false)
		})
	}
}

func TestTreeProfileRuleSourcesAndWrapping(t *testing.T) {
	tree, config, dir := session.NewID(), t.TempDir(), t.TempDir()
	root := acpJournalStart(t, config, dir, tree, driver.NativeID)
	block := func(text string) string { return "<!-- starscode:block a -->\n" + text + "\n<!-- starscode:end -->" }
	writeCoreRule(t, config, "AGENTS.md", block("old"))
	writeCoreRule(t, dir, ".starscode/AGENTS.md", block(""))
	for _, text := range []string{"", "A", "🌟", block("cleared")} {
		p := treeProfileTemplate(agentprofile.Star, text)
		root.Profile, root.Rules = treeProfileRecords(t, p, root.Selection, config, dir)
		projectProfileRow(t, emptyTree(tree), runStarted, root, true)
		if text == "A" || text == "🌟" {
			bad := root
			bad.Rules = new(*root.Rules)
			if text == "A" {
				bad.Rules.Bytes -= len(providerconfig.ProfilePreambleSuffix)
			} else {
				bad.Rules.Bytes++
			}
			projectProfileRow(t, emptyTree(tree), runStarted, bad, false)
		}
	}
	if root.Rules.Bytes != 0 || len(root.Rules.Overrides) != 2 || !root.Rules.Overrides[1].Cleared {
		t.Fatal("expected a fully cleared profile with both overrides")
	}
	for name, edit := range map[string]func(*rulesRecord){
		"wrong scope":    func(r *rulesRecord) { r.Sources[1].ProfileRef.Scope = driver.WorkspaceScope },
		"wrong revision": func(r *rulesRecord) { r.Sources[1].ProfileRef.Revision = strings.Repeat("1", 64) },
		"wrong file":     func(r *rulesRecord) { r.Sources[1].File = "profiles/profile-star.json" },
		"no ref":         func(r *rulesRecord) { r.Sources[1].ProfileRef = nil },
		"other source":   func(r *rulesRecord) { r.Sources[2].ProfileRef = r.Sources[1].ProfileRef },
		"same priority":  func(r *rulesRecord) { r.Sources[2] = r.Sources[1] },
		"order":          func(r *rulesRecord) { r.Sources[0], r.Sources[1] = r.Sources[1], r.Sources[0] },
		"chain":          func(r *rulesRecord) { r.Overrides[1].From = driver.GlobalRules },
	} {
		t.Run(name, func(t *testing.T) {
			bad := root
			bad.Rules = new(rulesRecord(driver.RuleSummary(*root.Rules).Clone()))
			edit(bad.Rules)
			projectProfileRow(t, emptyTree(tree), runStarted, bad, false)
		})
	}
	writeCoreRule(t, dir, ".starscode/AGENTS.md", strings.Repeat("界", driver.MaxRuleRunes))
	p := treeProfileTemplate(agentprofile.Star, "星")
	root.Profile, root.Rules = treeProfileRecords(t, p, root.Selection, config, dir)
	projectProfileRow(t, emptyTree(tree), runStarted, root, true)
	root.Rules.Sources[1].KeptRunes++
	projectProfileRow(t, emptyTree(tree), runStarted, root, false)
}

func TestTreeProfileFrozenRootAndHandoff(t *testing.T) {
	config, dir, tree := t.TempDir(), t.TempDir(), session.NewID()
	root := acpJournalStart(t, config, dir, tree, driver.NativeID)
	root.Selection.Permission = driver.MutatingEffects
	p := treeProfileTemplate(agentprofile.Star, "")
	p.PermissionCeiling = []string{"file_write", "shell", "mcp"}
	root.Profile, root.Rules = treeProfileRecords(t, p, root.Selection, "", "")
	s := emptyTree(tree)
	start := func(row startRecord) {
		seq := s.view.Seq + 1
		projectProfileRow(t, s, runStarted, row, true)
		projectProfileRow(t, s, taskState, taskStateRecord{RunID: row.RunID, TaskID: tree, Seq: seq, State: running}, true)
	}
	start(root)
	projectProfileRow(t, s, runFinished, finishRecord{RunID: root.RunID, State: completed}, true)
	root.RunID = session.NewID()
	bad := root
	bad.Profile, bad.Rules = profileRecord{}, new(rulesRecord(emptyTaskRules()))
	projectProfileRow(t, s, runStarted, bad, false)
	plain := emptyTree(tree)
	started := bad
	started.RunID = session.NewID()
	projectProfileRow(t, plain, runStarted, started, true)
	projectProfileRow(t, plain, runFinished, finishRecord{RunID: started.RunID, State: failed}, true)
	projectProfileRow(t, plain, runStarted, root, false)
	override := root
	override.Selection.Model = "test/vendor/other"
	if _, err := s.project(s.view.Seq+1, override, publishedV2DriverRules); err != nil {
		t.Fatalf("temporary model override: %v", err)
	}
	bad = root
	bad.Selection.Permission = driver.AllEffects
	projectProfileRow(t, s, runStarted, bad, false)
	bad = root
	p.InitialPrompt = "different revision"
	bad.Profile, bad.Rules = treeProfileRecords(t, p, bad.Selection, "", "")
	projectProfileRow(t, s, runStarted, bad, false)
	p.InitialPrompt = ""
	payload, err := driver.NewHandoff("PRIVATE handoff")
	if err != nil {
		t.Fatal(err)
	}
	confirm := func(target startRecord) startRecord {
		h := handoffRecord{Source: s.rootBinding(), BaseSeq: s.view.Seq, Bytes: payload.Bytes(), SHA256: payload.SHA256()}
		h.ConfirmationSHA256 = h.digest(target.InstanceID, tree, target.Workspace, target.WorkspaceID, driver.Selection(target.Selection), target.PromptLanguage)
		target.Handoff = &h
		return target
	}
	for _, backend := range []string{"codex", "claude"} {
		target := acpJournalStart(t, config, dir, tree, backend)
		projectProfileRow(t, s, runStarted, confirm(target), false)
		target.Profile, target.Rules = treeProfileRecords(t, p, target.Selection, "", "")
		bad := target
		bad.Selection.Permission = driver.AllEffects
		projectProfileRow(t, s, runStarted, confirm(bad), false)
		seq := s.view.Seq + 1
		start(confirm(target))
		if s.selection != driver.Selection(root.Selection) || s.rootProfile != root.Profile {
			t.Fatal("handoff start replaced the effective binding")
		}
		if backend == "codex" {
			projectProfileRow(t, s, runFinished, finishRecord{RunID: target.RunID, State: failed, ReclaimScope: proctree.Tree}, true)
			continue
		}
		projectProfileRow(t, s, handoffApplied, handoffReceiptRecord{RunID: target.RunID, TaskID: tree, StartSeq: seq,
			BackendRef: target.Selection.BackendRef, SHA256: payload.SHA256()}, true)
		projectProfileRow(t, s, runFinished, finishRecord{RunID: target.RunID, State: completed, ReclaimScope: proctree.Tree}, true)
		if s.selection != driver.Selection(target.Selection) || s.rootProfile != root.Profile || s.firstRoot != driver.Selection(root.Selection) {
			t.Fatal("handoff receipt lost the target or original profile ceiling")
		}
		target.RunID = session.NewID()
		start(target)
	}
}

func TestTreeProfileParentAndTaskConstraints(t *testing.T) {
	tree := session.NewID()
	root, child := treeInputFixture(t, tree, 1)
	p := treeProfileTemplate(agentprofile.Star, "")
	p.Role = driver.RoleExplore
	root.Selection.Role, root.Selection.Mode, root.Selection.Permission, root.Selection.PermissionTier = p.Role, driver.Plan, driver.Task, driver.TierPlan
	root.Profile, root.Rules = treeProfileRecords(t, p, root.Selection, "", "")
	s := emptyTree(tree)
	projectProfileRow(t, s, runStarted, root, true)
	projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: tree, Seq: 1, State: running}, true)
	p = treeProfileTemplate(agentprofile.Planet, "")
	child.Profile, _ = treeProfileRecords(t, p, child.Selection, "", "")
	projectProfileRow(t, s, taskAdmitted, child, false)
	child.Selection.Mode, child.Selection.Permission, child.Selection.PermissionTier = driver.Plan, 0, driver.TierPlan
	for name, edit := range map[string]func(*taskAdmissionRecord){
		"kind":      func(c *taskAdmissionRecord) { c.Profile.Kind = agentprofile.Star },
		"role":      func(c *taskAdmissionRecord) { c.Profile.Role = driver.RoleWeb },
		"mode":      func(c *taskAdmissionRecord) { c.Selection.RequestedMode = driver.Plan },
		"worktree":  func(c *taskAdmissionRecord) { c.Profile.Worktree = agentprofile.Isolated },
		"backend":   func(c *taskAdmissionRecord) { c.Selection.BackendRef = session.NewID() },
		"ACP child": func(c *taskAdmissionRecord) { c.Selection.Driver = v2ACPDriver },
	} {
		t.Run(name, func(t *testing.T) {
			bad := child
			edit(&bad)
			projectProfileRow(t, s, taskAdmitted, bad, false)
		})
	}
	projectProfileRow(t, s, taskAdmitted, child, true)
	projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: child.TaskID, Seq: 3, State: failed}, true)
	child.Op, child.Input = "resume", &inputRecord{Kind: inputDelegation, State: inputUnrecorded}
	bad := child
	bad.Selection.Permission = driver.Task
	projectProfileRow(t, s, taskAdmitted, bad, false)
	projectProfileRow(t, s, taskAdmitted, child, true)
}

func TestTreeProfileChildBindings(t *testing.T) {
	for _, kind := range []string{"official", "isolated", "unbound"} {
		t.Run(kind, func(t *testing.T) {
			tree := session.NewID()
			root, child := treeInputFixture(t, tree, 1)
			s := emptyTree(tree)
			projectProfileRow(t, s, runStarted, root, true)
			projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: tree, Seq: 1, State: running}, true)
			p := treeProfileTemplate(agentprofile.Planet, "")
			if kind == "official" {
				child.Selection = acpJournalStart(t, t.TempDir(), root.Workspace, tree, "codex").Selection
			}
			if kind == "isolated" {
				p.Worktree, child.WorktreeMode = agentprofile.Isolated, isolateWorktree
				child.Worktree = &worktreeBinding{Key: worktreeKey(tree, child.TaskID), RepoRoot: root.Workspace,
					RepoID: root.WorkspaceID, CommonDir: filepath.Join(root.Workspace, ".git"),
					CommonID: "unix:1:2", BaseCommit: strings.Repeat("a", 40)}
			}
			profile, rules := treeProfileRecords(t, p, child.Selection, "", "")
			start := outputRecord{RunID: root.RunID, AdmissionSeq: new(int64(3)), Selection: child.Selection, Rules: rules,
				Event: driver.Event{Type: "task_start", TaskID: child.TaskID, Text: child.Selection.Role}}
			if kind != "unbound" {
				child.Profile = profile
			}
			if kind == "official" {
				child.Selection.BackendRef = ""
				bad := child
				bad.Selection.Permission = driver.FileWrite
				projectProfileRow(t, s, taskAdmitted, bad, false)
			}
			if kind == "isolated" {
				bad := child
				bad.Selection.Permission |= driver.Shell
				projectProfileRow(t, s, taskAdmitted, bad, false)
			}
			projectProfileRow(t, s, taskAdmitted, child, true)
			projectProfileRow(t, s, taskState, taskStateRecord{RunID: root.RunID, TaskID: tree, Seq: 1, State: waiting, Children: []int64{3}}, true)
			if kind == "isolated" {
				projectProfileRow(t, s, driverOutput, start, false)
				projectProfileRow(t, s, worktreeAllocated, worktreeAllocationRecord{RunID: root.RunID, TaskID: child.TaskID,
					AdmissionSeq: 3, Key: child.Worktree.Key, OID: child.Worktree.BaseCommit,
					DirectoryID: "unix:1:3", RegistrationID: "unix:1:4"}, true)
			}
			if kind == "unbound" {
				projectProfileRow(t, s, driverOutput, start, false)
				start.Rules = new(rulesRecord(emptyTaskRules()))
			} else {
				bad := start
				bad.Rules = new(*rules)
				bad.Rules.Sources = []driver.RuleSource{}
				projectProfileRow(t, s, driverOutput, bad, false)
			}
			projectProfileRow(t, s, driverOutput, start, true)
		})
	}
}

func TestTreeProfileCommitReplayAndReceipts(t *testing.T) {
	config, treeID := t.TempDir(), session.NewID()
	root, child := treeInputFixture(t, treeID, 1)
	// Same text and digest, different templates and invocation identities.
	const prompt = "PRIVATE 只读提示 🌟"
	star := treeProfileTemplate(agentprofile.Star, prompt)
	planet := treeProfileTemplate(agentprofile.Planet, prompt)
	for _, p := range []agentprofile.ProfileV1{star, planet} {
		raw, err := p.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		writeCoreRule(t, config, "profiles/profile-"+p.ProfileID+".json", string(raw))
	}
	root.Profile, root.Rules = treeProfileRecords(t, star, root.Selection, config, root.Workspace)
	var rules *rulesRecord
	child.Profile, rules = treeProfileRecords(t, planet, child.Selection, config, root.Workspace)
	if root.Rules.SHA256 != rules.SHA256 || root.Profile.Ref == child.Profile.Ref {
		t.Fatal("fixture did not isolate provenance from the delivery hash")
	}
	log, listener := historyDiskLog(t, config), newTestListener()
	hot := startTestCore(t, config, listener, log, noACPBackend(t))
	tree := hot.tree(treeID)
	defer hot.releaseTree(tree)
	tree.state = emptyTree(treeID)
	commit := func(typ string, record any) {
		t.Helper()
		tree.mu.Lock()
		defer tree.mu.Unlock()
		if err := hot.commit(t.Context(), tree, typ, record); err != nil {
			t.Fatalf("%s at %d: %v", typ, tree.state.view.Seq+1, err)
		}
	}
	reject := func(typ string, record any) {
		t.Helper()
		head := tree.state.view.Seq
		tree.mu.Lock()
		err := hot.commit(t.Context(), tree, typ, record)
		tree.mu.Unlock()
		requireCode(t, err, errStorage)
		rows := readTree(t, log, treeID)
		if tree.state.view.Seq != head || int64(len(rows)) != head {
			t.Fatal("rejected record advanced the committed head")
		}
		bad := memorySQLite(t)
		for _, row := range rows {
			appendSelectionTestRow(t, bad, treeID, row.Seq-1, row.Type, row.Payload)
		}
		appendSelectionTestRow(t, bad, treeID, head, typ, record)
		assertDamagedRuleTree(t, t.TempDir(), bad, treeID, root.RunID)
	}
	commit(runStarted, root)
	runningRoot := taskStateRecord{RunID: root.RunID, TaskID: treeID, Seq: 1, State: running}
	commit(taskState, runningRoot)
	rootReceipt := rulesReceiptRecord{RunID: root.RunID, TaskID: treeID, StartSeq: 1, SHA256: root.Rules.SHA256}
	commit(rulesApplied, rootReceipt)
	reject(rulesApplied, rootReceipt)
	var previous rulesReceiptRecord
	for _, seq := range []int64{4, 10} {
		body, err := session.NewTreeInput(treeID, root.RunID, child.TaskID, seq, "PRIVATE delegation")
		if err != nil {
			t.Fatal(err)
		}
		child.Input = inputWithBody(inputDelegation, inputRecorded, body)
		if seq == 10 {
			child.Op = "resume"
			bad := child
			bad.Profile = profileRecord{}
			reject(taskAdmitted, bad)
			bad = child
			bad.Profile.Ref.Scope = driver.ProjectScope
			reject(taskAdmitted, bad)
		}
		commit(taskAdmitted, child)
		commit(taskState, taskStateRecord{RunID: root.RunID, TaskID: treeID, Seq: 1, State: waiting, Children: []int64{seq}})
		start := outputRecord{RunID: root.RunID, AdmissionSeq: &seq, Selection: child.Selection,
			Event: driver.Event{Type: "task_start", TaskID: child.TaskID, Text: child.Selection.Role}}
		if seq == 4 {
			start.Rules = root.Rules
			reject(driverOutput, start)
			start.Rules = new(rulesRecord(emptyTaskRules()))
			reject(driverOutput, start)
		}
		start.Rules = rules
		commit(driverOutput, start)
		receipt := rulesReceiptRecord{RunID: root.RunID, TaskID: child.TaskID, StartSeq: seq + 2, SHA256: rules.SHA256}
		if seq == 4 {
			bad := receipt
			bad.StartSeq = 1
			reject(rulesApplied, bad)
			bad = receipt
			bad.SHA256 = strings.Repeat("a", 64)
			reject(rulesApplied, bad)
		} else {
			reject(rulesApplied, previous)
		}
		commit(rulesApplied, receipt)
		reject(rulesApplied, receipt)
		previous = receipt
		commit(driverOutput, outputRecord{RunID: root.RunID, AdmissionSeq: &seq,
			Event: driver.Event{Type: "task_end", TaskID: child.TaskID, State: driver.TaskCompleted, Text: completed}})
		commit(taskState, runningRoot)
	}
	commit(runFinished, finishRecord{RunID: root.RunID, State: completed})
	rows := readTree(t, log, treeID)
	peer := versionedPeer(t, listener, localipc.GroupCore)
	if boundary := subscribeWire(t, peer, "profile", treeID, 0); boundary.HeadSeq != 16 || boundary.Mode != "replay" {
		t.Fatalf("unexpected subscription boundary: %+v", boundary)
	}
	for _, row := range rows {
		event, ok := readWire(t, peer).(localipc.Event)
		if !ok || event.Event.Seq != row.Seq || !bytes.Equal(event.Event.Payload, expectedTreePayload(t, row)) ||
			bytes.Contains(row.Payload, []byte("PRIVATE")) || bytes.Contains(row.Payload, []byte("initial_prompt")) ||
			bytes.Contains(event.Event.Payload, []byte(`"input"`)) {
			t.Fatalf("unexpected private data or wrong projection at %d", row.Seq)
		}
	}
	if err := hot.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []agentprofile.ProfileV1{star, planet} {
		if err := os.Remove(filepath.Join(config, "profiles", "profile-"+p.ProfileID+".json")); err != nil {
			t.Fatal(err)
		}
	}
	cold := startTestCore(t, config, newTestListener(), historyDiskLog(t, config), noACPBackend(t))
	clear(cold.drivers)
	run := localipc.StartTurnResult{TreeID: treeID, RunID: root.RunID}
	requireStatus(t, cold, localipc.RunParams(run), completed)
	for _, c := range []*Core{hot, cold} {
		state := c.trees[treeID].state
		if state.rootProfile != root.Profile || state.nodes[child.TaskID].profile != child.Profile {
			t.Fatal("frozen profile metadata changed")
		}
	}
	var after int64
	for _, seq := range []int64{1, 6, 12} {
		want, taskID := rules, child.TaskID
		if seq == 1 {
			want, taskID = root.Rules, treeID
		}
		raw, err := json.Marshal(want)
		got := queryRules(t, cold, run, after)
		if err != nil || len(got) != 1 || got[0].TaskID != taskID || got[0].StartSeq != seq ||
			got[0].State != driver.RulesApplied || !bytes.Equal(got[0].Rules, raw) {
			t.Fatalf("wrong cold rules at %d: %+v, %v", seq, got, err)
		}
		after = seq
	}
	if len(queryRules(t, cold, run, after)) != 0 || cold.snapshot != nil || len(cold.workspaces) != 0 {
		t.Fatal("cold lookup found extra starts or initialized execution")
	}
}
