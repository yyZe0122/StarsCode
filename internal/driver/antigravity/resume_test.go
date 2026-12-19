package antigravity

import (
	"errors"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestResumeHandoffNotSupported(t *testing.T) {
	if (Driver{}).Describe().ProgressProof {
		t.Fatal("unverified handoff resume advertised")
	}
}

func TestAntigravityRejectsChildrenAndImagesBeforeLaunch(t *testing.T) {
	spec := driver.TurnSpec{Child: true, Selection: driver.Selection{Driver: ID, RequestedMode: driver.Agent, Mode: driver.Agent, Permission: driver.MutatingEffects}}
	if _, err := (Driver{}).Open(t.Context(), spec); !errors.Is(err, driver.PermissionUnsupported) {
		t.Fatal(err)
	}
	if _, err := new(Handle).RunTurn(t.Context(), "", driver.TurnOptions{Media: new(providerapi.MediaRef)}); !errors.Is(err, driver.PermissionUnsupported) {
		t.Fatal(err)
	}
}
