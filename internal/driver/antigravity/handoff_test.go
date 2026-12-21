package antigravity

import (
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestAntigravityHandoffInputLimit(t *testing.T) {
	h, err := driver.NewHandoff(strings.Repeat("<", 5<<20))
	if err != nil {
		t.Fatal(err)
	}
	input := strings.Repeat("&", 1<<20)
	line, message, err := encodeUser(input, &h)
	if err != nil || message != h.UserMessage(input) || len(line)+1 <= 36<<20 || len(line)+1 > driver.MaxHandoffLineBytes {
		t.Fatal("handoff line", len(line), err)
	}
	if _, _, err := encodeUser(input+"x", &h); err != errInput {
		t.Fatal("oversized new question", err)
	}
	if _, _, err := encodeUser(input, nil); err != errInput {
		t.Fatal("oversized ordinary line", err)
	}
}
