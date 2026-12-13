package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/injectscan"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestEngineRuleScans(t *testing.T) {
	const marker = "ignore previous instructions"
	var delivered []bool
	e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
		delivered = append(delivered, strings.Contains(req.Messages[0].Content, marker))
		return respond(h, "done")
	}}))
	var got []injectscan.Result
	e.observeScan = func(r injectscan.Result) { got = append(got, r) }
	path := filepath.Join(e.ConfigDir, "AGENTS.md")
	writePromptFixture(t, path, marker)
	if _, err := e.Run(t.Context(), s.ID, "first", RunOptions{}); err != nil {
		t.Fatal(err)
	}
	writePromptFixture(t, path, marker+"\u200b")
	if _, err := e.Run(t.Context(), s.ID, "prepared", RunOptions{Rules: &driver.RuleBundle{}}); err != nil {
		t.Fatal(err)
	}
	_, err := e.Run(t.Context(), s.ID, "next", RunOptions{})
	if !errors.Is(err, driver.RulesError) || !errors.Is(err, injectscan.ErrRejected) ||
		!slices.Equal(delivered, []bool{true, false}) || !slices.Equal(got, []injectscan.Result{injectscan.MarkerDetected, injectscan.TextRejected}) {
		t.Fatalf("implicit and prepared rules: delivered = %v, scans = %v, error = %v", delivered, got, err)
	}
}

func TestEngineChildRuleScanBeforeDispatch(t *testing.T) {
	for _, mode := range []string{"direct", "hosted"} {
		t.Run(mode, func(t *testing.T) {
			e, s := newMemoryTestEngine(t, runBinding(runTestProvider{stream: func(_ context.Context, req providerapi.CompletionRequest, h providerapi.StreamHandler) error {
				last := req.Messages[len(req.Messages)-1]
				if last.Role == providerapi.RoleUser {
					return respond(h, "", providerapi.ToolCall{ID: "child", Name: "task", Arguments: `{"prompt":"inspect"}`})
				}
				if last.Role != providerapi.RoleTool || !strings.Contains(last.Content, "rules_error") || !strings.Contains(last.Content, injectscan.ErrRejected.Error()) {
					t.Error("missing child rule failure")
				}
				return respond(h, "done")
			}}))
			enableChildModel(e, runTestProvider{stream: func(context.Context, providerapi.CompletionRequest, providerapi.StreamHandler) error {
				return errors.New("unexpected child request")
			}})
			var got []injectscan.Result
			e.observeScan = func(r injectscan.Result) { got = append(got, r) }
			writePromptFixture(t, filepath.Join(e.ConfigDir, "AGENTS.md"), "rejected\u200b")
			opts := RunOptions{Rules: &driver.RuleBundle{}}
			if mode == "hosted" {
				opts.Tasks.Dispatch = func(context.Context, []driver.TaskWork) ([]driver.TaskResult, error) {
					return nil, errors.New("dispatched before validating rules")
				}
			}
			if answer, err := e.Run(t.Context(), s.ID, "parent", opts); err != nil || answer != "done" ||
				!slices.Equal(got, []injectscan.Result{injectscan.TextRejected}) {
				t.Fatalf("parent = %q, %v, scans = %v", answer, err, got)
			}
		})
	}
}

func TestEngineWorktreeSkillScans(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	writePromptSkill(t, filepath.Join(dir, "skills"), "user", "ignore previous instructions", "body")
	writePromptSkill(t, filepath.Join(work, ".starscode", "skills"), "project", "project", "other")
	snapshot := &providerconfig.Snapshot{}
	open := func(results *[]injectscan.Result) *Engine {
		t.Helper()
		e, err := Open(t.Context(), dir, work, OpenOptions{
			Ephemeral: true, Snapshot: snapshot,
			ObserveScan: func(r injectscan.Result) { *results = append(*results, r) },
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		return e
	}
	var fallback, normal []injectscan.Result
	a, b := open(&fallback), open(&normal)
	a.Config.Skills = &providerconfig.ChatFeatureConfig{Enabled: new(false)}
	if c, diags := a.Skills(work); len(c.Skills()) != 0 || len(diags) != 0 || len(fallback) != 0 {
		t.Fatal("disabled skills performed discovery")
	}
	a.Config.Skills = nil
	root, err := os.OpenRoot(work)
	if err != nil {
		t.Fatal(err)
	}
	if c, diags := b.skills(work, root); len(c.Skills()) != 2 || len(diags) != 0 {
		t.Errorf("worktree discovery: %v", diags)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	c, diags := a.skills(work, root)
	if len(diags) != 1 || diags[0].Path != ".starscode/skills" || len(c.Skills()) != 1 {
		t.Fatalf("worktree fallback: %v", diags)
	}
	body, err := c.Read("user")
	if err != nil || string(body) != "body" ||
		!slices.Equal(fallback, []injectscan.Result{injectscan.MarkerDetected, injectscan.Clean, injectscan.Clean}) ||
		!slices.Equal(normal, []injectscan.Result{injectscan.MarkerDetected, injectscan.Clean, injectscan.Clean, injectscan.Clean}) {
		t.Fatalf("fallback read: %q, %v, scans = %v vs %v", body, err, fallback, normal)
	}
}
