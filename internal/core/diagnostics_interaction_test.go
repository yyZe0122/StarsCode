package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type interactionDiagnostic struct {
	op     diagnostics.Operation
	result diagnostics.Result
	ref    driver.ParentRef
}

func requireInteractionDiagnostics(t *testing.T, c *Core, want ...interactionDiagnostic) {
	t.Helper()
	synctest.Wait()
	data, err := os.ReadFile(filepath.Join(c.configDir, "platform", "v2", "logs", "diag-1.jsonl"))
	if err != nil || bytes.Contains(data, []byte("SENSITIVE")) || bytes.Contains(data, []byte("deny")) {
		t.Fatalf("missing or unredacted diagnostics: %v", err)
	}
	for line := range bytes.Lines(data) {
		e, err := diagnostics.DecodeLine(line)
		if err != nil {
			t.Fatal(err)
		}
		if e.Operation != diagnostics.InteractionRequest && e.Operation != diagnostics.InteractionAnswer {
			continue
		}
		if len(want) == 0 {
			t.Fatalf("extra %s at %d", e.Operation, e.Seq)
		}
		w := want[0]
		want = want[1:]
		fields := diagnostics.Fields{InstanceID: c.InstanceID(), TreeID: w.ref.TreeID, RunID: w.ref.RunID, TaskID: w.ref.TaskID}
		live, err := c.LogsLive(e.Seq)
		if err != nil || live.IngressDropped != 0 || live.Entry != e || e.Component != "core" ||
			e.Operation != w.op || e.Result != w.result || e.Fields != fields {
			t.Fatalf("diagnostic %d = %s/%s, want %s/%s with matching host IDs on disk and in memory: %v", e.Seq, e.Operation, e.Result, w.op, w.result, err)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing %d diagnostics starting with %s", len(want), want[0].op)
	}
}

func TestInteractionDiagnosticsIPC(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"test/model","provider":{"test":{"protocol":"openai-chat",
		"options":{"baseURL":"https://SENSITIVE-host.invalid","apiKey":"SENSITIVE-key"},"models":{"model":{}}}}}`)
	synctest.Test(t, func(t *testing.T) {
		log := session.NewMemoryTreeLog()
		c, l, d := startInteractionFixture(t, config, log)
		start, root := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir})
		peer := versionedPeer(t, l, 4, localipc.HumanInteractions)
		ref := root.opts.Tasks.Parent
		done := make(chan interactionOutcome, 1)
		go func() {
			decision, err := root.opts.Approve(root.ctx, driver.ApprovalRequest{Effects: driver.FileWrite, Summary: "SENSITIVE-approval"})
			done <- interactionOutcome{string(decision), err}
		}()
		request := interactionDiagnostic{diagnostics.InteractionRequest, diagnostics.OK, ref}
		requireInteractionDiagnostics(t, c, request)
		p := wantPending(t, c, ref, localipc.ApprovalKind)
		detail := resultWire[localipc.InteractionResult](t, callWire(t, peer, "get", localipc.GetInteraction, p), "get").Interaction
		if detail.Summary != "SENSITIVE-approval" || detail.RunID != start.RunID {
			t.Fatal("approval details changed")
		}
		requireCode(t, answerFixture(c, p, "SENSITIVE-invalid"), "invalid_decision")
		method, payload := answerParams(p, "deny")
		for range 2 {
			resultWire[localipc.Empty](t, callWire(t, peer, "receipt", method, payload), "receipt")
		}
		if out := <-done; out.value != "deny" || out.err != nil {
			t.Fatalf("denied approval was not delivered: %v", out.err)
		}
		requireCode(t, answerFixture(c, p, "deny"), errInteractionNotPending)

		child, finish := startHostedCall(t, root.ctx, root.opts.Tasks, taskSpec("ledger", driver.Agent))
		leaf := child.node.ParentRef
		_, err := child.opts.Ask(child.ctx, driver.Question{Question: "SENSITIVE-invalid", Options: []string{strings.Repeat("x", interactionOptionLimit+1)}})
		requireCode(t, err, "invalid_question")
		q := driver.Question{Question: "SENSITIVE-question", Options: []string{"SENSITIVE-option", "SENSITIVE-media"}}
		go func() {
			answer, err := child.opts.Ask(child.ctx, q)
			done <- interactionOutcome{answer, err}
		}()
		synctest.Wait()
		p = wantPending(t, c, leaf, localipc.QuestionKind)
		detail = resultWire[localipc.InteractionResult](t, callWire(t, peer, "ask", localipc.GetInteraction, p), "ask").Interaction
		if detail.Question != q.Question || !slices.Equal(detail.Options, q.Options) || len(detail.Lineage) != 2 {
			t.Fatal("question details changed")
		}
		wrong := p
		wrong.TaskID = strings.Repeat("a", 32)
		requireCode(t, answerFixture(c, wrong, "SENSITIVE-untrusted"), errInteractionNotPending)
		method, payload = answerParams(p, "SENSITIVE-answer")
		resultWire[localipc.Empty](t, callWire(t, peer, "answer", method, payload), "answer")
		if out := <-done; out.value != "SENSITIVE-answer" || out.err != nil {
			t.Fatalf("answer was not delivered: %v", out.err)
		}
		finish()
		root.finish <- struct{}{}
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams(start), completed)
		unmatched := interactionDiagnostic{diagnostics.InteractionAnswer, diagnostics.Failed, driver.ParentRef{}}
		requireInteractionDiagnostics(t, c, request,
			interactionDiagnostic{diagnostics.InteractionAnswer, diagnostics.Failed, ref},
			interactionDiagnostic{diagnostics.InteractionAnswer, diagnostics.OK, ref}, unmatched,
			interactionDiagnostic{diagnostics.InteractionRequest, diagnostics.Failed, leaf},
			interactionDiagnostic{diagnostics.InteractionRequest, diagnostics.OK, leaf}, unmatched,
			interactionDiagnostic{diagnostics.InteractionAnswer, diagnostics.OK, leaf})

		cold, _, _ := startInteractionFixture(t, configHome(t), log)
		requireStatus(t, cold, localipc.RunParams(start), completed)
		requireInteractionDiagnostics(t, cold)
	})
}

func TestInteractionDiagnosticsConfirmationFailure(t *testing.T) {
	for _, target := range []string{interactionRequested, interactionAnswered} {
		t.Run(target, func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
			synctest.Test(t, func(t *testing.T) {
				log := session.NewMemoryTreeLog()
				broken := errors.New("SENSITIVE-confirmation")
				hook := logHook{TreeLog: log, append: func(ctx context.Context, id string, seq int64, typ string, p json.RawMessage) (session.TreeEvent, error) {
					row, err := log.AppendEvent(ctx, id, seq, typ, p)
					if err == nil && typ == target {
						return row, session.ErrTreeCommitUnknown
					}
					return row, err
				}, confirm: func(context.Context, string, session.TreeEvent) (session.TreeEvent, error) {
					return session.TreeEvent{}, broken
				}}
				c, _, d := startInteractionFixture(t, config, hook)
				_, root := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir})
				ref := root.opts.Tasks.Parent
				out := make(chan interactionOutcome, 1)
				go func() { out <- makeInteraction(root.ctx, root.opts, localipc.QuestionKind) }()
				synctest.Wait()
				want := []interactionDiagnostic{{diagnostics.InteractionRequest, diagnostics.Failed, ref}}
				if target == interactionAnswered {
					p := wantPending(t, c, ref, localipc.QuestionKind)
					requireCode(t, answerFixture(c, p, "SENSITIVE-answer"), errStorage)
					want[0].result = diagnostics.OK
					want = append(want, interactionDiagnostic{diagnostics.InteractionAnswer, diagnostics.Failed, ref})
				}
				if got := <-out; got.value != "" || !errors.Is(got.err, errStorage) || !errors.Is(got.err, broken) {
					t.Fatalf("unconfirmed interaction lost the storage failure: %v", got.err)
				}
				requireInteractionDiagnostics(t, c, want...)
			})
		})
	}
}

func TestInteractionDiagnosticsAnswerDeadline(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		log := session.NewMemoryTreeLog()
		hook := logHook{TreeLog: log, append: func(ctx context.Context, id string, seq int64, typ string, p json.RawMessage) (session.TreeEvent, error) {
			if typ == interactionAnswered {
				<-ctx.Done()
			}
			return log.AppendEvent(ctx, id, seq, typ, p)
		}}
		c, l, d := startInteractionFixture(t, config, hook)
		start, root := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir, TimeoutMS: new(1000)})
		ref := root.opts.Tasks.Parent
		out := make(chan interactionOutcome, 1)
		go func() { out <- makeInteraction(root.ctx, root.opts, localipc.QuestionKind) }()
		synctest.Wait()
		peer := versionedPeer(t, l, 4, localipc.HumanInteractions)
		method, p := answerParams(wantPending(t, c, ref, localipc.QuestionKind), "SENSITIVE-late")
		if got := callWire(t, peer, "late", method, p); got != (localipc.Error{RequestID: "late", Code: string(errInteractionNotPending)}) {
			t.Fatalf("late answer receipt = %#v", got)
		}
		if got := <-out; got.value != "" || !errors.Is(got.err, context.DeadlineExceeded) {
			t.Fatalf("expired callback = %+v", got)
		}
		requireInteractionDiagnostics(t, c,
			interactionDiagnostic{diagnostics.InteractionRequest, diagnostics.OK, ref},
			interactionDiagnostic{diagnostics.InteractionAnswer, diagnostics.DeadlineExceeded, ref})
		requireStatus(t, c, localipc.RunParams(start), cancelled)
		if slices.Contains(eventKinds(readTree(t, log, start.TreeID)), interactionAnswered) {
			t.Fatal("expired answer was committed")
		}
	})
}
