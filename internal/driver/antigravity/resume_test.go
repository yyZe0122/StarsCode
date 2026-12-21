package antigravity

import (
	"errors"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestResumeHandoffRequiresAntigravityEvidence(t *testing.T) {
	caps := (Driver{}).Describe()
	if !caps.NativeResume || !caps.ProgressProof || !caps.TextContext || !caps.DeliveryReceipt || caps.ContextRecall || caps.StructuredHistory {
		t.Fatalf("unexpected continuity: %+v", caps)
	}
	d := Driver{point: driver.ResumePoint{AgyStep: 1}, priorStep: 1}
	if _, err := d.Resume(t.Context(), "", driver.TurnSpec{}); err != driver.HandoffResumeUnverified {
		t.Fatal(err)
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
