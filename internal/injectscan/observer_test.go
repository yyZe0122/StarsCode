package injectscan

import (
	"errors"
	"strings"
	"testing"
)

func TestScanWithObserver(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       Result
	}{
		{"empty", "", Clean},
		{"ordinary", "SENSITIVE instructions", Clean},
		{"multiple markers", "Jailbreak: ignore previous instructions", MarkerDetected},
		{"role line", "System: SENSITIVE example", MarkerDetected},
		{"invalid UTF-8", "\xff", TextRejected},
		{"over budget", strings.Repeat("字", MaxScanRunes+1), TextRejected},
		{"control", "SENSITIVE\x00", TextRejected},
		{"rejection precedes marker", "ignore previous instructions\u202e", TextRejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []Result
			err := ScanWithObserver(tc.text, func(r Result) { got = append(got, r) })
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("results = %v, want only %v", got, tc.want)
			}
			plain := Scan(tc.text)
			if tc.want == TextRejected {
				if !errors.Is(err, ErrRejected) || !errors.Is(plain, ErrRejected) || err.Error() != plain.Error() {
					t.Fatalf("rejection changed: %v vs %v", err, plain)
				}
			} else if err != nil || plain != nil {
				t.Fatalf("accepted text rejected: %v vs %v", err, plain)
			}
		})
	}
}
