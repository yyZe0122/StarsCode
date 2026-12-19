package native

import (
	"context"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type recallEngine struct{ Engine }

func (recallEngine) NewSelectedSession(context.Context, driver.Selection) (string, error) {
	return "root", nil
}
func (recallEngine) Run(ctx context.Context, _ string, _ string, opts agent.RunOptions) (string, error) {
	if opts.RecallContext == nil {
		return "plain", nil
	}
	page, err := opts.RecallContext(ctx, driver.RecallArgs{Keyword: "keyword"})
	return page.JSON, err
}

func TestNativeRecallRequiresBoundOrdinaryRoot(t *testing.T) {
	d := NewDriver(recallEngine{}, Binding{})
	if !d.Describe().ContextRecall {
		t.Fatal("missing capability")
	}
	opts := driver.TurnOptions{RecallContext: func(_ context.Context, a driver.RecallArgs) (driver.RecallResult, error) {
		return driver.RecallResult{JSON: a.Keyword}, nil
	}}
	spec := driver.TurnSpec{Selection: driver.Selection{Driver: driver.NativeID, Permission: driver.Task}}
	for _, enabled := range []bool{false, true} {
		spec.RecallRegistered = enabled
		h, err := d.Open(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		resumed, err := d.Resume(t.Context(), h.Ref(), spec)
		if err != nil {
			t.Fatal(err)
		}
		for _, handle := range []driver.Handle{h, resumed} {
			text, err := handle.RunTurn(t.Context(), "input", opts)
			if enabled && (text != "keyword" || err != nil) || !enabled && err != driver.PermissionUnsupported {
				t.Fatal(enabled, text, err)
			}
			text, err = handle.RunTurn(t.Context(), "input", driver.TurnOptions{})
			if !enabled && (text != "plain" || err != nil) || enabled && err != driver.PermissionUnsupported {
				t.Fatal(enabled, text, err)
			}
		}
	}
	spec.Child = true
	if _, err := d.Open(t.Context(), spec); err != driver.PermissionUnsupported {
		t.Fatal("child enabled recall")
	}
}
