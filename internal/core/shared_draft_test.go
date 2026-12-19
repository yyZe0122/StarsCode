package core

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestSharedContextDeliveryExclusionsAndWithdrawals(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	run := sharedTestRun(t, c, calls, dir, "", "root request", func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: "original reply"})
	})
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	target := s.selection
	target.Driver, target.BackendRef = "target", session.NewID()
	body, plan, initial, err := c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, nil, 4096)
	if err != nil || len(plan.Sent) != 2 {
		t.Fatalf("initial selection: %+v, %v", plan, err)
	}
	reply := s.shared.sources[s.view.Seq]
	removed := reply.block("", 1, reply.reply.Text)
	edited := strings.Replace(body, removed.text, "", 1)
	_, plan, delivery, err := c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, &edited, 4096)
	if err != nil || !slices.Equal(plan.Skipped, []string{removed.ref}) || !slices.Equal(plan.Sent, initial.Sent[:1]) || delivery.Edited {
		t.Fatalf("manual deletion: %+v, %v", plan, err)
	}
	raw, err := json.Marshal(delivery)
	var replay sharedDelivery
	if err != nil || json.Unmarshal(raw, &replay) != nil || !reflect.DeepEqual(&replay, delivery) ||
		strings.Contains(string(raw), "request") || s.checkSharedDelivery(target, &replay) != nil {
		t.Fatal("manifest did not survive private replay")
	}
	for _, bad := range []*sharedDelivery{
		{Sent: []string{"1:1:9999"}, Skipped: []string{}},
		{Sent: []string{"1:3:1"}, Skipped: []string{}},
		{Sent: delivery.Sent, Skipped: delivery.Sent},
		{Sent: []string{}, Skipped: nil},
	} {
		if s.checkSharedDelivery(target, bad) == nil {
			t.Fatal("forged or duplicate receipt was accepted")
		}
	}

	// Apply to a tentative replay copy. The live projection must not
	// acquire receipts or a target until its own publication.
	copyState := *s
	copyState.shared = s.shared.clone()
	copyState.shared.targets[sharedKey(target)] = target
	copyState.applySharedDelivery(target, &replay)
	if _, ok := s.sharedTarget(target); ok || len(s.shared.known) != 0 || s.sharedRestricted() {
		t.Fatal("trial replay mutated live history")
	}
	if got := copyState.sharedState(reply, 1, target); got != "excluded" {
		t.Fatalf("missing exclusion: %s", got)
	}
	r := sharedReader{c, t.Context(), &copyState, target.Permission, make(map[string]bool), ""}
	p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: run.TreeID, HeadSeq: s.view.Seq}
	page, err := r.page(p, target)
	if err != nil || len(page.Items) != 2 || page.Items[1].State != "excluded" || page.Items[1].Excerpt != "" || page.Items[1].Path != "" {
		t.Fatalf("target exclusions must be restoration markers only: %+v %v", page, err)
	}
	p.Keyword = "original reply"
	if page, err := r.page(p, target); err != nil || len(page.Items) != 0 {
		t.Fatal("a target exclusion could be searched")
	}
	_, plan, _, err = c.sharedDraft(&copyState, target, "resume", "", localipc.HandoffContext{}, nil, 4096)
	if err != nil || len(plan.Sent) != 0 || plan.OmittedCount != 0 {
		t.Fatalf("resume over a known input and a deleted answer: %+v, %v", plan, err)
	}
	replacement := target
	replacement.BackendRef = session.NewID()
	_, plan, _, err = c.sharedDraft(&copyState, replacement, "replace", "resume_point_missing", localipc.HandoffContext{}, nil, 4096)
	if err != nil || len(plan.Sent) != 0 || !slices.Equal(plan.Import.Refs, delivery.Sent) {
		t.Fatal("replacement lost an exclusion or inherited a different reference's knowledge")
	}
	_, plan, included, err := c.sharedDraft(&copyState, replacement, "replace", "resume_point_missing", localipc.HandoffContext{Include: []string{removed.ref}}, nil, 4096)
	if err != nil || !slices.Contains(plan.Import.Refs, removed.ref) {
		t.Fatalf("explicit restoration: %+v %v", plan, err)
	}
	copyState.applySharedDelivery(replacement, included)
	if copyState.sharedState(reply, 1, replacement) != "eligible" || copyState.sharedState(reply, 1, target) != "eligible" {
		t.Fatal("receipts and model exclusions were conflated")
	}

	// Free text and duplicate identifiers cannot claim an exact receipt.
	for _, edit := range []string{"original reply", body + removed.text, strings.Replace(body, "original reply", "edited reply", 1)} {
		_, plan, manual, err := c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, &edit, 4096)
		if err != nil || !manual.Edited || slices.Contains(plan.Sent, removed.ref) || !slices.Contains(plan.Skipped, removed.ref) {
			t.Fatalf("unattributed text inferred knowledge: %+v %v", plan, err)
		}
		draft := *s
		draft.shared = s.shared.clone()
		draft.applySharedDelivery(target, manual)
		draft.applyContextChange(s.view.Seq+1, contextChange{Ref: removed.ref, Op: "withdraw"})
		if !draft.sharedWithdrawn(target) {
			t.Fatal("possible recipient survived withdrawal")
		}
	}
	copyState.applyContextChange(s.view.Seq+1, contextChange{Ref: removed.ref, Op: "withdraw"})
	if copyState.sharedWithdrawn(target) || !copyState.sharedWithdrawn(replacement) || !copyState.sharedWithdrawn(s.selection) {
		t.Fatal("withdrawal did not distinguish a complete deletion from exposure")
	}
	_, _, _, err = c.sharedDraft(&copyState, replacement, "replace", "context_withdrawn", localipc.HandoffContext{}, &body, 4096)
	taskFailure(t, err, driver.InvalidHandoff)
}

func TestSharedWithdrawalExposurePaths(t *testing.T) {
	owner := driver.Selection{Driver: driver.NativeID, Provider: "test", Model: "test/native", BackendRef: "root"}
	target := func(ref string) driver.Selection {
		return driver.Selection{Driver: "codex", Provider: "work", Model: "work/" + ref, BackendRef: ref}
	}
	s := emptyTree(owner.BackendRef)
	s.inputVersion, s.active, s.selection = inputVersion, "first", owner
	s.startSharedRun()
	s.shared.add(sharedSource{seq: 1, run: s.active, kind: "reply", reply: localipc.RootReply{Text: strings.Repeat("a", sharedPartBytes+1)}})
	s.active = "next"
	parts := []string{"1:1:1", "1:1:2"}
	for range 2 {
		s.applySharedDelivery(target("sent"), &sharedDelivery{Sent: parts})
	}
	s.applySharedDelivery(target("edited"), &sharedDelivery{Edited: true, Skipped: parts})
	s.applySharedDelivery(target("basic"), nil)
	s.applySharedDelivery(target("import"), &sharedDelivery{Import: &importPlan{Refs: parts[:1]}})
	s.applySharedDelivery(target("skipped"), &sharedDelivery{Skipped: parts})
	s.selection = target("recall")
	s.applyRecall(2, recallRecord{Refs: parts[1:]})
	s.finishSharedRun(finishRecord{RunID: s.active}) // no context.received
	s.active = ""

	recipients := []string{"sent", "edited", "basic", "import", "recall"}
	if len(s.shared.exposedBySource[1]) != len(recipients) || len(s.shared.withdrawnBackends) != 0 {
		t.Fatal("exposure was duplicated or isolated a backend before withdrawal")
	}
	s.applyContextChange(3, contextChange{Ref: parts[1], Op: "withdraw"})
	for _, name := range recipients {
		id := identityOf(target(name))
		if !s.shared.exposed[sharedExposure{id, 1}] || !s.sharedWithdrawn(target(name)) {
			t.Fatalf("lost exposure or withdrawal for %s", name)
		}
		for _, part := range parts {
			if s.shared.known[sharedReceipt{id, part}] != (name == "sent") {
				t.Fatalf("wrong receipt for %s, part %s", name, part)
			}
		}
	}
	if !s.sharedWithdrawn(owner) || s.sharedWithdrawn(target("skipped")) {
		t.Fatal("withdrawal confused ownership with exclusion")
	}
	fresh := target("sent")
	fresh.BackendRef = "new"
	s.applySharedDelivery(fresh, nil)
	if s.sharedWithdrawn(fresh) || s.shared.exposed[sharedExposure{identityOf(fresh), 1}] {
		t.Fatal("a fresh backend inherited a withdrawn exposure")
	}
}

func TestSharedContextManifestLimit(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	run := sharedTestRun(t, c, calls, dir, "", "initial goal", func(call driverCall) {
		for range localipc.MaxSharedContextRefs {
			call.emit(driver.Event{Type: "tool_end", Tool: "read", ToolEvidence: &driver.ToolEvidence{Kind: "read", State: completed}})
		}
	})
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	body, plan, _, err := c.sharedDraft(s, s.selection, "open", "", localipc.HandoffContext{}, nil, driver.MaxHandoffBytes)
	if err != nil || len(plan.Sent) != localipc.MaxSharedContextRefs || plan.OmittedCount != 1 || len(plan.Skipped) != 0 || !strings.Contains(body, "initial goal") {
		t.Fatalf("manifest bounds: %v, sent %d, omitted %d", err, len(plan.Sent), plan.OmittedCount)
	}
	_, _, _, err = c.sharedDraft(s, s.selection, "open", "", localipc.HandoffContext{Include: append(plan.Sent, "1:1:1")}, nil, driver.MaxHandoffBytes)
	requireCode(t, err, errInvalidShared)
	full := strings.Repeat("x", driver.MaxHandoffBytes)
	got, edited, _, err := c.sharedDraft(s, s.selection, "open", "", localipc.HandoffContext{}, &full, driver.MaxHandoffBytes)
	if err != nil || got != full || len(edited.Skipped) != localipc.MaxSharedContextRefs || len(edited.Sent) != 0 {
		t.Fatalf("full user edit or omission accounting: %v", err)
	}
}

func TestSharedContextBudgetGapAndVersion(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	run := sharedTestRun(t, c, calls, dir, "", strings.Repeat("a", 8190)+"🌟 end", nil)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	s.handoffHistory.image, s.handoffHistory.video = true, true
	target := s.selection
	target.Driver, target.BackendRef = "target", session.NewID()
	body, plan, receipt, err := c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, nil, 4400)
	if err != nil || !strings.HasPrefix(body, s.handoffMediaNotice("")) || len(body) > 4400 || !slices.Equal(plan.Sent, []string{"1:1:1", "1:1:3"}) || plan.OmittedCount != 1 || len(plan.Skipped) != 0 {
		t.Fatalf("unexpected omissions: %+v, %v", plan, err)
	}
	_, same, again, err := c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, &body, 4400)
	if err != nil || !reflect.DeepEqual(plan, same) || !reflect.DeepEqual(receipt, again) {
		t.Fatal("budget omission became a manual deletion")
	}
	s.shared.targets[sharedKey(target)] = target
	s.applySharedDelivery(target, receipt)
	body, plan, _, err = c.sharedDraft(s, target, "resume", "", localipc.HandoffContext{}, nil, 8192)
	if err != nil || !slices.Equal(plan.Sent, []string{"1:1:2"}) || strings.Contains(body, "🌟 end") {
		t.Fatalf("filled wrong fragment gap: %+v, %v", plan, err)
	}
	_, _, _, err = c.sharedDraft(s, target, "open", "", localipc.HandoffContext{Include: []string{"1:1:2"}}, nil, 256)
	taskFailure(t, err, driver.HandoffContextOverflow)
	for _, edit := range []string{"  ", strings.Repeat("x", driver.MaxHandoffBytes+1), "Authorization: Bearer blocked"} {
		_, _, _, err = c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, &edit, driver.MaxHandoffBytes)
		taskFailure(t, err, driver.InvalidHandoff)
	}
	s.applyContextChange(s.view.Seq+1, contextChange{Ref: "1:1:2", Op: "confirm"})
	if s.checkSharedDelivery(target, receipt) == nil || s.sharedState(s.shared.sources[1], 1, target) != "eligible" {
		t.Fatal("stale version accepted or new decision inferred as known")
	}
}

func TestSharedContextAppliedSteerAndBusyUpdate(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	log := memorySQLite(t)
	c, _, calls := startTaskTreeCore(t, config, log, session.NewMemory())
	var id string
	for _, steer := range []string{"explicit correction", "Authorization: Bearer blocked"} {
		run := sharedTestRun(t, c, calls, dir, id, "base request", func(call driverCall) {
			ref := call.tasks.Parent
			tree := c.tree(ref.TreeID)
			defer c.releaseTree(tree)
			requireCode(t, c.UpdateSharedContext(t.Context(), localipc.UpdateSharedContextParams{
				Workspace: dir, TreeID: ref.TreeID, BaseHeadSeq: ref.Seq, Op: "pin", Ref: "1:1:1",
			}), errRunBusy)
			_, err := c.SteerTurn(session.NewID(), localipc.SteerTurnParams{Workspace: dir, TreeID: ref.TreeID, RunID: ref.RunID, StartSeq: ref.Seq, BindingSeq: ref.Seq, Input: steer})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := c.claimSteer(tree.lease.Load())
			if err != nil || claim == nil || claim.Text != steer || claim.Settle(driver.SteerApplied) != nil {
				t.Fatalf("steer not applied: %v", err)
			}
			call.emit(driver.Event{Type: "delta", Text: "dependent reply"})
		})
		id = run.TreeID
		p := localipc.ReadSharedContextParams{Workspace: dir, TreeID: id, RunID: run.RunID, HeadSeq: taskTreeView(t, c, id).Seq}
		page := readSharedTestPage(t, c, p)
		if steer == "explicit correction" {
			if len(page.Items) != 3 || page.Items[1].Kind != "steer" || page.Items[1].Excerpt != steer {
				t.Fatalf("missing applied steer: %+v", page)
			}
		} else if len(page.Items) != 1 || page.Items[0].Kind != "input" {
			t.Fatalf("sensitive steer escaped: %+v", page)
		}
	}
}
