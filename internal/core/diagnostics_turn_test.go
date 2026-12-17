package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type turnDiagnostic struct {
	op     diagnostics.Operation
	result diagnostics.Result
	run    localipc.StartTurnResult
}

func requireTurnDiagnostics(t *testing.T, c *Core, want ...turnDiagnostic) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(c.configDir, "platform", "v2", "logs", "diag-1.jsonl"))
	if err != nil || bytes.Contains(data, []byte("SENSITIVE")) {
		t.Fatalf("missing or unredacted diagnostics: %v", err)
	}
	var got []turnDiagnostic
	for line := range bytes.Lines(data) {
		e, err := diagnostics.DecodeLine(line)
		if err != nil {
			t.Fatal(err)
		}
		switch e.Operation {
		case diagnostics.TurnStart, diagnostics.TurnFinish, diagnostics.TreeCommit:
		default:
			continue
		}
		live, err := c.LogsLive(e.Seq)
		fields := diagnostics.Fields{InstanceID: c.InstanceID(), TreeID: e.TreeID, RunID: e.RunID, Failure: e.Failure}
		if e.Failure != nil && (!e.Failure.Valid() || e.Result == diagnostics.OK || e.Result == diagnostics.Cancelled) {
			t.Fatalf("unexpected turn failure: %+v", e.Failure)
		}
		if err != nil || live.IngressDropped != 0 || !reflect.DeepEqual(live.Entry, e) || e.Component != "core" || e.Fields != fields {
			t.Fatalf("unexpected stored or live diagnostic at %d: %v", e.Seq, err)
		}
		got = append(got, turnDiagnostic{e.Operation, e.Result, localipc.StartTurnResult{TreeID: e.TreeID, RunID: e.RunID}})
	}
	if !slices.Equal(got, want) {
		t.Fatalf("turn diagnostics = %+v, want %+v", got, want)
	}
}

func TestTurnDiagnosticsReceiptAndReplay(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeSelectionConfig(t, config, `{"model":"SENSITIVE-provider/model","provider":{"SENSITIVE-provider":{
		"protocol":"openai-chat","options":{"baseURL":"https://SENSITIVE-host.invalid","apiKey":"SENSITIVE-secret"},
		"models":{"model":{}}}}}`)
	synctest.Test(t, func(t *testing.T) {
		log, l := session.NewMemoryTreeLog(), newTestListener()
		hook := logHook{TreeLog: log, append: func(ctx context.Context, id string, seq int64, typ string, p json.RawMessage) (session.TreeEvent, error) {
			row, err := log.AppendEvent(ctx, id, seq, typ, p)
			if err == nil && typ == runStarted {
				return row, session.ErrTreeCommitUnknown
			}
			return row, err
		}}
		c := startTestCore(t, config, l, hook, memoryFactory)
		peer := connectTest(t, l)
		unknown := strings.Repeat("a", 32)
		p := localipc.StartTurnParams{Workspace: dir, Input: "SENSITIVE-input", SessionID: &unknown}
		for range 2 {
			if got := callWire(t, peer, "reject", "start_turn", p); !matchesCommandError(got, "reject", string(errNotFound)) {
				t.Fatalf("unexpected rejection: %+v", got)
			}
		}
		p.SessionID = nil
		start := func() localipc.StartTurnResult {
			return resultWire[localipc.StartTurnResult](t, callWire(t, peer, "accept", "start_turn", p), "accept")
		}
		run := start()
		synctest.Wait()
		if start() != run {
			t.Fatal("retry changed the receipt")
		}
		params := localipc.RunParams{TreeID: run.TreeID, RunID: run.RunID}
		requireStatus(t, c, params, completed)
		commit := turnDiagnostic{diagnostics.TreeCommit, diagnostics.OK, run}
		requireTurnDiagnostics(t, c,
			turnDiagnostic{diagnostics.TurnStart, diagnostics.Failed, localipc.StartTurnResult{}},
			commit, turnDiagnostic{diagnostics.TurnStart, diagnostics.OK, run}, commit, commit,
			turnDiagnostic{diagnostics.TurnFinish, diagnostics.OK, run})

		cold := startTestCore(t, configHome(t), newTestListener(), log, memoryFactory)
		requireStatus(t, cold, params, completed)
		requireTurnDiagnostics(t, cold)
	})
}

func TestTurnDiagnosticsTerminal(t *testing.T) {
	for _, result := range []diagnostics.Result{diagnostics.Failed, diagnostics.Cancelled, diagnostics.DeadlineExceeded} {
		t.Run(string(result), func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeCoreConfig(t, config, "https://SENSITIVE-host.invalid")
			synctest.Test(t, func(t *testing.T) {
				log := session.NewMemoryTreeLog()
				c := startTestCore(t, config, newTestListener(), log, func(_ context.Context, _, dir string, _ agent.OpenOptions) (workspaceEngine, error) {
					e := &testEngine{dir: dir, store: session.NewMemory()}
					e.run = func(ctx context.Context, _ driver.TurnRequest, opts driver.TurnOptions) (string, error) {
						opts.Emit(driver.Event{Type: "delta", Text: "SENSITIVE-output"})
						if result != diagnostics.Failed {
							<-ctx.Done()
						}
						return "", errors.New("SENSITIVE-driver-error")
					}
					return e, nil
				})
				p := localipc.StartTurnParams{Workspace: dir, Input: "SENSITIVE-input"}
				if result == diagnostics.DeadlineExceeded {
					p.TimeoutMS = new(1000)
				}
				run, err := c.StartTurn(p)
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				params := localipc.RunParams{TreeID: run.TreeID, RunID: run.RunID}
				switch result {
				case diagnostics.Cancelled:
					if err := c.CancelRun(params); err != nil {
						t.Fatal(err)
					}
				case diagnostics.DeadlineExceeded:
					time.Sleep(time.Second)
				}
				synctest.Wait()
				state := failed
				types := []string{runStarted, taskState, driverOutput}
				if result != diagnostics.Failed {
					state = cancelled
					types = append(types, taskCancel)
				}
				requireStatus(t, c, params, state)
				rows := readTree(t, log, run.TreeID)
				if !slices.Equal(eventKinds(rows), append(types, runFinished)) || !bytes.Contains(rows[2].Payload, []byte("SENSITIVE-output")) {
					t.Fatal("unexpected business replay")
				}
				commit := turnDiagnostic{diagnostics.TreeCommit, diagnostics.OK, run}
				want := []turnDiagnostic{commit, {diagnostics.TurnStart, diagnostics.OK, run}}
				for range rows[1:] {
					want = append(want, commit)
				}
				requireTurnDiagnostics(t, c, append(want, turnDiagnostic{diagnostics.TurnFinish, result, run})...)
			})
		})
	}
}

func TestTurnDiagnosticsCommitFailure(t *testing.T) {
	for _, fault := range []string{runStarted, taskState, runFinished} {
		t.Run(fault, func(t *testing.T) {
			config, dir := configHome(t), t.TempDir()
			writeCoreConfig(t, config, "https://SENSITIVE-host.invalid")
			synctest.Test(t, func(t *testing.T) {
				log := session.NewMemoryTreeLog()
				broken := errors.New("SENSITIVE-storage-error")
				var run localipc.StartTurnResult
				hook := logHook{TreeLog: log, append: func(ctx context.Context, id string, seq int64, typ string, p json.RawMessage) (session.TreeEvent, error) {
					if typ == runStarted {
						var row startRecord
						if err := json.Unmarshal(p, &row); err != nil {
							return session.TreeEvent{}, err
						}
						run = localipc.StartTurnResult{TreeID: id, RunID: row.RunID}
					}
					if typ == fault {
						return session.TreeEvent{}, broken
					}
					return log.AppendEvent(ctx, id, seq, typ, p)
				}}
				c := startTestCore(t, config, newTestListener(), hook, memoryFactory)
				receipt, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "SENSITIVE-input"})
				synctest.Wait()
				bad := turnDiagnostic{diagnostics.TreeCommit, diagnostics.Failed, run}
				var want []turnDiagnostic
				if fault == runStarted {
					if receipt != (localipc.StartTurnResult{}) {
						t.Fatalf("failed start returned %+v", receipt)
					}
					want = []turnDiagnostic{bad, {diagnostics.TurnStart, diagnostics.Failed, run}}
				} else {
					if err != nil || receipt != run {
						t.Fatalf("start = %+v, %v", receipt, err)
					}
					_, err = c.Status(localipc.RunParams{TreeID: run.TreeID, RunID: run.RunID})
					commit := turnDiagnostic{diagnostics.TreeCommit, diagnostics.OK, run}
					want = []turnDiagnostic{commit, {diagnostics.TurnStart, diagnostics.OK, run}}
					if fault == runFinished {
						want = append(want, commit)
					}
					want = append(want, bad, turnDiagnostic{diagnostics.TurnFinish, diagnostics.Failed, run})
				}
				if !errors.Is(err, errStorage) || !errors.Is(err, broken) {
					t.Fatalf("lost storage failure: %v", err)
				}
				requireTurnDiagnostics(t, c, want...)
			})
		})
	}
}

func TestTurnDiagnosticsUnavailable(t *testing.T) {
	config, dir := configHome(t), t.TempDir()
	writeCoreConfig(t, config, "https://SENSITIVE-host.invalid")
	synctest.Test(t, func(t *testing.T) {
		owner, err := diagnostics.OpenLog(config)
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Close(t.Context())
		log := session.NewMemoryTreeLog()
		c := startTestCore(t, config, newTestListener(), log, memoryFactory)
		if _, err := c.LogsLive(0); !errors.Is(err, errDiagnosticsUnavailable) {
			t.Fatalf("expected an unavailable writer, got %v", err)
		}
		run, err := c.StartTurn(localipc.StartTurnParams{Workspace: dir, Input: "SENSITIVE-input"})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams{TreeID: run.TreeID, RunID: run.RunID}, completed)
		if got := eventKinds(readTree(t, log, run.TreeID)); !slices.Equal(got, []string{runStarted, taskState, runFinished}) {
			t.Fatalf("unexpected committed events: %v", got)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	})
}
