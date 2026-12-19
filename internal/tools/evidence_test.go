package tools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
)

func TestShellSettlementUsesProcessStatus(t *testing.T) {
	for _, code := range []int{0, 7} {
		reader, writer, err := proctree.OutputPipe()
		if err != nil {
			t.Fatal(err)
		}
		arg := "0"
		reason := ""
		if code != 0 {
			arg, reason = "7", "nonzero_exit"
		}
		var got driver.ToolEvidence
		result, err := executeShell(t.Context(), shellTestCommand(t, "partial-output", arg), reader, writer, Env{Evidence: &got}, 64)
		if err != nil || result.Failed != (code != 0) || got.ExitCode == nil || *got.ExitCode != code || got.Reason != reason || got.Path != "" || got.SHA256 != "" {
			t.Fatal(code, got, err)
		}
	}
}

func TestFileEvidenceExcludesLinkOutsideWorkspace(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte("private file contents"), 0600); err != nil {
		t.Fatal(err)
	}
	makeFileDirectoryAlias(t, filepath.Dir(outside), filepath.Join(workspace, "link"))
	for _, args := range []string{`{"path":"link/private"}`, `{"path":"link/private","page_only":true}`} {
		var proof driver.ToolEvidence
		if _, err := New().Execute(t.Context(), Env{Evidence: &proof, Workspace: workspace, PermissionTier: driver.TierFull}, "read", []byte(args)); err != nil {
			t.Fatal(err)
		}
		if proof.Kind != "read" || proof.Path != "" || proof.SHA256 != "" {
			t.Fatal(proof)
		}
	}
}
