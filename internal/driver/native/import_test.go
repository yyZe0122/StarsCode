package native

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestImportShrinksByPriorityAndKeepsChronology(t *testing.T) {
	const want = "目标\n更正✅\n待办"
	var extracts []string
	m := Import{
		Blocks:   []string{strings.Repeat("x", 3*len(want)), "目标", "更正✅", "待办"},
		Priority: []int{2, 1, 3, 0}, MaxExtractBytes: 4 * len(want),
		Check: func() (driver.TaskBudget, error) { return driver.TaskBudget{}, nil },
		Seal: func(text string) (driver.Handoff, bool) {
			if text != "." {
				extracts = append(extracts, text)
			}
			h, err := driver.NewHandoff(text)
			return h, err == nil && len(text) <= len(want)
		},
	}
	h, result, err := m.Resolve(t.Context(), nil)
	expected, _ := driver.NewHandoff(want)
	if err != nil || result != (ImportResult{Mode: "local"}) || h != expected || len(extracts) != 3 {
		t.Fatal(result, err, extracts)
	}
	for _, text := range extracts {
		if !utf8.ValidString(text) || !strings.HasSuffix(text, want) {
			t.Fatal("lost priority or chronology on retry", text)
		}
	}
}

type importEngine struct{ Engine }

func (importEngine) NewSelectedSession(context.Context, driver.Selection) (string, error) {
	return "root", nil
}

func (importEngine) Run(ctx context.Context, _ string, input string, opts agent.RunOptions) (string, error) {
	if opts.ResolveImport == nil || opts.Handoff != nil || opts.ResumeHandoff != nil {
		return "", driver.BindingMismatch
	}
	h, err := opts.ResolveImport(ctx, nil, nil)
	if err != nil {
		return "", err
	}
	return h.UserMessage(input), opts.HandoffApplied(h.SHA256())
}

func TestImportOnlyOnNewNativeRoot(t *testing.T) {
	ctx := t.Context()
	d := NewDriver(importEngine{}, Binding{})
	sealed, _ := driver.NewHandoff("sealed")
	var calls, receipts int
	setup := RootOptions{ResolveImport: func(context.Context, func(driver.Handoff) bool, func(context.Context) error) (driver.Handoff, error) {
		calls++
		return sealed, nil
	},
	}
	opts := driver.TurnOptions{HandoffApplied: func(hash string) error {
		receipts++
		if hash != sealed.SHA256() {
			t.Error("wrong receipt")
		}
		return nil
	},
	}
	spec := driver.TurnSpec{Selection: driver.Selection{Driver: driver.NativeID}}
	root, err := d.Open(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	text, err := root.(Handle).WithRoot(setup).RunTurn(ctx, "/ask", opts)
	if err != nil || text != sealed.UserMessage("/ask") {
		t.Fatal(text, err)
	}
	resumed, err := d.Resume(ctx, root.Ref(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = resumed.(Handle).WithRoot(setup).RunTurn(ctx, "ask", opts); err != driver.InvalidHandoff {
		t.Fatal("resumed import", err)
	}
	frozen := driver.NewRuleBundle("", driver.RuleSummary{Sources: []driver.RuleSource{{Level: driver.ProfileRules, ProfileRef: &driver.ProfileRef{}}}})
	for _, spec := range []driver.TurnSpec{{Child: true}, {Child: true, WorkflowPlanet: true}, {WorkflowStar: true, Selection: driver.Selection{Permission: driver.Task}}, {Rules: frozen}} {
		spec.Selection.Driver = driver.NativeID
		h, err := d.Open(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		caseOpts := opts
		caseOpts.Tasks.WorkflowStar = spec.WorkflowStar
		if _, err = h.(Handle).WithRoot(setup).RunTurn(ctx, "ask", caseOpts); err != driver.InvalidHandoff {
			t.Fatal("non-root import", err)
		}
	}
	opts.Handoff = &sealed
	if _, err = root.(Handle).WithRoot(setup).RunTurn(ctx, "ask", opts); err != driver.InvalidHandoff || calls != 1 || receipts != 1 {
		t.Fatal(err, calls, receipts)
	}
}
