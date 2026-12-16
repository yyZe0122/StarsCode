package contextpack

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestImportSummary(t *testing.T) {
	for _, tc := range []struct {
		blocks []string
		room   int
		want   string
	}{
		{[]string{"a"}, 0, ""},
		{nil, 1, "."},
		{[]string{"  ", "\xff"}, 128, "[No shared context.]"},
		{[]string{"要求", "后"}, 10, "要求\n后"},
		{[]string{"要求", "后"}, 9, "要求…"},
		{[]string{"a🙂🙂", "b"}, 7, "a…"},
		{[]string{"a🙂🙂", "b"}, 8, "a🙂…"},
		{[]string{strings.Repeat("文", 241), "last"}, 800, strings.Repeat("文", 240) + "…\nlast"},
	} {
		got := ImportSummary(tc.blocks, tc.room)
		if got != tc.want || len(got) > tc.room || !utf8.ValidString(got) {
			t.Errorf("room %d: %q, want %q", tc.room, got, tc.want)
		}
	}
}
