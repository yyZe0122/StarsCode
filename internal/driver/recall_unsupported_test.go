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
