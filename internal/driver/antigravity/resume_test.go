package antigravity

import (
	"errors"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestResumeHandoffNotSupported(t *testing.T) {
	d := Driver{conversation: "019c0000-0000-7000-8000-000000000001"}
	ref := strings.Repeat("1", 32)
	spec := driver.TurnSpec{Selection: driver.Selection{BackendRef: ref}, ResumeHandoff: &driver.ResumePoint{}}
	if _, err := d.Resume(t.Context(), ref, spec); !errors.Is(err, driver.HandoffResumeUnverified) {
		t.Fatal(err)
	}
}
