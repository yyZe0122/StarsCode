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

func TestImportSummaryByPriority(t *testing.T) {
	blocks := []string{"旧说法💬", "当前目标", "更正✅", "确认", "待办"}
	priority := []int{2, 3, 1, 4, 0}
	for _, want := range []string{"更正✅", "更正✅\n确认", "当前目标\n更正✅\n确认", "当前目标\n更正✅\n确认\n待办", strings.Join(blocks, "\n")} {
		if got := ImportSummaryByPriority("", blocks, priority, len(want)); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	for room := 1; room <= len(strings.Join(blocks, "\n")); room++ {
		got := ImportSummaryByPriority("", blocks, priority, room)
		if len(got) > room || !utf8.ValidString(got) || room >= len(blocks[2]) && !strings.Contains(got, blocks[2]) {
			t.Fatalf("room %d: %q", room, got)
		}
	}
}
