package driver_test

import (
	"context"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/acp"
	"github.com/yyZe0122/starscode/v2/internal/driver/antigravity"
)

func TestUnsupportedDriversRejectRecall(t *testing.T) {
	if (acp.Driver{}).Describe().ContextRecall || (antigravity.Driver{}).Describe().ContextRecall {
		t.Fatal("unexpected recall capability")
	}
	opts := driver.TurnOptions{RecallContext: func(context.Context, driver.RecallArgs) (driver.RecallResult, error) {
		t.Error("unexpected recall")
		return driver.RecallResult{}, nil
	}}
	// ACP requires a bound transport. Its rejection is checked with the wire fixture.
	if _, err := (&antigravity.Handle{}).RunTurn(t.Context(), "input", opts); err != driver.PermissionUnsupported {
		t.Fatal(err)
	}
}

func TestUnsupportedDriversRejectNotebook(t *testing.T) {
	if (acp.Driver{}).Describe().TaskNotebook || (antigravity.Driver{}).Describe().TaskNotebook {
		t.Fatal("unexpected notebook capability")
	}
	for _, opts := range []driver.TurnOptions{
		{Notebook: func(context.Context, driver.NotebookArgs) (driver.NotebookResult, error) {
			panic("unexpected notebook")
		}},
		{NotebookContext: func(context.Context, int) (string, error) { panic("unexpected restore") }},
	} {
		if _, err := (&antigravity.Handle{}).RunTurn(t.Context(), "input", opts); err != driver.PermissionUnsupported {
			t.Fatal(err)
		}
	}
}
