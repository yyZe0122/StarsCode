package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const recallBody = `{"items":[{"ref":"1:1:1","excerpt":"private page"}]}`

func TestNativeRecallReadOnlyAndRootOnly(t *testing.T) {
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{}))
	var count int
	recall := func(context.Context, driver.RecallArgs) (driver.RecallResult, error) {
		count++
		return driver.RecallResult{JSON: recallBody, Received: func() error { t.Error("registry confirmed before append"); return nil }}, nil
	}
	opts := RunOptions{RecallContext: recall}
	none := driver.Permission(0)
	env := tools.Env{ReadOnly: true, Permission: &none}
	check := func(s session.Session, opts RunOptions, env tools.Env, want bool) {
		t.Helper()
		registry := e.registry(s, opts, nil, nil)
		var listed bool
		for _, d := range registry.Definitions(env) {
			if d.Name == "recall_context" {
				listed = true
				if d.Description != driver.RecallDescription || string(d.InputSchema) != driver.RecallSchema {
					t.Error("wrong tool definition")
				}
			}
		}
		result, err := registry.Execute(t.Context(), env, "recall_context", []byte(`{"keyword":"x"}`))
		if listed != want || (err == nil) != want || want && (result.Text != recallBody || result.Recall == nil) {
			t.Fatalf("listed=%v, err=%v, want=%v", listed, err, want)
		}
	}
	check(s, opts, env, true)
	check(s, RunOptions{}, env, false)
	check(s, RunOptions{RecallContext: recall, Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "child"}}}, env, false)
	check(s, RunOptions{RecallContext: recall, Tasks: driver.TaskHooks{WorkflowStar: true}}, env, false)
	check(s, RunOptions{RecallContext: recall, WorkflowPlanet: true}, env, false)
	check(s, RunOptions{RecallContext: recall, WriteImage: func(context.Context, []byte) (providerapi.MediaRef, error) { return providerapi.MediaRef{}, nil }}, env, false)
	env.Child = true
	check(s, opts, env, false)
	s.ParentID = "parent"
	env.Child = false
	check(s, opts, env, false)
	if count != 1 {
		t.Fatal("unexpected recall", count)
	}
}

func TestNativeRecallLeasePairingAndPrivacy(t *testing.T) {
	for _, mode := range []string{"success", "unregistered", "duplicate", "blank", "append failed", "cancelled", "receipt failed", "oversize"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var requests, reads, received, events int
			calls := []providerapi.ToolCall{
				{ID: "first", Name: "recall_context", Arguments: `{"keyword":"private query"}`},
				{ID: "second", Name: "recall_context", Arguments: `{"ref":"2:2:1"}`},
				{ID: "bad", Name: "recall_context", Arguments: `{"private invalid field":"bad"}`},
				{ID: "long", Name: "mcp__starscode__recall_context", Arguments: `{"keyword":"private query"}`},
			}
			if mode == "duplicate" {
				calls[1].ID = calls[0].ID
			}
			if mode == "blank" {
				calls[0].ID = " "
			}
			e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				requests++
				if requests == 1 {
					return respond(h, "", calls...)
				}
				results := req.Messages[len(req.Messages)-len(calls):]
				for i, msg := range results {
					if msg.Role != providerapi.RoleTool || msg.ToolCallID != calls[i].ID {
						t.Fatal("mispaired tool message", i)
					}
					if mode == "success" && i == 0 {
						if msg.Content != recallBody || received != 1 {
							t.Error("missing full private result or late receipt")
						}
					} else if strings.Contains(msg.Content, "private") || !strings.Contains(msg.Content, "error") {
						t.Error("unredacted tool failure", i)
					}
				}
				return respond(h, "done")
			}}))
			appendResult := e.appendResult
			e.appendResult = func(ctx context.Context, id, token string, msg providerapi.Message, usage providerapi.Usage) (int64, error) {
				if msg.Role == providerapi.RoleTool && msg.ToolCallID == "first" {
					if mode == "append failed" {
						return 0, errors.New("private append error")
					}
					n, err := appendResult(ctx, id, token, msg, usage)
					if mode == "cancelled" {
						cancel()
					}
					return n, err
				}
				return appendResult(ctx, id, token, msg, usage)
			}
			opts := RunOptions{Emit: func(ev Event) {
				if strings.HasPrefix(ev.Type, "tool_") {
					events++
					if ev.Text != "" || ev.ToolEvidence != nil {
						t.Error("public recall event contains text or evidence")
					}
				}
			}, RecallContext: func(_ context.Context, a driver.RecallArgs) (driver.RecallResult, error) {
				reads++
				if a.Ref != "" {
					return driver.RecallResult{}, errors.New("private callback failure")
				}
				body := recallBody
				if mode == "oversize" {
					body += strings.Repeat(" ", 10001)
				}
				return driver.RecallResult{JSON: body, Received: func() error {
					received++
					records := sessionRecords(t, e, s.ID)
					last := records[len(records)-1].Message
					if last.ToolCallID != "first" || last.Content != recallBody {
						t.Error("receipt before matching leased append")
					}
					if mode == "receipt failed" {
						return errors.New("private receipt error")
					}
					return nil
				}}, nil
			}}
			if mode == "unregistered" {
				opts.RecallContext = nil
			}
			_, err := e.Run(ctx, s.ID, "start", opts)
			if err != nil && strings.Contains(err.Error(), "private") {
				t.Error("private error reached host")
			}
			if (mode == "success" || mode == "receipt failed") != (received == 1) || received > 1 {
				t.Error("unexpected receipt count", received)
			}
			switch mode {
			case "success", "unregistered", "oversize":
				if err != nil || requests != 2 || events != 2*len(calls) || mode == "unregistered" && reads != 0 || mode != "unregistered" && reads != 2 {
					t.Fatalf("requests=%d events=%d reads=%d err=%v", requests, events, reads, err)
				}
			case "duplicate", "blank":
				if err == nil || reads != 0 || events != 0 {
					t.Fatal("invalid ID dispatched")
				}
			default:
				if err == nil || requests != 1 || reads != 1 {
					t.Fatal("failed receipt advanced turn", requests, reads, err)
				}
			}
		})
	}
}

func TestNativeRecallRegistryBound(t *testing.T) {
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{}))
	r := e.registry(s, RunOptions{RecallContext: func(context.Context, driver.RecallArgs) (driver.RecallResult, error) {
		return driver.RecallResult{JSON: recallBody}, nil
	}}, nil, nil)
	r.MaxOutput = len(recallBody) - 1
	if result, err := r.Execute(t.Context(), tools.Env{}, "recall_context", json.RawMessage(`{"keyword":"x"}`)); err == nil || result != (tools.Result{}) {
		t.Fatal("truncated recall escaped the registry")
	}
}

func TestNativeRecallLateSaveDoesNotConfirm(t *testing.T) {
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{}))
	r := e.registry(s, RunOptions{RecallContext: func(context.Context, driver.RecallArgs) (driver.RecallResult, error) {
		return driver.RecallResult{JSON: recallBody, Received: func() error { t.Error("late receipt"); return nil }}, nil
	}}, nil, nil)
	synctest.Test(t, func(t *testing.T) {
		result, err := r.Execute(t.Context(), tools.Env{}, "recall_context", []byte(`{"keyword":"x"}`))
		if err != nil || result.Recall == nil || result.Recall.Received == nil {
			t.Fatal("missing pending receipt", err)
		}
		time.Sleep(r.Timeout)
		if err := result.Recall.Received(); err != nil {
			t.Fatal(err)
		}
	})
}
