package core

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestSharedContextDraftChronology(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	first := sharedTestRun(t, c, calls, dir, "", "current goal", func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: "obsolete answer"})
	})
	sharedTestRun(t, c, calls, dir, first.TreeID, "use the new value", func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: "new answer, next step pending"})
	})
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	// Reproduce the original source positions without adding filler events.
	s := *tree.state
	s.shared.order, s.shared.sources = nil, make(map[int64]sharedSource)
	for i, seq := range []int64{65, 71, 72, 153} {
		src := tree.state.shared.sources[tree.state.shared.order[i]]
		src.seq = seq
		s.shared.add(src)
	}
	correction := s.shared.sources[72].ref
	s.applyContextChange(160, contextChange{Op: "correct", Ref: "72:72:1", Input: &inputRecord{Ref: &correction}})
	m := new(importMaterial)
	body, plan, d, err := c.selectSharedDraft(&s, "", s.selection, "replace", "resume_point_missing", localipc.HandoffContext{}, nil, driver.MaxHandoffBytes, m, 256<<10)
	want := []string{"65:65:1", "71:71:1", "72:160:1", "153:153:1"}
	if err != nil || !slices.Equal(plan.Import.Refs, want) || !slices.Equal(d.Import.Refs, want) ||
		!slices.Equal(m.priority, []int{2, 0, 3, 1}) || body != sharedHeader+strings.Join(m.blocks, "") {
		t.Fatalf("selection order #72,#65,#153,#71 leaked into delivery: %+v %v %v", plan, m.priority, err)
	}
	for i, ref := range want {
		if !strings.HasPrefix(m.blocks[i], "["+ref+"]") {
			t.Fatal("wrong block", i, m.blocks[i])
		}
	}
	if !strings.Contains(m.blocks[2], "User correction\n> use the new value") {
		t.Fatal("missing correction", body)
	}
	// Both budgets must protect the correction and goal, then the
	// recent answer, even though the obsolete answer is earlier.
	kept := strings.TrimSpace(m.blocks[0]) + "\n" + strings.TrimSpace(m.blocks[2]) + "\n" + strings.TrimSpace(m.blocks[3])
	if got := contextpack.ImportSummaryByPriority("", m.blocks, m.priority, len(kept)); got != kept {
		t.Fatal("wrong local selection", got)
	}
	body, open, direct, err := c.sharedDraft(&s, s.selection, "open", "", localipc.HandoffContext{}, nil, len(sharedHeader+m.blocks[0]+m.blocks[2]))
	if err != nil || body != sharedHeader+m.blocks[0]+m.blocks[2] || !slices.Equal(open.Sent, []string{want[0], want[2]}) ||
		!slices.Equal(direct.Sent, open.Sent) || open.OmittedCount != 2 {
		t.Fatal("draft budget changed selection", open, err)
	}
}

func TestSharedContextNumericPartsAndRetainedOrder(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	run := sharedTestRun(t, c, calls, dir, "", strings.Repeat("界", 13000), nil)
	tree := c.tree(run.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	s.applyContextChange(s.view.Seq+1, contextChange{Op: "confirm", Ref: "1:1:1"})
	src := s.shared.sources[1]
	target := s.selection
	target.Driver, target.BackendRef = "other", session.NewID()
	s.shared.excluded[sharedExclusion{sharedKey(target), 1, 10}] = true
	req := localipc.HandoffContext{Include: []string{src.reference(10), src.reference(2)}, Exclude: []string{src.reference(4)}}
	var want []string
	for _, part := range []int64{1, 2, 3, 5, 6, 7, 8, 9, 10} {
		want = append(want, src.reference(part))
	}
	body, plan, d, err := c.sharedDraft(s, target, "open", "", req, nil, driver.MaxHandoffBytes)
	if err != nil || !slices.Equal(plan.Sent, want) || !slices.Equal(d.Sent, want) || !slices.Equal(d.Restored, []int{8}) {
		t.Fatal("part order or restoration", plan, d, err)
	}
	parts := sharedParts(strings.Repeat("界", 13000))
	one, three := src.block("", 1, parts[0]), src.block("", 3, parts[2])
	edited := strings.Replace(body, one.text, "handwritten note\n", 1) + three.text
	want = slices.Delete(want, 2, 3)[1:]
	m := new(importMaterial)
	got, plan, d, err := c.selectSharedDraft(s, "", target, "replace", "resume_point_missing", req, &edited, driver.MaxHandoffBytes, m, 256<<10)
	if err != nil || got != edited || !d.Edited || !slices.Equal(plan.Import.Refs, want) || !slices.Equal(d.Import.Refs, want) ||
		!slices.Equal(d.Restored, []int{6}) || !slices.Equal(plan.Skipped, []string{src.reference(4), one.ref, three.ref}) ||
		!slices.Equal(m.priority, []int{0, 6, 1, 2, 3, 4, 5}) || !strings.Contains(m.prefix, "handwritten note") {
		t.Fatal("edited selection or restoration", plan, d, m.priority, err)
	}
	for i, ref := range want {
		if !strings.HasPrefix(m.blocks[i], "["+ref+"]") || strings.Contains(m.blocks[i], "handwritten note") {
			t.Fatal("unattributed material in import", i)
		}
	}
}

func TestSharedContextDuplicateChild(t *testing.T) {
	dir, config := t.TempDir(), configHome(t)
	writeTaskTreeConfig(t, config, "http://127.0.0.1", taskTreeChat(1, 8, 0))
	c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
	const answer = "complete answer\r\nwith details"
	first := sharedTestRun(t, c, calls, dir, "", "goal", func(call driverCall) {
		call.emit(driver.Event{Type: "tool_end", Tool: "read", ToolEvidence: &driver.ToolEvidence{
			Kind: "read", State: completed, Path: "file.go", SHA256: strings.Repeat("b", 64),
		}})
		results, err := call.tasks.Dispatch(call.ctx, []driver.TaskWork{{Prompt: "review", Spec: taskSpec(driver.NativeID, driver.Agent),
			Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
				if _, err := opts.TaskStarted(emptyTaskRules()); err != nil {
					return "", err
				}
				opts.ChildFinal(answer)
				return "done", nil
			},
		}})
		if err != nil || len(results) != 1 || results[0].Err != nil {
			t.Fatal("child settlement", results, err)
		}
		call.emit(driver.Event{Type: "delta", Text: answer})
	})
	long := strings.Repeat("a", sharedPartBytes)
	sharedTestRun(t, c, calls, dir, first.TreeID, long, func(call driverCall) {
		call.emit(driver.Event{Type: "delta", Text: answer})
	})
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	s := tree.state
	target := s.selection
	target.Driver, target.BackendRef = "other", session.NewID()
	child, reply := s.shared.sources[s.shared.order[2]], s.shared.sources[s.shared.order[3]]
	childRef, replyRef := child.reference(1), reply.reference(1)
	body, plan, d, err := c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, nil, driver.MaxHandoffBytes)
	if err != nil || child.kind != "child" || reply.kind != "reply" || len(plan.Sent) != 5 || plan.OmittedCount != 1 ||
		len(plan.Skipped) != 0 || slices.Contains(plan.Sent, childRef) || strings.Contains(body, childRef) ||
		!slices.Contains(plan.Sent, replyRef) || strings.Count(body, "complete answer") != 2 {
		t.Fatal("default duplicate", body, plan, err)
	}
	// The lower-ranked tool still fits when the redundant child is skipped
	// before charging either the draft bytes or the manifest.
	refBudget := 0
	for _, ref := range plan.Sent {
		refBudget += len(ref) + 3
	}
	if got, tight, _, err := c.selectSharedDraft(s, "", target, "open", "", localipc.HandoffContext{}, nil, len(body), nil, refBudget); err != nil ||
		got != body || tight.OmittedCount != 1 || !strings.Contains(got, "path=file.go") {
		t.Fatal("duplicate consumed budget", tight, err)
	}
	_, replace, _, err := c.sharedDraft(s, target, "replace", "resume_point_missing", localipc.HandoffContext{}, nil, driver.MaxHandoffBytes)
	if err != nil || !slices.Equal(replace.Import.Refs, plan.Sent) || replace.OmittedCount != 1 {
		t.Fatal("import scope", replace, err)
	}
	for _, edit := range []string{body, strings.Replace(body, "complete answer", "changed", 1)} {
		_, _, delivery, err := c.sharedDraft(s, target, "open", "", localipc.HandoffContext{}, &edit, driver.MaxHandoffBytes)
		if err != nil {
			t.Fatal(err)
		}
		state := *s
		state.shared, state.selection = s.shared.clone(), target
		state.applySharedDelivery(target, delivery)
		reader := sharedReader{c, t.Context(), &state, target.Permission, make(map[string]bool), ""}
		got, refs, err := reader.recallPage(driver.RecallArgs{Ref: childRef})
		if err != nil || state.sharedState(child, 1, target) != "eligible" || !slices.Equal(refs, []string{childRef}) ||
			!strings.Contains(got, "complete answer") || (state.sharedState(reply, 1, target) == "known") != (edit == body) {
			t.Fatal("omission or edit inferred a receipt or lost evidence", delivery, got, err)
		}
		state.shared.targets[sharedKey(target)] = target
		_, delta, _, err := c.sharedDraft(&state, target, "resume", "", localipc.HandoffContext{}, nil, driver.MaxHandoffBytes)
		if err != nil || !slices.Equal(delta.Sent, []string{childRef}) || delta.OmittedCount != 0 {
			t.Fatal("an already known or excluded reply suppressed a new child excerpt", delta, err)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*sharedSource, *sharedSource, *localipc.HandoffContext)
	}{
		{"explicit child", func(_, _ *sharedSource, req *localipc.HandoffContext) { req.Include = []string{childRef} }},
		{"explicit reply", func(_, _ *sharedSource, req *localipc.HandoffContext) { req.Include = []string{replyRef} }},
		{"reply excluded, same answer in another turn", func(_, _ *sharedSource, req *localipc.HandoffContext) { req.Exclude = []string{replyRef} }},
		{"independent worktree", func(ch, _ *sharedSource, _ *localipc.HandoffContext) { ch.isolated = true }},
		{"pinned", func(ch, _ *sharedSource, _ *localipc.HandoffContext) { ch.pinned = true }},
		{"confirmed", func(ch, _ *sharedSource, _ *localipc.HandoffContext) { ch.confirmed = true }},
		{"corrected", func(ch, _ *sharedSource, _ *localipc.HandoffContext) { ch.corrected, ch.confirmed = true, true }},
		{"pinned reply", func(_, r *sharedSource, _ *localipc.HandoffContext) { r.pinned = true }},
		{"confirmed reply", func(_, r *sharedSource, _ *localipc.HandoffContext) { r.confirmed = true }},
		{"truncated child", func(ch, _ *sharedSource, _ *localipc.HandoffContext) { ch.prefix = true }},
		{"child shortened to fit its status line", func(ch, r *sharedSource, _ *localipc.HandoffContext) {
			ch.ref = s.shared.sources[s.shared.order[4]].ref
			r.reply.Text = handoffExcerpt(long, sharedPartBytes-len(ch.statusText(""))-1, replyCutFor(""))
		}},
		{"truncated reply", func(_, r *sharedSource, _ *localipc.HandoffContext) { r.reply.Truncated = true }},
		{"partial match", func(_, r *sharedSource, _ *localipc.HandoffContext) { r.reply.Text += "!" }},
		{"different line endings", func(_, r *sharedSource, _ *localipc.HandoffContext) {
			r.reply.Text = strings.ReplaceAll(answer, "\r\n", "\n")
		}},
		{"failed child", func(ch, _ *sharedSource, _ *localipc.HandoffContext) {
			ch.status, ch.ref = failed, session.TreeInputRef{}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, ch, root := *s, child, reply
			st.shared = s.shared.clone()
			req := localipc.HandoffContext{}
			tc.change(&ch, &root, &req)
			st.shared.sources[ch.seq], st.shared.sources[root.seq] = ch, root
			_, plan, _, err := c.sharedDraft(&st, target, "open", "", req, nil, driver.MaxHandoffBytes)
			if err != nil || !slices.Contains(plan.Sent, childRef) || plan.OmittedCount != 0 ||
				!slices.Equal(plan.Skipped, req.Exclude) {
				t.Fatal("child incorrectly suppressed", plan, err)
			}
		})
	}
	if s.sharedState(child, 1, target) != "eligible" || !slices.Equal(d.Sent, plan.Sent) {
		t.Fatal("drafting changed the original evidence or receipts")
	}
}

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
