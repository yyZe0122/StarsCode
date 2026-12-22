package core

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// State and recovery carry a bounded index. The notebook remains the only
// place to read the requirements, private reasons and full evidence links.
type workflowAcceptancePage struct {
	StrictAcceptance bool                         `json:"strict_acceptance,omitempty"`
	Acceptance       *localipc.WorkflowAcceptance `json:"acceptance,omitempty"`
	Requirements     []workflowRequirementVerdict `json:"requirements,omitempty"`
	MoreRequirements bool                         `json:"more_requirements,omitempty"`
}

type workflowRequirementVerdict struct {
	RequirementSeq int64  `json:"requirement_seq,string"`
	Verdict        string `json:"verdict,omitempty"`
}

func (s *treeState) acceptancePage() workflowAcceptancePage {
	var page workflowAcceptancePage
	if s.strictAcceptance == nil {
		return page
	}
	page.StrictAcceptance = *s.strictAcceptance
	seqs := s.workflowRequirementSeqs()
	if s.acceptance != nil {
		page.Acceptance = &s.acceptance.counts
	}
	page.MoreRequirements = len(seqs) > 16
	for i, seq := range seqs[:min(len(seqs), 16)] {
		item := workflowRequirementVerdict{RequirementSeq: seq}
		if s.acceptance != nil {
			item.Verdict = s.acceptance.checks[i].Verdict
		}
		page.Requirements = append(page.Requirements, item)
	}
	return page
}

func (q notebookReader) acceptanceBases(a *workflowAcceptance) ([]string, error) {
	entry, s := a.basis, q.s
	if entry.ref.AdmissionSeq == 0 {
		return nil, nil
	}
	if superseded, allowed := entry.access(s); !allowed || superseded || s.notebook.runs[entry.ref.RunID].owner != q.target {
		return nil, nil
	}
	if safe, err := q.safeBasis(a.seq); err != nil || !safe {
		return nil, err
	}
	text, err := q.c.log.ReadTreeInput(q.ctx, entry.ref)
	var bases []string
	if err != nil || json.Unmarshal([]byte(text), &bases) != nil || len(bases) != len(a.checks) {
		return nil, errStorage
	}
	for i, basis := range bases {
		if a.checks[i].HasBasis != (basis != "") || len(basis) > driver.MaxWorkflowNoteBytes || strings.ContainsRune(basis, 0) {
			return nil, errStorage
		}
		if basis != "" && !q.c.safeSharedText(basis) {
			return nil, nil
		}
	}
	return bases, nil
}

// Called after walking the node deliveries. A credential change can retire
// access to a source or its derivative without altering the historical tally.
func (q notebookReader) walkAcceptance(visit func(notebookItem) bool) (bool, error) {
	s, lang := q.s, q.lang
	a := s.acceptance
	if a == nil || !s.supplementRecipient() || s.conversation.hidden[s.lastRun] != 0 {
		return true, nil
	}
	bases, err := q.acceptanceBases(a)
	if err != nil {
		return false, err
	}
	failures := s.acceptanceFailures(a.checks)
	for i, item := range a.checks {
		var text strings.Builder
		fmt.Fprintf(&text, lang.Text("要求 #%d · ", "Requirement #%d · "), item.RequirementSeq)
		switch item.Verdict {
		case "verified":
			text.WriteString(lang.Text("已核实（恒星判断）", "Verified (supervisor judgment)"))
		case failed:
			if ids := failures[item.RequirementSeq]; len(ids) > 0 {
				text.WriteString(lang.Text("未通过（节点失败或明确退回）", "Failed (node failure or explicit negative review)"))
				for _, id := range ids {
					if !q.c.shouldWithholdInput(id) {
						fmt.Fprintf(&text, " · %q #%d", id, s.workflow.Nodes[id].AttemptNo)
					}
				}
			} else {
				text.WriteString(lang.Text("未通过（恒星判断）", "Failed (supervisor judgment)"))
			}
		case "unverified":
			text.WriteString(lang.Text("有待验证（缺少充分依据）", "Unverified (insufficient evidence)"))
			if a.approved {
				text.WriteString(lang.Text(" · 用户已接受缺口", " · User accepted this gap"))
			}
		}
		visible := true
		if e := item.Evidence; e != nil {
			visible = q.visible[workflowArtifactKey{e.ResultSeq, e.PortID}] && s.workflowArtifactDelivered(e.NodeID, e.AttemptNo, e.PortID, e.SHA256)
			if visible {
				fmt.Fprintf(&text, lang.Text("\n行星产物 %q #%d / %q", "\nPlanet artifact %q #%d / %q"), e.NodeID, e.AttemptNo, e.PortID)
				fmt.Fprintf(&text, " · task_end #%d · SHA-256 %s", e.ResultSeq, e.SHA256)
			}
		}
		if !visible || item.HasBasis && bases == nil {
			text.WriteString(lang.Text("\n当前不可查看依据", "\nBasis unavailable under current permissions"))
		} else if item.HasBasis {
			fmt.Fprintf(&text, lang.Text("\n恒星说明（模型提供）%q", "\nSupervisor comment (model-provided) %q"), bases[i])
		}
		if !visit(notebookItem{item.RequirementSeq, "acceptance", "core", text.String(), a.seq}) {
			return false, nil
		}
	}
	return true, nil
}
