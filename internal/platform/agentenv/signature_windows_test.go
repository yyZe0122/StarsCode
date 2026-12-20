package agentenv

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsSignatureRequiresCompatibleProductVersion(t *testing.T) {
	for _, tc := range []struct{ product, output, want string }{
		{"codex", "codex-cli 0.171.0\r\n", "0.171.0"},
		{"codex", "codex-cli 0.178.0-alpha.5\n", "0.178.0-alpha.5"},
		{"claude", "2.1.332 (Claude Code)", "2.1.332"},
		{"antigravity", "Version: 1.5.30", "1.5.30"},
		{"codex", "codex-cli 0.171.0-alpha.1", ""},
		{"codex", "0.171.0", ""},
		{"claude", "2.1.331 (Claude Code)", ""},
		{"antigravity", "1.5.30\nprivate-marker", ""},
		{"kimi-code", "2.9.1", ""},
	} {
		got, err := parseSignedVersion(tc.product, tc.output)
		if got != tc.want || tc.want == "" && err != errNativeVersion || tc.want != "" && err != nil {
			t.Errorf("%s: version %q, error %v, want %q", tc.product, got, err, tc.want)
		}
	}
}

func TestWindowsSignatureRejectsUnsignedNativePrograms(t *testing.T) {
	dir := t.TempDir()
	starts := filepath.Join(dir, "unexpected-start")
	for _, tc := range []struct{ product, name string }{
		{"antigravity", "agy.exe"},
		{"antigravity", "antigravity.exe"},
		{"codex", "codex.exe"},
		{"claude", "claude.exe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A renamed test binary is a valid console PE with no official signature.
			path := filepath.Join(dir, tc.name)
			copyProbe(t, path)
			writeFixture(t, path+".decoy", starts)
			if version, err := nativeVersion(t.Context(), tc.product, path); version != "" || err != errNativeMismatch {
				t.Fatalf("unsigned image returned %q, %v, want identity mismatch", version, err)
			}
			requireAbsent(t, starts)
		})
	}
}

func TestWindowsSignatureRejectsWrongBasenameBeforeVerification(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.exe")
	copyProbe(t, path)
	file, err := openNativeImage(path)
	if err != nil {
		t.Fatal(err)
	}
	// A publisher check on this closed handle would return errNativeUnknown.
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	for _, product := range []string{"antigravity", "codex", "claude"} {
		if version, err := signedNativeVersion(t.Context(), product, file); version != "" || err != errNativeMismatch {
			t.Errorf("%s accepted or inspected the wrong basename: %q, %v", product, version, err)
		}
	}
}

func TestWindowsSignatureRejectsUnrelatedPublisher(t *testing.T) {
	// Use the OS verification library itself as an unrelated native image.
	// Check the publisher directly so no system program can be launched.
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	file, err := openNativeImage(filepath.Join(system, "wintrust.dll"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, publisher := range []string{"Google LLC", "OpenAI OpCo, LLC", "Anthropic, PBC"} {
		if err := verifyPublisher(file, publisher, publisher == "Anthropic, PBC"); err != errNativeMismatch {
			t.Errorf("unrelated image checked against %q: %v, want identity mismatch", publisher, err)
		}
	}
}
