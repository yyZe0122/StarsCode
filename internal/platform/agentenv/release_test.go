package agentenv

import "testing"

func TestCompatibleVersion(t *testing.T) {
	for _, tc := range []struct {
		product, version string
		compatible       bool
	}{
		{"antigravity", "1.5.29", false},
		{"antigravity", "1.5.30", true},
		{"antigravity", "1.6.0", true},
		{"codex", "0.170.9", false},
		{"codex", "0.171.0-alpha.1", false},
		{"codex", "0.171.0", true},
		{"codex", "0.171.0+build.5", true},
		{"codex", "0.178.0-alpha.5", true},
		{"codex", "0.178.0-alpha.05", false},
		{"codex", "0.178.0-alpha..5", false},
		{"codex", "0.179.0", true},
		{"claude", "2.1.331", false},
		{"claude", "2.1.332", true},
		{"claude", "2.2.0", true},
	} {
		if got := CompatibleVersion(tc.product, tc.version); got != tc.compatible {
			t.Errorf("CompatibleVersion(%q, %q) = %t, want %t", tc.product, tc.version, got, tc.compatible)
		}
	}
}

func TestInspectionVersion(t *testing.T) {
	for _, tc := range []struct{ version, label string }{
		{"0.179.0", "0.179.0"},
		{"0.171.0+build-5", "0.171.0+build-5"},
		{"0.178.0-alpha.5", "0.178.0+pre.alpha.5"},
		{"0.178.0-alpha.5+sha.abc", "0.178.0+pre.alpha.5.build.sha.abc"},
	} {
		if got := InspectionVersion(tc.version); got != tc.label {
			t.Errorf("InspectionVersion(%q) = %q, want %q", tc.version, got, tc.label)
		}
	}
}
