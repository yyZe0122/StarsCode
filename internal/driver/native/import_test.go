package native

import (
	"context"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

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
	for _, spec := range []driver.TurnSpec{{Child: true}, {WorkflowPlanet: true}, {WorkflowStar: true}, {Rules: frozen}} {
		spec.Selection.Driver = driver.NativeID
		h, err := d.Open(ctx, spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.(Handle).WithRoot(setup).RunTurn(ctx, "ask", opts); err != driver.InvalidHandoff {
			t.Fatal("non-root import", err)
		}
	}
	opts.Handoff = &sealed
	if _, err = root.(Handle).WithRoot(setup).RunTurn(ctx, "ask", opts); err != driver.InvalidHandoff || calls != 1 || receipts != 1 {
		t.Fatal(err, calls, receipts)
	}
}
