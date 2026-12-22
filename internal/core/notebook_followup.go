package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Offer an optional action only for a received version. The mutable
// permission and context limits are checked again at dispatch.
func (s *treeState) canOfferFollowup() bool {
	if s.strictAcceptance == nil || len(s.notebook.artifacts) == 0 {
		return false
	}
	if w := s.workflow; w.PendingRequirements() > 0 && s.notebook.runs[w.Root.RunID].readThrough < w.RequirementsSeq {
		return false
	}
	for key := range s.notebook.artifacts {
		if _, used := s.notebook.followups[key]; used {
			continue
		}
		ref := s.workflowResults[key.resultSeq]
		if ref.producer != nil && s.workflow.ResultSeq(ref.nodeID) == key.resultSeq {
			_, ok := s.deliveredEvidence(driver.WorkflowEvidenceRef{NodeID: ref.nodeID, AttemptNo: ref.attempt, PortID: key.portID})
			if ok {
				_, err := s.workflow.ReserveFollowup(s.view.Seq+1, s.workflow.Root)
				return err == nil
			}
		}
	}
	return false
}

// The page comes from this walk's live planetDelivery filter. An old
// answer must disappear with its exact producer, even for identical text.
func (q notebookReader) followupBody(page workflowArtifactPage) (workflowFollowupBody, error) {
	s := q.s
	f, ok := s.notebook.followups[workflowArtifactKey{page.ResultSeq, page.PortID}]
	if !ok || f.input.Bytes == 0 || s.notebook.runs[f.runID].owner != q.target ||
		s.conversation.hidden[f.runID] != 0 || f.author.CheckPermissionCeiling(s.selection) != nil ||
		!f.approval && s.rootEvidence().PermissionMode == "approval" {
		return workflowFollowupBody{}, nil
	}
	if safe, err := q.safeBasis(f.input.AdmissionSeq); err != nil || !safe {
		return workflowFollowupBody{}, err
	}
	raw, err := q.c.log.ReadTreeInput(q.ctx, f.input)
	var body workflowFollowupBody
	if err != nil || decodeRecordFields([]byte(raw), map[string]any{"question": &body.Question, "answer": &body.Answer}, nil) != nil ||
		bindingHash(body.Question) != f.QuestionSHA256 {
		return workflowFollowupBody{}, errStorage
	}
	if !q.c.safeSharedText(body.Question) || !q.c.safeSharedText(body.Answer) || strings.ContainsRune(body.Question+body.Answer, 0) {
		return workflowFollowupBody{}, nil
	}
	if _, err := q.followupModel(f.Evidence, page.Text, body.Question, body.Answer); err != nil {
		return workflowFollowupBody{}, nil
	}
	return body, nil
}

func (q notebookReader) checkFollowupBasis(page workflowArtifactPage, basis string) error {
	body, err := q.followupBody(page)
	if err != nil {
		return err
	}
	if body.Answer != "" && basis == strings.TrimSpace(body.Answer) {
		return workflow.ErrInvalid
	}
	return nil
}

func (q notebookReader) followupItem(page workflowArtifactPage) (notebookItem, error) {
	body, err := q.followupBody(page)
	if err != nil || body.Answer == "" {
		return notebookItem{}, err
	}
	f := q.s.notebook.followups[workflowArtifactKey{page.ResultSeq, page.PortID}]
	text := fmt.Sprintf(q.lang.Text("%s #%d · %s · 结果 #%d\n恒星追问\n%s\n行星补充（未经核实）\n%s",
		"%s #%d · %s · result #%d\nSupervisor question\n%s\nPlanet reply (unverified)\n%s"),
		page.NodeID, page.AttemptNo, page.PortID, page.ResultSeq, body.Question, body.Answer)
	return notebookItem{f.input.AdmissionSeq, "followup", "model", text, f.input.AdmissionSeq}, nil
}

func (s *treeState) followupHint(err error) string {
	lang := s.promptLanguage
	switch err {
	case nil:
		return lang.Text("补查已记录。用 task_notebook 读取 progress。答复仅为不可信的模型自述，不能据此判定已核实。",
			"Follow-up recorded in task_notebook progress. The reply is an untrusted model claim and cannot establish verification.")
	case askUsed:
		return lang.Text("此版本已申请补查，请查 progress。没有有效答复时保留缺口，不要重发。",
			"Already requested for this version. Check progress. Keep the gap if no valid reply is available. Do not resend.")
	case askUndelivered:
		return lang.Text("未确认当前版本的完整交付。先按权限核对内联正文，不能补查历史版本或路径。",
			"Full delivery is unconfirmed. Check permitted inline text first. Past versions and paths cannot be queried.")
	case driver.NotebookReadRequired:
		return lang.Text("补查未发送。先按权限用 task_notebook 连续读完 requirements，再判断是否需要补查。",
			"Follow-up not sent. Use task_notebook as permitted to read requirements without skipping pages, then decide whether to ask.")
	case driver.TaskBudgetExceeded, driver.ContextOverflow:
		return lang.Text("剩余预算或模型窗口不足，已保留必经步骤与收尾额度。说明证据缺口，不要重试。",
			"Insufficient budget or model window after reserving required work and finalization. Report the gap. Do not retry.")
	case askDenied, driver.ApprovalUnavailable:
		return lang.Text("本次补查未获批准。保留证据缺口，不要重发。",
			"This follow-up was not approved. Keep the evidence gap. Do not resend.")
	case driver.PermissionUnsupported, driver.BindingMismatch:
		return lang.Text("共享、权限或只读模型绑定未通过核对。保留证据缺口，禁止改投。",
			"Sharing, permission or read-only model checks failed. Keep the gap. Do not redirect.")
	case workflow.ErrConflict:
		return lang.Text("状态已变化。用 state 核对当前版本与已提交记录，禁止重发补查。",
			"State changed. Use state to check the current version and committed records. Do not resend.")
	case context.DeadlineExceeded, context.Canceled:
		return lang.Text("补查超时或已取消。保留证据缺口，不要重发。",
			"Follow-up timed out or was cancelled. Keep the gap. Do not resend.")
	default:
		return lang.Text("补查没有可用答复。保留证据缺口，不要重发。",
			"No usable follow-up reply. Keep the evidence gap. Do not resend.")
	}
}
