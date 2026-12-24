package core

import (
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// A fresh preview reads the original questions as well as the event log.
func copyHandoffPrefix(t *testing.T, src treeLog, tree string, rows []session.TreeEvent) *session.SQLiteStore {
	t.Helper()
	log, err := diskSQLite(t, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		ctx := t.Context()
		if row.Type == runStarted {
			ref := claudeRecord[startRecord](t, row).Input.Ref
			text, err := src.ReadTreeInput(ctx, *ref)
			if err != nil {
				t.Fatal(err)
			}
			in, err := session.NewTreeInput(tree, ref.RunID, tree, row.Seq, text)
			if err != nil {
				t.Fatal(err)
			}
			ctx = session.WithTreeInput(ctx, in)
		}
		if _, err := appendFixtureEvent(log, ctx, tree, row.Seq-1, row.Type, row.Payload); err != nil {
			t.Fatal(err)
		}
	}
	return log
}

func TestHandoffDispatchEvidence(t *testing.T) {
	for _, id := range []string{driver.NativeID, codex.ID, "claude", v2ACPDriver, v2Antigravity, "unknown"} {
		t.Run(id, func(t *testing.T) {
			a := handoffAttempt{target: driver.Selection{Driver: id}}
			root := taskCall{selection: a.target}
			s := treeState{
				active: "run", calls: make(map[string]taskCall), handoffs: make(map[string]handoffAttempt),
				ruleStarts: map[string][]turnRuleStart{"run": {{taskID: "root", rules: &rulesRecord{Bytes: 1}}}},
			}
			s.view.TreeID = "root"
			check := func(uncertain bool) {
				t.Helper()
				s.calls["root"] = root
				// Driver setup may conservatively report an unconfirmed delivery.
				detail := s.handoffFinishError(a, driver.HandoffUnconfirmed)
				for _, row := range []finishRecord{
					{RunID: s.active, State: failed, Error: detail},
					{RunID: s.active, State: cancelled, RunResolution: manualLostRun},
				} {
					s.handoffs[s.active] = a
					s.finishHandoff(row)
					expected := ""
					if uncertain {
						expected = string(driver.HandoffUnconfirmed)
					} else if row.State == failed {
						expected = localipc.HandoffNotSent
					}
					if got := s.handoffs[s.active].reason; got != expected {
						t.Fatalf("resolution=%q, reason=%q, want %q", row.RunResolution, got, expected)
					}
				}
			}
			check(false)
			root.started = true
			check(id == "unknown")
			s.ruleStarts[s.active][0].applied = true
			check(id == "unknown" || id == driver.NativeID)
			root.mainCall = 4
			check(true)
			if got := s.handoffFinishError(a, driver.HandoffContextOverflow); got != string(driver.HandoffUnconfirmed) {
				t.Fatalf("dispatch followed by an overflow unlocked the attempt: %q", got)
			}
		})
	}
}

func TestHandoffNotSentRequiresCommittedFailure(t *testing.T) {
	for _, action := range []string{"open", "resume", "replace"} {
		a := handoffAttempt{target: driver.Selection{Driver: codex.ID}, record: handoffRecord{Action: action}}
		s := treeState{active: "run", handoffs: make(map[string]handoffAttempt)}
		s.view.TreeID = "root"
		s.calls = map[string]taskCall{"root": {started: true, selection: a.target}}
		for _, tc := range []struct{ state, detail, want string }{
			{failed, "", ""},
			{cancelled, "", ""},
			{cancelled, handoffTurnFailed, ""},
			{failed, string(driver.HandoffUnconfirmed), string(driver.HandoffUnconfirmed)},
			{failed, handoffTurnFailed, localipc.HandoffNotSent},
			{failed, string(driver.OfficialPermissionUnavailable), localipc.HandoffNotSent},
		} {
			want := tc.want
			if action == "replace" && want == localipc.HandoffNotSent {
				want = ""
			}
			s.handoffs[s.active] = a
			s.finishHandoff(finishRecord{RunID: s.active, State: tc.state, Error: tc.detail})
			if got := s.handoffs[s.active].reason; got != want {
				t.Errorf("%s %s %q: got %q, want %q", action, tc.state, tc.detail, got, want)
			}
		}
	}
}

func TestHandoffLostRunSettlement(t *testing.T) {
	for _, action := range []string{"open", "resume", "replace"} {
		t.Run(action, func(t *testing.T) {
			f, c, l, peer := newSharedHandoff(t)
			var p localipc.PrepareHandoffParams
			var preview localipc.PrepareHandoffResult
			if action == "open" {
				first := handoffStart(t, peer, "original", f.nativeParams("native context", nil))
				handoffFinish(t, c, l, first, completed)
				p = f.switchParams(first.TreeID, codex.ID, "work/vendor/model", nil)
				p.Context = contextQuestion("return")
				preview = sharedPreview(t, peer, p, "open", "")
			} else {
				p, preview = leaveSharedCodex(t, f, c, l, peer)
				if action == "replace" {
					f.setBehavior(t, "resume-external")
					handoffWireError(t, callWire(t, peer, "old", "start_turn", sharedConfirmation(p, preview, "return")), "old", string(driver.HandoffResumeUnverified))
					f.setBehavior(t, "")
					p.Context.Fresh = true
					preview = sharedPreview(t, peer, p, "replace", string(driver.HandoffResumeUnverified))
				}
			}
			run := handoffStart(t, peer, "deliver", sharedConfirmation(p, preview, "return"))
			handoffFinish(t, c, l, run, completed)
			applied := handoffQueryRun(t, peer, run)
			rows := readTree(t, f.log, run.TreeID)
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			// Reopen only the committed prefix visible to a successor Core.
			for _, stage := range []string{runStarted, taskState, handoffCompacted, modelCalled, handoffApplied} {
				if stage == handoffCompacted && action != "replace" {
					continue
				}
				at := slices.IndexFunc(rows[preview.BaseSeq:], func(e session.TreeEvent) bool { return e.Type == stage })
				if at < 0 {
					t.Fatalf("missing %s", stage)
				}
				prefix := rows[:int(preview.BaseSeq)+at+1]
				if action == "open" && stage == taskState {
					t.Run("prior unconfirmed verdict", func(t *testing.T) {
						log := copyHandoffPrefix(t, f.log, run.TreeID, prefix)
						appendSelectionTestRow(t, log, run.TreeID, int64(len(prefix)), runFinished, finishRecord{
							RunID: run.RunID, State: failed, ReclaimScope: proctree.Tree, Error: string(driver.HandoffUnconfirmed),
						})
						_, _, client := f.open(t, log)
						got := handoffQueryRun(t, client, run)
						if got.Reason != string(driver.HandoffUnconfirmed) || got.Effective != preview.Source {
							t.Fatalf("reclassified an earlier finish without a model call: %+v", got)
						}
						handoffWireError(t, callWire(t, client, "retry", localipc.PrepareHandoff, p), "retry", string(driver.HandoffUnconfirmed))
					})
				}
				for _, state := range []string{failed, cancelled} {
					t.Run(stage+"/"+state, func(t *testing.T) {
						log := copyHandoffPrefix(t, f.log, run.TreeID, prefix)
						host, listener, client := f.open(t, log)
						before := len(f.trace(t))
						if err := host.ResolveRootRun(t.Context(), localipc.ResolveRootRunParams{
							Workspace: f.work, TreeID: run.TreeID, BaseHeadSeq: int64(len(prefix)), State: state, Confirmed: true,
						}); err != nil {
							t.Fatal(err)
						}
						reason := ""
						if stage == handoffCompacted || stage == modelCalled {
							reason = string(driver.HandoffUnconfirmed)
						}
						for _, cold := range []bool{false, true} {
							if cold {
								if err := host.Close(); err != nil {
									t.Fatal(err)
								}
								host, listener, client = f.open(t, log)
							}
							got := handoffQueryRun(t, client, run)
							if stage == handoffApplied {
								if got.State != localipc.HandoffApplied || got.Reason != "" || got.Effective != applied.Effective {
									t.Fatalf("lost receipt %+v", got)
								}
							} else if got.State != localipc.HandoffUnconfirmed || got.Effective != preview.Source || got.Reason != reason {
								t.Fatalf("cold=%v, reason=%q, want %q with source retained", cold, got.Reason, reason)
							}
							if action == "replace" && (got.Import == nil || (got.Import.Result != nil) != (reason != "" || stage == handoffApplied)) {
								t.Fatalf("wrong product at %s: %+v", stage, got.Import)
							}
							if reason != "" {
								handoffWireError(t, callWire(t, client, "retry", localipc.PrepareHandoff, p), "retry", string(driver.HandoffUnconfirmed))
								_, err := host.CheckpointCommand(t.Context(), localipc.RewindPreview, localipc.CheckpointParams{
									Workspace: f.work, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: int64(len(prefix) + 1), Scope: "conversation",
								})
								requireCode(t, err, localipc.CommandError(driver.HandoffUnconfirmed))
							} else if stage != handoffApplied {
								sharedPreview(t, client, p, action, preview.Plan.Reason)
							}
						}
						if stage == modelCalled {
							next := handoffStart(t, client, "unrelated", f.nativeParams("continue the source", &run.TreeID))
							handoffFinish(t, host, listener, next, completed)
							if err := host.Close(); err != nil {
								t.Fatal(err)
							}
							_, _, client = f.open(t, log)
							other := f.switchParams(run.TreeID, codex.ID, "alt/vendor/other", nil)
							other.Context = contextQuestion("return")
							handoffWireError(t, callWire(t, client, "redirect", localipc.PrepareHandoff, other), "redirect", string(driver.HandoffUnconfirmed))
							same := p
							same.Context = contextQuestion("different question")
							handoffWireError(t, callWire(t, client, "reuse", localipc.PrepareHandoff, same), "reuse", string(driver.HandoffUnconfirmed))
							other.Context = same.Context
							sharedPreview(t, client, other, "open", "")
						}
						if len(f.trace(t)) != before {
							t.Fatal("manual settlement or recovery contacted Codex")
						}
					})
				}
			}
		})
	}
}

func TestHandoffLostNativeBeforeModelCall(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	to, v := leaveSharedCodex(t, f, c, l, peer)
	rows := readTree(t, f.log, to.TreeID)
	// Native appends the question to its own store just before this receipt.
	ack := claudeRecord[handoffReceiptRecord](t, rows[v.Source.Seq-1])
	prefix := rows[:v.Source.Seq-1]
	if slices.ContainsFunc(prefix[ack.StartSeq-1:], func(r session.TreeEvent) bool { return r.Type == modelCalled }) {
		t.Fatal("expected Native receipt before the first model call")
	}
	log := copyHandoffPrefix(t, f.log, to.TreeID, prefix)
	host, _, client := f.open(t, log)
	if err := host.ResolveRootRun(t.Context(), localipc.ResolveRootRunParams{
		Workspace: f.work, TreeID: to.TreeID, BaseHeadSeq: int64(len(prefix)), State: failed, Confirmed: true,
	}); err != nil {
		t.Fatal(err)
	}
	got := handoffQueryRun(t, client, localipc.StartTurnResult{TreeID: to.TreeID, RunID: ack.RunID})
	if got.State != localipc.HandoffUnconfirmed || got.Reason != string(driver.HandoffUnconfirmed) {
		t.Fatalf("Native append classified as unsent: %+v", got)
	}
}

func TestHandoffCodexHistoryAfterDelivery(t *testing.T) {
	const reason = "handoff_history_unverified"
	f, c, l, peer := newSharedHandoff(t)
	to, v := leaveSharedCodex(t, f, c, l, peer)
	f.setBehavior(t, "resume-interleaved-gate")
	run := handoffStart(t, peer, "back", sharedConfirmation(to, v, "return"))
	waitCodexFixture(t, func() bool { return countMethod(f.methods(t), "thread/turns/list") == 4 })
	receipt := handoffQueryRun(t, peer, run)
	if _, err := c.SteerTurn(session.NewID(), localipc.SteerTurnParams{
		Workspace: f.work, TreeID: run.TreeID, RunID: run.RunID, StartSeq: v.BaseSeq + 1,
		BindingSeq: receipt.Effective.Seq, Input: "queued follow-up",
	}); err != nil {
		t.Fatal(err)
	}
	f.write(t, ".allow-verification", "go")
	handoffFinish(t, c, l, run, failed)
	f.setBehavior(t, "")
	previous := v.Target
	before := len(f.trace(t))
	for _, id := range []string{"immediate", "restarted"} {
		if id == "restarted" {
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			c, l, peer = f.open(t, f.log)
		}
		got := handoffQueryRun(t, peer, run)
		if got.State != localipc.HandoffApplied || got.Reason != reason || got.Effective.Selection != previous {
			t.Errorf("receipt state=%s reason=%q target=%+v", got.State, got.Reason, got.Effective)
		}
		steers, err := c.GetTurnSteers(t.Context(), localipc.GetTurnSteersParams{Workspace: f.work, TreeID: run.TreeID, RunID: run.RunID})
		if err != nil || len(steers.Items) != 1 || steers.Items[0].State != steerHeld || countMethod(f.methods(t), "turn/start") != 2 {
			t.Fatalf("steering was not held: %+v, %v", steers.Items, err)
		}
		direct := f.nativeParams("new question", &to.TreeID)
		handoffWireError(t, callWire(t, peer, id, "start_turn", direct), id, reason)
		direct.Driver, direct.Model = &to.Driver, &to.Model
		handoffWireError(t, callWire(t, peer, id+"-explicit", "start_turn", direct), id+"-explicit", reason)
		to.Context = contextQuestion("new question")
		v = sharedPreview(t, peer, to, "replace", reason)
		unconfirmed := sharedConfirmation(to, v, "new question")
		unconfirmed.Handoff.ConfirmNew = false
		_, err = c.StartTurn(unconfirmed)
		requireCode(t, err, localipc.CommandError(driver.InvalidHandoff))
		to.Context.Fresh = true
		handoffWireError(t, callWire(t, peer, id+"-fresh", localipc.PrepareHandoff, to), id+"-fresh", "invalid_shared_context")
		to.Context.Fresh = false
		if len(f.trace(t)) != before {
			t.Fatal("reopened the suspect thread or sent without confirmation")
		}
	}
	next := handoffStart(t, peer, "confirmed", sharedConfirmation(to, v, "new question"))
	handoffFinish(t, c, l, next, completed)
	fresh := handoffQueryRun(t, peer, next)
	if fresh.State != localipc.HandoffApplied || fresh.Target.BackendRef == v.Source.Selection.BackendRef || countMethod(f.methods(t), "thread/start") != 2 {
		t.Fatalf("replacement did not create a new thread: %+v", fresh)
	}
	ordinary := handoffStart(t, peer, "ordinary", f.nativeParams("continue", &to.TreeID))
	handoffFinish(t, c, l, ordinary, completed)
	got := f.officialHistory(t, fresh.Target)
	if len(got) != 2 || fresh.Import == nil || fresh.Import.Result == nil {
		t.Fatal("replacement could not continue or lost the product receipt")
	}
	_, wrapped, _ := strings.Cut(got[0], "\n")
	product, err := driver.NewHandoff(strings.TrimSuffix(wrapped, "\n\nCurrent request:\nnew question"))
	if err != nil || product.SHA256() != fresh.Import.Result.SHA256 || got[0] != product.UserMessage("new question") {
		t.Fatal("replacement changed the confirmed summary or its question")
	}
	// A receipt for the summary does not cover its underlying originals.
	checkNotebookFrame(t, got[1], "continue", "new question")
}

func TestHandoffCodexOrdinaryFailureStillContinues(t *testing.T) {
	for _, tc := range []struct{ behavior, state string }{{"failed", failed}, {"interrupted", cancelled}} {
		t.Run(tc.behavior, func(t *testing.T) {
			f, c, l, peer := newSharedHandoff(t)
			to, v := leaveSharedCodex(t, f, c, l, peer)
			f.setBehavior(t, tc.behavior)
			run := handoffStart(t, peer, "back", sharedConfirmation(to, v, "return"))
			handoffFinish(t, c, l, run, tc.state)
			if got := handoffQueryRun(t, peer, run); got.State != localipc.HandoffApplied || got.Reason != "" {
				t.Fatalf("ordinary outcome blocked the delivered binding: %+v", got)
			}
			f.setBehavior(t, "")
			next := handoffStart(t, peer, "ordinary", f.nativeParams("continue", &to.TreeID))
			handoffFinish(t, c, l, next, completed)
			history := f.officialHistory(t, v.Target)
			if len(history) != 3 || history[0] != "codex context" || history[1] != handoffMessage(v.Body, "return") {
				t.Fatal("did not continue the same binding")
			}
			checkNotebookFrame(t, history[2], "continue", "codex context", "return")
		})
	}
}
