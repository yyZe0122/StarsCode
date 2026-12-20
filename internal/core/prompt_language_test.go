package core

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func TestPromptLanguageConcurrentTurns(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "https://example.invalid", schedulerChat(2, 3, 12, 32))
	synctest.Test(t, func(t *testing.T) {
		c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
		first, zh, endZH := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, PromptLanguage: promptlang.ZH})
		_, en, endEN := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, PromptLanguage: promptlang.EN})
		if zh.lang != promptlang.ZH || en.lang != promptlang.EN {
			t.Fatalf("concurrent root languages %q, %q", zh.lang, en.lang)
		}
		spec := taskSpec(driver.NativeID, driver.Agent)
		child, endChild := startHostedCall(t, zh.ctx, zh.tasks, spec)
		sibling, endSibling := startHostedCall(t, en.ctx, en.tasks, spec)
		grandchild, endGrandchild := startHostedCall(t, child.ctx, child.opts.Tasks, spec)
		if child.opts.PromptLanguage != zh.lang || grandchild.opts.PromptLanguage != zh.lang || sibling.opts.PromptLanguage != en.lang {
			t.Fatal("descendants crossed the two windows' languages")
		}
		endGrandchild()
		endSibling()
		endChild()

		// Another window can supply steering input, but cannot change the
		// language of the automatically merged continuation.
		for _, id := range []string{"one", "two"} {
			_, err := c.SteerTurn(id, localipc.SteerTurnParams{
				Workspace: dir, TreeID: first.TreeID, RunID: first.RunID, Input: id,
				StartSeq: zh.tasks.Parent.Seq, BindingSeq: zh.tasks.Parent.Seq,
				Grants: localipc.StartTurnParams{PromptLanguage: en.lang},
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		endZH()
		synctest.Wait()
		select {
		case next := <-calls:
			next.finish <- nil
			if next.lang != zh.lang || next.request.Input != "one\n\ntwo" {
				t.Fatalf("automatic continuation language %q, input %q", next.lang, next.request.Input)
			}
		default:
			t.Fatal("missing automatic continuation")
		}
		endEN()
		synctest.Wait()
		for _, lang := range []promptlang.Language{promptlang.EN, ""} {
			_, manual, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{
				Workspace: dir, SessionID: &first.TreeID, PromptLanguage: lang,
			})
			if manual.lang != lang {
				t.Fatalf("manual continuation language %q, want %q", manual.lang, lang)
			}
			finish()
			synctest.Wait()
		}
	})
}

func TestPromptLanguageCandidateRetries(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeSelectionConfig(t, config, fmt.Sprintf(`{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":"https://example.invalid"},"models":{"model":{},"backup":{}}}},"chat":%s,"mcp":{"enabled":false}}`, schedulerChat(2, 3, 12, 32)))
	profile := func(kind agentprofile.Kind) driver.ProfileRef {
		p := treeProfileTemplate(kind, "")
		p.Binding = agentprofile.Binding{Driver: driver.NativeID, Model: "test/model"}
		p.Fallbacks = []agentprofile.Binding{{Driver: driver.NativeID, Model: "test/backup"}}
		return writeRootProfile(t, config, p)
	}
	star, planet := profile(agentprofile.Star), profile(agentprofile.Planet)
	synctest.Test(t, func(t *testing.T) {
		c, _, calls := startTaskTreeCore(t, config, memorySQLite(t), session.NewMemory())
		run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "start", ProfileRef: &star, PromptLanguage: promptlang.ZH})
		if err != nil {
			t.Fatal(err)
		}
		initial := <-calls
		_, other, finish := startTaskTreeRun(t, c, calls, localipc.StartTurnParams{Workspace: dir, PromptLanguage: promptlang.EN})
		initial.finish <- driver.CandidateRateLimited
		synctest.Wait()
		if len(calls) != 1 {
			t.Fatal("missing root candidate retry")
		}
		second := <-calls
		defer close(second.finish)
		if initial.lang != promptlang.ZH || second.lang != initial.lang || other.lang != promptlang.EN {
			t.Fatal("root retry did not keep its own language")
		}
		attempts := 0
		work := driver.TaskWork{Spec: NodeSpec{ProfileRef: &planet}, Prompt: "child",
			Run: func(_ context.Context, _ AdmittedNode, opts driver.TurnOptions) (string, error) {
				attempts++
				if !opts.Candidate || opts.PromptLanguage != initial.lang {
					t.Error("child candidate did not inherit root language")
				}
				if _, err := opts.TaskStarted(opts.TaskRules.Summary()); err != nil {
					return "", err
				}
				if attempts == 1 {
					return "", driver.CandidateRateLimited
				}
				return "done", nil
			}}
		out, err := second.tasks.Dispatch(second.ctx, []driver.TaskWork{work})
		if err != nil || len(out) != 1 || out[0].Err != nil || attempts != 2 {
			t.Fatalf("child attempts %d, result %+v, %v", attempts, out, err)
		}
		second.finish <- nil
		finish()
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams(run), completed)
		p := localipc.TurnUsageParams{Workspace: dir, TreeID: run.TreeID, RunID: run.RunID, HeadSeq: taskTreeView(t, c, run.TreeID).Seq}
		got, err := c.TurnUsage(t.Context(), p)
		rows := got.TurnUsage.Rows
		if err != nil || len(rows) != 4 || got.TurnUsage.Selection.ModelRef != "test/backup" || got.TurnUsage.Summary.Calls != 0 ||
			rows[0].AdmissionSeq != rows[1].AdmissionSeq || rows[2].AdmissionSeq != rows[3].AdmissionSeq {
			t.Fatalf("candidate attempts without calls: %+v %v", got, err)
		}
		checkSessionModel(t, c, p, "test/backup")
		var after int64
		for i, row := range rows {
			rules := queryRules(t, c, run, after)
			if len(rules) != 1 || rules[0].TaskID != row.TaskID || rules[0].StartSeq != row.StartSeq || row.StartSeq <= after ||
				row.Call != nil || row.FirstCallSeq != 0 {
				t.Fatalf("candidate %d: %+v, rules %+v", i, row, rules)
			}
			after = row.StartSeq
		}
		p.HeadSeq = rows[0].StartSeq
		if first, err := c.TurnUsage(t.Context(), p); err != nil || first.TurnUsage.Selection.ModelRef != "test/model" || first.TurnUsage.State != running || len(first.TurnUsage.Rows) != 1 {
			t.Fatalf("later candidate leaked into first attempt: %+v %v", first, err)
		}
	})
}

func TestPromptLanguageCodexRegistrationAcrossRestart(t *testing.T) {
	f, c, l, peer := newSharedHandoff(t)
	seed := f.nativeParams("original", nil)
	seed.Driver, seed.Model, seed.PromptLanguage = new(codex.ID), new("work/vendor/model"), promptlang.ZH
	first := handoffStart(t, peer, "first", seed)
	handoffFinish(t, c, l, first, completed)
	tree := c.tree(first.TreeID)
	defer c.releaseTree(tree)
	original := tree.state.selection
	bound := tree.state.rootBackends[identityOf(original)]
	if bound.registrationLanguage != promptlang.ZH || bound.toolsSHA256 == "" {
		t.Fatal("missing original registration")
	}
	check := func(s *treeState) {
		t.Helper()
		b := s.rootBackends[identityOf(original)]
		if s.selection != original || s.promptLanguage != promptlang.EN || b.registrationLanguage != promptlang.ZH || b.toolsSHA256 != bound.toolsSHA256 {
			t.Fatal("continued turn changed the original thread, registration language or digest")
		}
	}
	continuation := f.nativeParams("follow up", &first.TreeID)
	continuation.PromptLanguage = promptlang.EN
	second := handoffStart(t, peer, "second", continuation)
	handoffFinish(t, c, l, second, completed)
	check(tree.state)
	switchTo := func(id, backend, model, action string) {
		t.Helper()
		p := f.switchParams(first.TreeID, backend, model, nil)
		p.Context, p.PromptLanguage = contextQuestion(id), promptlang.EN
		start := sharedConfirmation(p, sharedPreview(t, peer, p, action, ""), id)
		start.PromptLanguage = p.PromptLanguage
		handoffFinish(t, c, l, handoffStart(t, peer, id, start), completed)
	}
	switchTo("away", driver.NativeID, "test/vendor/native", "open")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, l, _ = f.open(t, f.log)
	peer = sharedHandoffPeer(t, l)
	switchTo("return", codex.ID, *seed.Model, "resume")
	cold := c.tree(first.TreeID)
	defer c.releaseTree(cold)
	check(cold.state)
	if methods := f.methods(t); countMethod(methods, "thread/start") != 1 || countMethod(methods, "thread/resume") != 2 {
		t.Fatalf("unexpected Codex thread lifecycle: %v", methods)
	}
}
