package core

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestProfileOfficialRulesDelivery(t *testing.T) {
	f := newClaudeCase(t, nil)
	c := f.open(t, f.log)
	for _, binding := range []agentprofile.Binding{
		{Driver: "codex", Model: "work/vendor/model"},
		{Driver: "claude", Model: claudeModel},
	} {
		t.Run(binding.Driver, func(t *testing.T) {
			p := treeProfileTemplate(agentprofile.Star, "Review changes for "+binding.Driver)
			p.Binding = binding
			ref := writeRootProfile(t, f.config, p)
			run, err := c.StartTurn(localipc.StartTurnParams{Workspace: f.work, Input: "start", ProfileRef: &ref})
			if err != nil {
				t.Fatal(err)
			}
			waitTaskLease(t, c, run)
			requireStatus(t, c, localipc.RunParams(run), completed)

			var texts []string
			if binding.Driver == "codex" {
				for _, row := range f.trace(t) {
					if row.Method == "inject" {
						texts = append(texts, row.Text)
					}
				}
			} else {
				for _, row := range f.events(t, "initialize") {
					if row.AppendSystemPrompt == nil {
						t.Fatal("Claude initialize omitted appendSystemPrompt")
					}
					texts = append(texts, *row.AppendSystemPrompt)
				}
			}
			want := providerconfig.AgentsPreamble + providerconfig.ProfilePreambleSuffix + "\n\n### profile\n" + p.InitialPrompt
			if len(texts) != 1 || texts[0] != want {
				t.Fatalf("profile rules on wire = %q, want %q", texts, want)
			}
			var receipts []rulesReceiptRecord
			for _, row := range readTree(t, f.log, run.TreeID) {
				if row.Type == rulesApplied {
					receipts = append(receipts, claudeRecord[rulesReceiptRecord](t, row))
				}
			}
			receipt := rulesReceiptRecord{
				RunID: run.RunID, TaskID: run.TreeID, StartSeq: 1,
				SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(texts[0]))),
			}
			if len(receipts) != 1 || receipts[0] != receipt {
				t.Fatalf("profile receipts = %+v, want %+v", receipts, receipt)
			}
		})
	}
}
