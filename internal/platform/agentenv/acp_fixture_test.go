package agentenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// BuildACPProductionFixture exposes the fixture digest only to this package's
// external tests. Launching it still goes through the production checks.
func BuildACPProductionFixture(t *testing.T) (base, program string) {
	t.Helper()
	f := newFixture(t)
	program = filepath.Join(f.install, executableName("acpfixture"))
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", program, "../../driver/acp/testdata/acpfixture")
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build offline ACP fixture: %v\n%s", err, output)
	}
	useStartupPATH(t, f.install)
	setKimiFixtureDigest(t, program)
	previous := kimiCodeManagedRoot
	t.Cleanup(func() { kimiCodeManagedRoot = previous })
	kimiCodeManagedRoot = func() string { return filepath.Join(f.base, "machine-policy") }
	return f.base, program
}

// SwitchKimiPolicyOnPrepare simulates a login change after Core admission,
// at the machine policy lookup that precedes reading the launch profile.
func SwitchKimiPolicyOnPrepare(t *testing.T, path, policy string) {
	t.Helper()
	previous := kimiCodeManagedRoot
	t.Cleanup(func() { kimiCodeManagedRoot = previous })
	kimiCodeManagedRoot = func() string {
		if err := os.WriteFile(path, []byte(policy), 0o600); err != nil {
			t.Error(err)
		}
		return previous()
	}
}
