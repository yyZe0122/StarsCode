package native

import (
	"context"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type notebookEngine struct{ recallEngine }

func (notebookEngine) Run(ctx context.Context, _ string, _ string, opts agent.RunOptions) (string, error) {
	if opts.Notebook == nil || opts.NotebookContext == nil {
		return "missing", nil
	}
	if opts.Rules.HasProfile() && (!opts.Candidate || opts.CandidateRootBudget == nil || opts.CandidateRootBudget.Steps != 2) {
		return "missing budget", nil
	}
	return opts.NotebookContext(ctx, driver.MaxNotebookContextBytes)
}

func TestNativeNotebookBoundRoot(t *testing.T) {
	d := NewDriver(notebookEngine{}, Binding{})
	if !d.Describe().TaskNotebook {
		t.Fatal("missing capability")
	}
	opts := driver.TurnOptions{
		Tasks:           driver.TaskHooks{Parent: driver.ParentRef{TreeID: "root", TaskID: "root", RunID: "run", Seq: 1}},
		Notebook:        func(context.Context, driver.NotebookArgs) (driver.NotebookResult, error) { panic("unexpected call") },
		NotebookContext: func(context.Context, int) (string, error) { return "bound", nil },
	}
	if _, err := (turnRunner{}).RunTurn(t.Context(), driver.TurnRequest{}, opts); err != driver.InvalidSelection {
		t.Fatal("unbound entry", err)
	}
	spec := driver.TurnSpec{Selection: driver.Selection{Driver: driver.NativeID}}
	plain, err := d.Open(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.RunTurn(t.Context(), "input", opts); err != driver.PermissionUnsupported {
		t.Fatal("granted unregistered tool", err)
	}
	resumedPlain, err := d.Resume(t.Context(), plain.Ref(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resumedPlain.RunTurn(t.Context(), "input", opts); err != driver.PermissionUnsupported {
		t.Fatal("granted unregistered tool on resume", err)
	}
	spec.NotebookRegistered = true
	spec.Selection.Permission = driver.Task
	for _, star := range []bool{false, true} {
		spec.WorkflowStar = star
		opened, err := d.Open(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		resumed, err := d.Resume(t.Context(), opened.Ref(), spec)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range []driver.Handle{opened, resumed} {
			opts.Tasks.WorkflowStar = star
			if text, err := h.RunTurn(t.Context(), "input", opts); text != "bound" || err != nil {
				t.Fatal("wrong hook", text, err)
			}
			if _, err := h.(Handle).WithRoot(RootOptions{CandidateBudget: &driver.TaskBudget{}}).RunTurn(t.Context(), "input", opts); err != driver.PermissionUnsupported {
				t.Fatal("candidate got notebook", err)
			}
			opts.Tasks.WorkflowStar = !star
			if _, err := h.RunTurn(t.Context(), "input", opts); err != driver.PermissionUnsupported {
				t.Fatal("wrong invocation type", err)
			}
		}
	}
	spec.WorkflowStar, opts.Tasks.WorkflowStar = false, false
	spec.Rules = driver.NewRuleBundle("", driver.RuleSummary{Sources: []driver.RuleSource{{Level: driver.ProfileRules, ProfileRef: &driver.ProfileRef{}}}})
	profile, err := d.Open(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	budget := RootOptions{CandidateBudget: &driver.TaskBudget{Duration: time.Minute, LimitedSteps: true, Steps: 2}}
	actual := profile.(Handle).WithRoot(budget)
	if text, err := actual.RunTurn(t.Context(), "input", opts); text != "bound" || err != nil {
		t.Fatal("missing profile notebook or budget", text, err)
	}
	resumed, err := d.Resume(t.Context(), actual.Ref(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resumed.(Handle).WithRoot(budget).RunTurn(t.Context(), "input", opts); err != driver.InvalidSelection {
		t.Fatal("resumed candidate", err)
	}
	opts.Candidate = true
	if _, err := actual.RunTurn(t.Context(), "input", opts); err != driver.InvalidSelection {
		t.Fatal("external candidate flag", err)
	}
}
