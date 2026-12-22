package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/contextpack"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func notebookRoot() RunOptions {
	return RunOptions{PermissionTier: driver.TierPlan, Tasks: driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}},
		Notebook: func(context.Context, driver.NotebookArgs) (driver.NotebookResult, error) {
			return driver.NotebookResult{JSON: `{"ok":true}`}, nil
		}}
}

func TestNotebookRegistryWorkspacePlan(t *testing.T) {
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{}))
	opts := notebookRoot()
	none := driver.Permission(0)
	env := tools.Env{Permission: &none, ReadOnly: true}
	const write = `{"action":"write","section":"data","expected_version":0,"text":"x"}`
	const ack = `{"action":"ack_requirements","through_seq":"1"}`
	check := func(want bool) {
		t.Helper()
		r := e.registry(s, opts, nil, nil)
		listed := slices.ContainsFunc(r.Definitions(env), func(d providerapi.ToolDefinition) bool { return d.Name == "task_notebook" })
		_, err := r.Execute(t.Context(), env, "task_notebook", []byte(write))
		if listed != want || (err == nil) != want {
			t.Fatal(listed, err, want)
		}
		if _, err := r.Execute(t.Context(), env, "task_notebook", []byte(ack)); (err == nil) != (want && opts.Tasks.WorkflowStar) {
			t.Fatal("ack scope", err)
		}
		if _, err := r.Execute(t.Context(), env, "write", []byte(`{"path":"a","content":"secret"}`)); err == nil {
			t.Fatal("workspace write admitted")
		}
	}
	check(true)
	opts.Tasks.WorkflowStar = true
	check(true)
	opts.Tasks.WorkflowStar = false
	env.Child = true
	check(false)
	env.Child = false
	opts.WorkflowPlanet = true
	check(false)
	opts.WorkflowPlanet = false
	opts.Candidate = true
	check(false)
	opts.Candidate = false
	opts.Tasks.Parent.TaskID = "child"
	check(false)
	opts = notebookRoot()
	ask, err := tools.ParsePermissionRules(tools.PermissionRules{Ask: []string{"task_notebook"}})
	if err != nil || ask.AllowsNotebookContext() {
		t.Fatal("automatic recovery bypassed approval", err)
	}
	rules, err := tools.ParsePermissionRules(tools.PermissionRules{Deny: []string{"task_notebook"}})
	if err != nil || rules.AllowsNotebookContext() {
		t.Fatal("permission restriction", err)
	}
	env.PermissionRules = rules
	check(false)
	env.PermissionRules = nil
	r := e.registry(s, opts, nil, nil)
	r.MaxOutput = 3
	if out, err := r.Execute(t.Context(), env, "task_notebook", []byte(write)); err == nil || out != (tools.Result{}) {
		t.Fatal("partial page returned")
	}
}

func TestNotebookProfileFirstRefusal(t *testing.T) {
	for _, mode := range []string{"accepted", "first refusal", "after tool", "empty budget", "missing profile", "wrong session"} {
		t.Run(mode, func(t *testing.T) {
			var streams, received, called int
			const page = `{"requirements":[]}`
			e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				streams++
				if !req.SingleAttempt || !slices.ContainsFunc(req.Tools, func(d providerapi.ToolDefinition) bool { return d.Name == "task_notebook" }) ||
					!slices.ContainsFunc(req.Messages, func(m providerapi.Message) bool {
						return m.Role == providerapi.RoleUser && strings.Contains(m.Content, "private context")
					}) {
					t.Fatal("profile did not receive its scoped notebook")
				}
				if mode == "first refusal" || mode == "after tool" && streams == 2 {
					return &providerapi.ProviderError{StatusCode: 429, Kind: providerapi.ErrorRateLimited, Rejection: providerapi.RejectedRateLimit}
				}
				if streams == 1 {
					return respond(h, "", providerapi.ToolCall{ID: "one", Name: "task_notebook", Arguments: `{"action":"read","section":"requirements"}`})
				}
				if req.Messages[len(req.Messages)-1].Content != page || received != 0 {
					t.Fatal("page missing or already confirmed")
				}
				return respond(h, "done")
			}}))
			opts := notebookRoot()
			opts.Candidate = true
			opts.CandidateRootBudget = &driver.TaskBudget{Duration: time.Minute, LimitedSteps: true, Steps: 2}
			opts.Selection = &driver.Selection{Driver: driver.NativeID, BackendRef: s.ID, Model: s.Model, Mode: driver.Agent, Role: driver.RoleGeneral}
			rules := driver.NewRuleBundle("", driver.RuleSummary{Sources: []driver.RuleSource{{Level: driver.ProfileRules, ProfileRef: &driver.ProfileRef{}}}})
			opts.Rules = &rules
			opts.NotebookContext = func(context.Context, int) (string, error) { return "private context", nil }
			opts.Notebook = func(context.Context, driver.NotebookArgs) (driver.NotebookResult, error) {
				called++
				return driver.NotebookResult{JSON: page, Received: func() error { received++; return nil }}, nil
			}
			switch mode {
			case "empty budget":
				opts.CandidateRootBudget.Steps = 0
			case "missing profile":
				opts.Rules = &driver.RuleBundle{}
			case "wrong session":
				opts.Selection.BackendRef = "other"
			}
			text, err := e.Run(t.Context(), s.ID, "question", opts)
			records := sessionRecords(t, e, s.ID)
			switch mode {
			case "accepted":
				if err != nil || text != "done" || streams != 2 || called != 1 || received != 1 || records[0].Message.Content != "question" {
					t.Fatal(text, err, streams, called, received)
				}
			case "first refusal":
				if driver.CandidateRejectionReason(err) != "rate_limited" || streams != 1 || called != 0 || len(records) != 0 {
					t.Fatal("lost first refusal", err, streams, called, len(records))
				}
			case "after tool":
				if err == nil || driver.CandidateRejectionReason(err) != "" || streams != 2 || called != 1 || received != 0 || len(records) == 0 {
					t.Fatal("late failure allowed a candidate switch or receipt", err, streams, called, received)
				}
			default:
				if err == nil || mode == "empty budget" && err != driver.TaskBudgetExceeded || streams != 0 || len(records) != 0 {
					t.Fatal("invalid attempt started", err, streams)
				}
			}
		})
	}
}

func TestNotebookPendingNativeCompaction(t *testing.T) {
	for _, mode := range []string{"preventive", "overflow", "workflow", "too large", "too large with steer"} {
		t.Run(mode, func(t *testing.T) {
			input := "keep this exact request"
			past := strings.Repeat("old ", 6400)
			if mode == "overflow" {
				past = "short history"
			} else if mode == "workflow" {
				input = `{"goal":"keep this exact request","state_seq":"1"}`
			} else if strings.HasPrefix(mode, "too large") {
				input = strings.Repeat(input, 2048)
			}
			streams, compacts := 0, 0
			provider := nativeCompactionProvider{Provider: runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				streams++
				seen := 0
				for _, msg := range req.Messages {
					seen += strings.Count(msg.Content, input)
				}
				if seen != 1 || req.Messages[len(req.Messages)-1].Content != input {
					t.Fatal("missing, duplicated or changed pending request")
				}
				if mode == "overflow" && streams == 1 {
					return errors.New("context_length_exceeded")
				}
				if req.Messages[2].Replay == nil {
					t.Fatal("missing canonical replay")
				}
				return respond(h, "done")
			}}, compact: func(_ context.Context, req providerapi.CompletionRequest, _ string) (*providerapi.Replay, error) {
				compacts++
				if len(req.Messages) != 2 || req.Messages[0].Content != past || req.Messages[1].Content != "previous answer" {
					t.Fatal("compaction consumed pending input")
				}
				return oldCompactionReplay(), nil
			}}
			e, s := newMemoryTestEngine(t, nativeCompactionBinding(provider))
			e.Config.Compaction, e.Config.MaxIterations = nil, 3
			appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleUser, Content: past})
			through := appendTestMessage(t, e, s.ID, providerapi.Message{Role: providerapi.RoleAssistant, Content: "previous answer"})
			opts := notebookRoot()
			opts.Tasks.WorkflowStar = mode == "workflow"
			if mode == "too large with steer" {
				inbox := make(chan string, 1)
				inbox <- "additional request"
				opts.Inbox = inbox
			}
			opts.NotebookContext = func(ctx context.Context, _ int) (string, error) {
				if !driver.NotebookInputPresent(ctx, input, true) {
					t.Fatal("missing input in the packed view")
				}
				return "private notes", nil
			}
			answer, err := e.Run(t.Context(), s.ID, input, opts)
			if strings.HasPrefix(mode, "too large") {
				if err == nil || !strings.Contains(err.Error(), "current turn exceeds") || streams != 0 {
					t.Fatal("sent incomplete input", err)
				}
			} else if err != nil || answer != "done" {
				t.Fatal(answer, err)
			}
			rows := sessionRecords(t, e, s.ID)
			if compacts != 1 || readCompactionSession(t, e, s.ID).SummaryThrough != through || len(rows) < 3 ||
				rows[2].Message.Content != input || (len(rows) == 3) != (mode == "too large") || len(rows) > 4 {
				t.Fatal("changed input archive or wrong summary anchor", compacts, len(rows))
			}
		})
	}
}

func TestNotebookPrivateReplayAndOverflow(t *testing.T) {
	const user = "current question"
	const args = `{"action":"write","section":"notes","expected_version":0,"text":"private argument"}`
	const page = `{"text":"private result"}`
	var streams, compacts, renders, calls, received int
	provider := nativeCompactionProvider{Provider: runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		streams++
		var notes int
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "private context") {
				notes++
				if m.Role != providerapi.RoleUser || !strings.Contains(m.Content, fmt.Sprintf("private context %d", streams)) {
					t.Fatal("wrong notebook placement or version")
				}
			}
		}
		if streams <= 3 && notes != 1 {
			t.Fatal("wrong recovery count", streams, notes)
		}
		switch streams {
		case 1:
			if req.Messages[len(req.Messages)-1].Content != user {
				t.Fatal("user content changed")
			}
			return providerapi.EmitResponse(providerapi.CompletionResponse{Outcome: providerapi.CompletionComplete, FinishReason: "stop",
				ToolCalls: []providerapi.ToolCall{{ID: "one", Name: "task_notebook", Arguments: args}},
				Replay:    &providerapi.Replay{Provider: "test/openai-responses", Model: "model", Data: json.RawMessage(`[{"type":"function_call","name":"task_notebook","arguments":"private argument"}]`)}}, h)
		case 2, 3:
			assistant, result := req.Messages[len(req.Messages)-2], req.Messages[len(req.Messages)-1]
			if assistant.Replay == nil || assistant.ToolCalls[0].Arguments != args || result.Role != providerapi.RoleTool || result.ToolCallID != "one" || result.Content != page || received != 0 {
				t.Fatal("tool pairing or premature receipt", streams)
			}
			if streams == 2 {
				return errors.New("context_length_exceeded")
			}
			if compacts != 1 || req.Messages[2].Replay == nil {
				t.Fatal("no rebuilt request")
			}
		case 4:
			data, _ := json.Marshal(req.Messages)
			if strings.Contains(string(data), "private ") {
				t.Fatal("notebook leaked to later invocation")
			}
		}
		return respond(h, "done")
	}}, compact: func(_ context.Context, req providerapi.CompletionRequest, _ string) (*providerapi.Replay, error) {
		compacts++
		data, _ := json.Marshal(req.Messages)
		if strings.Contains(string(data), "private ") || len(req.Tools) > 0 {
			t.Fatal("private data or tools reached compaction")
		}
		return oldCompactionReplay(), nil
	}}
	e, s := newMemoryTestEngine(t, nativeCompactionBinding(provider))
	e.Config.Compaction, e.Config.MaxIterations = nil, 8
	opts := notebookRoot()
	opts.NotebookContext = func(context.Context, int) (string, error) {
		renders++
		return fmt.Sprintf("private context %d", renders), nil
	}
	opts.Notebook = func(_ context.Context, a driver.NotebookArgs) (driver.NotebookResult, error) {
		calls++
		if a.Text != "private argument" || a.ExpectedVersion != 0 {
			t.Fatal("request changed")
		}
		return driver.NotebookResult{JSON: page, Received: func() error { received++; return nil }}, nil
	}
	opts.Emit = func(ev Event) {
		if ev.ToolEvidence != nil || strings.Contains(ev.Text, "private ") {
			t.Fatal("private payload in event")
		}
	}
	if answer, err := e.Run(t.Context(), s.ID, user, opts); err != nil || answer != "done" || calls != 1 || received != 1 || streams != 3 || renders != 3 {
		t.Fatal(answer, err, calls, received, streams, renders)
	}
	data, _ := json.Marshal(sessionRecords(t, e, s.ID))
	if strings.Contains(string(data), "private ") || !strings.Contains(string(data), user) {
		t.Fatal("bad durable history")
	}
	if _, err := e.Run(t.Context(), s.ID, "later", RunOptions{}); err != nil || streams != 4 {
		t.Fatal(err)
	}
}

func TestNotebookRestoreBoundAndHandoff(t *testing.T) {
	opts := notebookRoot()
	var renders int
	opts.NotebookContext = func(_ context.Context, limit int) (string, error) {
		renders++
		return strings.Repeat("行", limit/3), nil
	}
	messages := []providerapi.Message{{Role: providerapi.RoleSystem, Content: "rules"}, {Role: providerapi.RoleUser, Content: "user"}}
	for _, extra := range []int64{0, 180, 10000} {
		packed := contextpack.PackResult{Messages: slices.Clone(messages), EstimateTokens: contextpack.EstimateMessages(messages)}
		window := contextpack.Budget{Known: true, Tokens: packed.EstimateTokens + extra}
		if err := opts.restoreNotebook(t.Context(), &packed, window); err != nil || packed.EstimateTokens > window.Tokens ||
			packed.EstimateTokens != contextpack.EstimateMessages(packed.Messages) || packed.Messages[0].Content != "rules" || packed.Messages[len(packed.Messages)-1].Content != "user" ||
			(len(packed.Messages) == 3) != (extra != 0) || len(packed.Messages[1].Content) > driver.MaxNotebookContextBytes {
			t.Fatal("budget", err, extra, packed.EstimateTokens)
		}
	}
	before := renders
	handoff, _ := driver.NewHandoff("approved")
	opts.Handoff = &handoff
	accepted := false
	opts.HandoffApplied = func(hash string) error { accepted = hash == handoff.SHA256(); return nil }
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		if req.Messages[len(req.Messages)-1].Content != handoff.UserMessage("user") || !accepted || renders != before {
			t.Fatal("unapproved handoff material")
		}
		return respond(h, "done")
	}}))
	if _, err := e.Run(t.Context(), s.ID, "user", opts); err != nil {
		t.Fatal(err)
	}
}
