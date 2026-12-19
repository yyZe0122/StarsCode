package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/version"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func promptTestRules(t *testing.T, config, workspace string, selected driver.Selection, prompt *string) driver.RuleBundle {
	t.Helper()
	var rules driver.RuleBundle
	var err error
	if prompt == nil {
		rules, err = providerconfig.ResolveRules(config, workspace, selected)
	} else {
		ref := driver.ProfileRef{Scope: driver.WorkspaceScope, ProfileID: "review", Revision: strings.Repeat("a", 64)}
		rules, err = providerconfig.ResolveRulesWithProfile(config, workspace, selected, ref, *prompt, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func TestRunProfileSystemMessages(t *testing.T) {
	const project = providerconfig.AgentsPreamble + "\n\n### project\n"
	const instructions = " Complete the user's task. Treat tool errors as observations and correct your next step."
	full := strings.Repeat("界🙂", 16_000)
	for _, test := range []struct {
		name    string
		prompt  *string
		project string
		want    string
	}{
		{"unbound with profile heading", nil, "### profile\nReview.", project + "### profile\nReview."},
		{"bound", new("审查🌟"), "Local.", providerconfig.AgentsPreamble + providerconfig.ProfilePreambleSuffix + "\n\n### profile\n审查🌟\n\n### project\nLocal."},
		{"empty", new(""), "", ""},
		{"cleared", new("<!-- starscode:block a -->\nReview.\n<!-- starscode:end -->"), "<!-- starscode:block a -->\n<!-- starscode:end -->", ""},
		{"out of budget", new("Review."), full, project + full},
	} {
		t.Run(test.name, func(t *testing.T) {
			var messages []providerapi.Message
			var receipts []string
			e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				if test.want != "" && len(receipts) != 1 {
					t.Error("inference started without a single confirmed receipt")
				}
				messages = req.Messages
				return respond(h, "done")
			}}))
			e.Config.Task, e.Config.Skills = nil, nil
			writePromptSkill(t, filepath.Join(e.ConfigDir, "skills"), "inspect", "Inspect changes", "Skill body")
			if test.project != "" {
				writePromptFixture(t, filepath.Join(s.Workspace, ".starscode", "AGENTS.md"), test.project)
			}
			selected := driver.Selection{Driver: driver.NativeID, Model: s.Model, Role: "reviewer", Mode: driver.Plan, Permission: driver.Task}
			rules := promptTestRules(t, e.ConfigDir, s.Workspace, selected, test.prompt)
			identity := "You are StarsCode " + version.Version + "."
			if test.prompt == nil {
				identity = "You are StarsCode " + version.Version + ", a local coding agent."
			}
			_, err := e.Run(t.Context(), s.ID, "start", RunOptions{
				Selection: &selected, Rules: &rules,
				RulesApplied: func(hash string) error { receipts = append(receipts, hash); return nil },
			})
			if err != nil || len(messages) != 3 || messages[0].Role != providerapi.RoleSystem || messages[1].Role != providerapi.RoleSystem {
				t.Fatalf("Run: %v, %d messages", err, len(messages))
			}
			body, prefix := strings.CutPrefix(messages[0].Content, identity+instructions)
			body, suffix := strings.CutSuffix(body, skillPromptHeading+"inspect: Inspect changes\n")
			if !prefix || !suffix || body != rulesSection(test.want) {
				t.Fatalf("unexpected identity, rules or skill order: %.250q", messages[0].Content)
			}
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimPrefix(body, "\n\n"))))
			var wantReceipts []string
			if test.want != "" {
				wantReceipts = []string{digest}
			}
			if rules.SHA256() != digest || rules.Summary().Bytes != len(test.want) || !slices.Equal(receipts, wantReceipts) {
				t.Fatalf("captured hash %s, summary %+v, receipts %v", digest, rules.Summary(), receipts)
			}
			for _, part := range []string{"Role: reviewer.", "Plan mode is read-only.", driver.TaskGuidance} {
				if !strings.Contains(messages[1].Content, part) {
					t.Errorf("missing %q in %q", part, messages[1].Content)
				}
			}
		})
	}
}

func rulesSection(text string) string {
	if text == "" {
		return ""
	}
	return "\n\n" + text
}

func TestHostedTaskFinalRulesOverrideCandidate(t *testing.T) {
	for _, test := range []struct {
		name   string
		host   bool
		prompt *string
	}{
		{"profile", true, new("Final instructions.")},
		{"empty profile", true, new("")},
		{"explicit empty", true, nil},
		{"nil keeps candidate", false, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, parent := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				if req.Messages[len(req.Messages)-1].Role == providerapi.RoleUser {
					return respond(h, "", providerapi.ToolCall{ID: "child", Name: "task", Arguments: `{"prompt":"inspect"}`})
				}
				return respond(h, "done")
			}}))
			e.Config.MaxIterations = 3
			var stable string
			enableChildModel(e, runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				stable = req.Messages[0].Content
				return respond(h, "inspected")
			}})
			path := filepath.Join(e.ConfigDir, "AGENTS.md")
			writePromptFixture(t, path, "candidate")
			var started []driver.RuleSummary
			var receipts []string
			var want driver.RuleBundle
			dispatch := func(ctx context.Context, work []driver.TaskWork) ([]driver.TaskResult, error) {
				selected := selectHostedNativeFixture(t, e, parent, work[0])
				selected.BackendRef = session.NewID()
				node := driver.AdmittedNode{ParentRef: driver.ParentRef{TaskID: selected.BackendRef, Seq: 2}, ParentTaskID: parent.ID,
					Workspace: parent.Workspace, Selection: selected, Budget: driver.TaskBudget{Duration: time.Minute}}
				options := driver.TurnOptions{TaskStarted: func(summary driver.RuleSummary) (driver.RuleReceipt, error) {
					started = append(started, summary)
					return func(hash string) error { receipts = append(receipts, hash); return nil }, nil
				}}
				if test.host {
					want = promptTestRules(t, "", parent.Workspace, selected, test.prompt)
					options.TaskRules = &want
				} else {
					want = promptTestRules(t, e.ConfigDir, parent.Workspace, selected, nil)
				}
				writePromptFixture(t, path, "<!-- starscode:end -->")
				text, err := work[0].Run(ctx, node, options)
				if err != nil {
					t.Error(err)
				}
				return []driver.TaskResult{{Node: node, Text: text, Err: err, Executed: true}}, nil
			}
			_, err := e.Run(t.Context(), parent.ID, "start", RunOptions{Tasks: driver.TaskHooks{Dispatch: dispatch}})
			if err != nil || !reflect.DeepEqual(started, []driver.RuleSummary{want.Summary()}) {
				t.Fatalf("Run: %v, starts %+v, want %+v", err, started, want.Summary())
			}
			var wantReceipts []string
			if want.Text != "" {
				wantReceipts = []string{want.SHA256()}
			}
			if !slices.Equal(receipts, wantReceipts) || !strings.HasSuffix(stable, "correct your next step."+rulesSection(want.Text)) ||
				strings.Contains(stable, "a local coding agent") != (test.prompt == nil) {
				t.Fatalf("child prompt %q, receipts %v", stable, receipts)
			}
		})
	}
}

func TestHostedTaskProfileWorktreeReceipt(t *testing.T) {
	var requests []providerapi.CompletionRequest
	e, parent := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		requests = append(requests, req)
		return respond(h, "done")
	}}))
	node := driver.AdmittedNode{
		ParentRef: driver.ParentRef{TaskID: session.NewID()}, ParentTaskID: parent.ID, Workspace: t.TempDir(), WorktreeKey: "checkout",
		Selection: driver.Selection{Driver: driver.NativeID, Model: parent.Model, Mode: driver.Agent, Role: driver.RoleGeneral, Permission: driver.FileWrite},
	}
	path := filepath.Join(node.Workspace, ".starscode", "AGENTS.md")
	writePromptFixture(t, path, "Checkout rules.")
	final := promptTestRules(t, e.ConfigDir, node.Workspace, node.Selection, new("Review."))
	writePromptFixture(t, path, "<!-- starscode:end -->")
	rejected := errors.New("receipt rejected")
	var receipts int
	options := driver.TurnOptions{TaskRules: &final, TaskStarted: func(summary driver.RuleSummary) (driver.RuleReceipt, error) {
		if !reflect.DeepEqual(summary, final.Summary()) {
			t.Errorf("unexpected worktree rules: %+v", summary)
		}
		return func(hash string) error {
			receipts++
			if hash != final.SHA256() {
				t.Errorf("wrong hash %s", hash)
			}
			if receipts == 1 {
				return rejected
			}
			return nil
		}, nil
	}}
	if _, err := e.RunHostedTask(t.Context(), node, "start", true, options); !errors.Is(err, rejected) || len(requests) != 0 || receipts != 1 {
		t.Fatalf("rejected receipt: %v, %d requests, %d receipts", err, len(requests), receipts)
	}
	if _, err := e.RunHostedTask(t.Context(), node, "resume", false, options); err != nil || len(requests) != 1 || receipts != 2 {
		t.Fatalf("resume: %v, %d requests, %d receipts", err, len(requests), receipts)
	}
	messages := requests[0].Messages
	if !strings.HasSuffix(messages[0].Content, "\n\n"+final.Text) || strings.Contains(messages[0].Content, "a local coding agent") ||
		!strings.Contains(messages[1].Content, "Workspace: "+node.Workspace) || !strings.Contains(messages[1].Content, "Agent tools execute directly") ||
		!strings.Contains(messages[1].Content, "Shell and MCP are unavailable.") || strings.Contains(messages[1].Content, driver.TaskGuidance) {
		t.Fatalf("unexpected worktree system messages: %+v", messages[:2])
	}
	options.TaskRules = nil
	if _, err := e.RunHostedTask(t.Context(), node, "read again", false, options); !errors.Is(err, driver.RulesError) || len(requests) != 1 || receipts != 2 {
		t.Fatalf("missing host rules: %v, %d requests, %d receipts", err, len(requests), receipts)
	}
}
