package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	workflowReportBytes        = 8 << 10
	workflowReportPreviewBytes = 1536
)

func (s *treeState) workflowReportLimit(caller ParentRef, nodeID string) int {
	if !s.canShareTaskReport(caller, nodeID, "") {
		return 0
	}
	if s.strictAcceptance == nil {
		return workflowReportPreviewBytes
	}
	return workflowReportBytes
}

type workflowReport struct {
	Report   string `json:"report,omitempty"`
	Evidence string `json:"evidence,omitempty"`
	Gaps     string `json:"gaps,omitempty"`
}

func (r workflowReport) excerpt(limit int) workflowReport {
	var fields []*string
	for _, field := range []*string{&r.Gaps, &r.Evidence, &r.Report} {
		if *field != "" {
			fields = append(fields, field)
		}
	}
	// Keep the original allocation for retained launches and step previews.
	// For new reports, let short fields give their unused space to longer ones.
	if limit == workflowReportBytes {
		slices.SortFunc(fields, func(a, b *string) int { return len(*a) - len(*b) })
	}
	for i, field := range fields {
		*field = handoffExcerpt(*field, limit/(len(fields)-i), "…")
		limit -= len(*field)
	}
	return r
}

// One body per successful attempt. TextPorts records the inline sources
// before the publication loses the distinction between text and path.
type workflowResultBody struct {
	workflowReport
	findingFailed  bool
	ReviewFeedback string   `json:"review_feedback,omitempty"`
	TextPorts      []string `json:"text_ports,omitempty"`
}

// Only a current standalone review with an explicit negative decision.
// A review on a return edge remains part of the graph's own state.
func (s *treeState) workflowFindingFailed(nodeID string) bool {
	if s.workflow == nil {
		return false
	}
	n := s.workflow.Nodes[nodeID]
	seq := s.workflow.ResultSeq(nodeID)
	return n.Valid && seq > 0 && s.nodes[n.TaskID].findingFailedSeq == seq
}

type workflowResultRecord struct {
	NodeID    string       `json:"node_id"`
	AttemptNo int          `json:"attempt_no"`
	ReviewSeq int64        `json:"review_seq,omitempty"`
	Inline    []string     `json:"inline,omitempty"`
	Input     *inputRecord `json:"input"`
	pending   string
}

type workflowResultRef struct {
	nodeID   string
	attempt  int
	input    session.TreeInputRef
	inline   []string
	producer *modelCallRecord
	author   driver.Selection
	approval bool
}

func (r *workflowResultRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"node_id": &r.NodeID, "attempt_no": &r.AttemptNo, "input": &r.Input,
	}, map[string]any{"review_seq": &r.ReviewSeq, "inline": &r.Inline})
}

// Staging may be followed by usage or cancellation rows. Bind the body
// only under the lock that commits the final, successful task_end.
func (r *workflowResultRecord) bind(ref ParentRef, seq int64, review string) error {
	in, err := session.NewTreeInput(ref.TreeID, ref.RunID, ref.TaskID, seq, r.pending)
	if err != nil {
		return err
	}
	r.pending = ""
	r.Input = inputWithBody("workflow_result", inputRecorded, in)
	if review == workflow.ChangesRequested {
		r.ReviewSeq = seq
	}
	return nil
}

// Either frozen launch record proves the workflow supports written model
// feedback, even if the supervisor did not opt in to receiving reports.
func (s *treeState) requiresModelFeedback() bool {
	return s.firstBinding.HostTools.NotebookRegistered || s.workflowGrants != nil
}

func (s *treeState) validWorkflowResult(seq int64, row outputRecord) bool {
	w, result := s.workflow, row.WorkflowResult
	call := ParentRef{TreeID: w.TreeID, RunID: row.RunID, TaskID: row.Event.TaskID, Seq: seq}
	if row.Shared != nil || result.NodeID != w.InFlight || result.AttemptNo != w.Nodes[w.InFlight].AttemptNo ||
		result.Input.check(inputVersion, "workflow_result", call) != nil || result.Input.State != inputRecorded {
		return false
	}
	for i, port := range result.Inline {
		if port == "" || !s.canShareTaskReport(w.Root, result.NodeID, port) || slices.Contains(result.Inline[:i], port) ||
			!slices.ContainsFunc(row.Outputs, func(o workflow.Output) bool { return o.PortID == port && o.Modality == agentprofile.Text }) {
			return false
		}
	}
	if row.Review == workflow.ChangesRequested {
		return w.Graph.RequiresReview(w.InFlight) && result.ReviewSeq == seq
	}
	return result.ReviewSeq == 0 && s.canShareTaskReport(w.Root, result.NodeID, "")
}

func (c *Core) readWorkflowResult(ctx context.Context, s *treeState, seq int64) (workflowResultBody, error) {
	ref := s.workflowResults[seq]
	state := s.workflow.Nodes[ref.nodeID]
	var body workflowResultBody
	if ref.input.TreeID != s.workflow.TreeID || ref.input.AdmissionSeq != seq ||
		ref.input.RunID != state.RunID || ref.input.TaskID != state.TaskID || ref.attempt != state.AttemptNo {
		return body, errStorage
	}
	text, err := c.log.ReadTreeInput(ctx, ref.input)
	// The sealed body governs reads. An index for replayable receipts, if
	// present, must agree with it and cannot make a file port readable.
	if err != nil || json.Unmarshal([]byte(text), &body) != nil || ref.inline != nil && !slices.Equal(ref.inline, body.TextPorts) {
		return workflowResultBody{}, errStorage
	}
	return body, nil
}

func (s *treeState) currentPlanetResult(nodeID string) (workflowResultRef, bool) {
	w := s.workflow
	ref, ok := s.workflowResults[w.ResultSeq(nodeID)]
	if !ok || ref.nodeID != nodeID || ref.attempt != w.Nodes[nodeID].AttemptNo ||
		s.notebook.runs[ref.input.RunID].owner != s.notebookTarget() || s.conversation.hidden[ref.input.RunID] != 0 ||
		s.sharedWithdrawn(s.selection) || ref.author.CheckPermissionCeiling(s.selection) != nil ||
		!ref.approval && s.rootEvidence().PermissionMode == "approval" || !s.supplementRecipient() ||
		!s.canShareTaskReport(w.Root, nodeID, "") {
		return workflowResultRef{}, false
	}
	return ref, true
}

// The caller holds the tree lock. A review decision can have a report
// while waiting for rework. Its ports require a valid production attempt.
func (q notebookReader) planetResult(caller ParentRef, nodeID, portID string) (workflowResultBody, error) {
	s := q.s
	tools := s.rootEvidence().HostTools
	if s.selection.Driver != driver.NativeID && !tools.TaskRegistered || !tools.NotebookRegistered || s.selection.Permission&driver.Task == 0 ||
		!s.canShareTaskReport(caller, nodeID, portID) || q.c.shouldWithholdInput(nodeID) {
		return workflowResultBody{}, nil
	}
	w := s.workflow
	seq := w.ResultSeq(nodeID)
	if _, ok := s.currentPlanetResult(nodeID); !ok || s.notebookTarget() != q.target {
		return workflowResultBody{}, nil
	}
	if safe, err := q.safeBasis(seq); err != nil || !safe {
		return workflowResultBody{}, err
	}
	// Recheck complete pinned inputs on each read, including a credential
	// that became protected after the private result was originally sealed.
	inputs, err := readPinnedInputs(q.ctx, w.TreeID, w.Nodes[nodeID].Inputs, q.readArtifactCopy)
	if err != nil {
		return workflowResultBody{}, err
	}
	for _, input := range inputs {
		if q.c.shouldWithholdInput(input.Text) {
			return workflowResultBody{}, nil
		}
	}
	body, err := q.c.readWorkflowResult(q.ctx, s, seq)
	if err != nil || q.c.shouldWithholdInput(body.Report) || q.c.shouldWithholdInput(body.ReviewFeedback) ||
		q.c.shouldWithholdInput(body.Evidence) || q.c.shouldWithholdInput(body.Gaps) {
		return workflowResultBody{}, err
	}
	return body, nil
}

type workflowPageReport struct {
	NodeID    string `json:"node_id"`
	AttemptNo int    `json:"attempt_no"`
	ResultSeq int64  `json:"result_seq,string"`
	Source    string `json:"source"`
	Text      string `json:"text,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
	Gaps      string `json:"gaps,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

func (r workflowPageReport) preview() workflowPageReport {
	full := workflowReport{r.Text, r.Evidence, r.Gaps}
	short := full.excerpt(workflowReportPreviewBytes)
	if short != full {
		r.Text, r.Evidence, r.Gaps = short.Report, short.Evidence, short.Gaps
		r.Truncated = true
	}
	return r
}

func (r workflowPageReport) repeatsBasis(basis string) bool {
	basis = strings.TrimSpace(basis)
	for _, report := range []workflowPageReport{r, r.preview()} {
		for _, value := range []string{report.Text, report.Evidence, report.Gaps} {
			value = strings.TrimSpace(value)
			if basis == value || basis == strings.TrimSpace(strings.TrimSuffix(value, "…")) {
				return true
			}
		}
	}
	return false
}

func (q notebookReader) planetReport(nodeID string) (*workflowPageReport, error) {
	report, _, err := q.planetDelivery(nodeID)
	return report, err
}

// Recheck the full publication, including bytes beyond the report. Only
// inline ports from the same successful attempt can accompany the report.
func (q notebookReader) planetDelivery(nodeID string) (*workflowPageReport, []workflowArtifactPage, error) {
	w := q.s.workflow
	body, err := q.planetResult(w.Root, nodeID, "")
	if err != nil || body.workflowReport == (workflowReport{}) && len(body.TextPorts) == 0 {
		return nil, nil, err
	}
	state := w.Nodes[nodeID]
	var pages []workflowArtifactPage
	for _, out := range state.Outputs {
		if out.Modality == agentprofile.Text {
			text, err := q.artifactText(nodeID, state.OutputAttemptNo, out)
			if err != nil || q.c.shouldWithholdInput(text) {
				return nil, nil, err
			}
			if state.Valid && state.OutputAttemptNo == state.AttemptNo && slices.Contains(body.TextPorts, out.PortID) &&
				!q.c.shouldWithholdInput(out.PortID) && !q.c.shouldWithholdInput(out.SHA256) && !strings.ContainsRune(text, 0) {
				pages = append(pages, workflowArtifactPage{NodeID: nodeID, AttemptNo: state.AttemptNo, ResultSeq: w.ResultSeq(nodeID),
					PortID: out.PortID, SHA256: out.SHA256, Text: text})
			}
		}
	}
	if body.workflowReport == (workflowReport{}) {
		return nil, pages, nil
	}
	return &workflowPageReport{NodeID: nodeID, AttemptNo: state.AttemptNo, ResultSeq: w.ResultSeq(nodeID),
		Source: "planet", Text: body.Report, Evidence: body.Evidence, Gaps: body.Gaps}, pages, nil
}

type workflowArtifactCopy struct {
	text string
	err  error
}

// A publication can also be a pinned input for several other nodes. Share
// only the immutable read within this walk. Each consumer applies its own
// access, dependency and sensitive-content checks.
func (q notebookReader) readArtifactCopy(ctx context.Context, ref session.TreeArtifactRef) (string, error) {
	if cached, ok := q.copies[ref]; ok {
		if err := context.Cause(ctx); err != nil {
			return "", err
		}
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			return "", context.DeadlineExceeded
		}
		return cached.text, cached.err
	}
	text, err := q.c.log.ReadTreeArtifact(ctx, ref)
	q.copies[ref] = workflowArtifactCopy{text, err}
	return text, err
}

func (q notebookReader) artifactText(nodeID string, attempt int, output workflow.Output) (string, error) {
	return q.readArtifactCopy(q.ctx, session.TreeArtifactRef{
		TreeID: q.s.workflow.TreeID, NodeID: nodeID, AttemptNo: attempt, PortID: output.PortID, SHA256: output.SHA256, Bytes: output.Bytes,
	})
}

func (q notebookReader) checkedArtifactText(nodeID string, attempt int, output workflow.Output) (string, error) {
	text, err := q.artifactText(nodeID, attempt, output)
	if err != nil || q.c.shouldWithholdInput(text) || strings.ContainsRune(text, 0) {
		return "", driver.NotebookFailed
	}
	return text, nil
}

func (q notebookReader) planetPortReadable(nodeID string, out workflow.Output, body workflowResultBody) bool {
	w := q.s.workflow
	state := w.Nodes[nodeID]
	if !state.Valid || state.AttemptNo != state.OutputAttemptNo || out.Modality != agentprofile.Text ||
		!slices.Contains(body.TextPorts, out.PortID) || !q.s.canShareTaskReport(w.Root, nodeID, out.PortID) ||
		q.c.shouldWithholdInput(out.PortID) || q.c.shouldWithholdInput(out.SHA256) {
		return false
	}
	_, err := q.checkedArtifactText(nodeID, state.OutputAttemptNo, out)
	return err == nil
}

func (r workflowPageReport) item() notebookItem {
	text := fmt.Sprintf("%s #%d\n%s", r.NodeID, r.AttemptNo, r.Text)
	if r.Evidence != "" {
		text += "\nevidence: " + r.Evidence
	}
	if r.Gaps != "" {
		text += "\ngaps: " + r.Gaps
	}
	return notebookItem{r.ResultSeq, "report", "model", text, r.ResultSeq}
}

type workflowArtifactPage struct {
	NodeID     string `json:"node_id"`
	AttemptNo  int    `json:"attempt_no"`
	ResultSeq  int64  `json:"result_seq,omitempty,string"`
	PortID     string `json:"port_id"`
	SHA256     string `json:"sha256"`
	Offset     int    `json:"offset"`
	Text       string `json:"text"`
	NextOffset int    `json:"next_offset,omitempty"`
}

func (q notebookReader) readArtifact(caller ParentRef, a driver.NotebookArgs) (workflowArtifactPage, error) {
	w := q.s.workflow
	if w == nil || !caller.IsRoot() || w.Root != caller || w.TreeID != caller.TreeID || a.PortID == "" || a.AttemptNo <= 0 || a.Offset < 0 {
		return workflowArtifactPage{}, driver.NotebookFailed
	}
	if a.NodeID == w.Graph.StarID() {
		if a.PortID != taskSummaryPort.PortID || !driver.ValidProfileRevision(a.SHA256) || q.c.shouldWithholdInput(a.SHA256) {
			return workflowArtifactPage{}, driver.NotebookFailed
		}
		page, err := q.taskSummaryText(a.AttemptNo, a.SHA256, false)
		if err != nil {
			return workflowArtifactPage{}, err
		}
		return page.chunk(a.Offset)
	}
	state := w.Nodes[a.NodeID]
	if !state.Valid || state.AttemptNo != state.OutputAttemptNo || a.AttemptNo > state.AttemptNo ||
		!q.s.supplementRecipient() || q.c.shouldWithholdInput(a.PortID) {
		return workflowArtifactPage{}, driver.NotebookFailed
	}
	body, err := q.planetResult(caller, a.NodeID, a.PortID)
	// A missing or withheld private record cannot establish whether a
	// text port was delivered by path. Keep that refusal indistinguishable.
	if err != nil || len(body.TextPorts) == 0 && body.workflowReport == (workflowReport{}) {
		return workflowArtifactPage{}, driver.NotebookFailed
	}
	for _, output := range state.Outputs {
		if output.PortID != a.PortID || output.Modality != agentprofile.Text || output.SHA256 != a.SHA256 {
			continue
		}
		// Recheck the current immutable copy only. Never open a submitted
		// path or an older attempt, even when two attempts have equal hashes.
		text, err := q.checkedArtifactText(a.NodeID, state.OutputAttemptNo, output)
		if err != nil {
			return workflowArtifactPage{}, err
		}
		if a.AttemptNo != state.OutputAttemptNo {
			for _, ref := range q.s.workflowResults {
				if ref.nodeID == a.NodeID && ref.attempt == a.AttemptNo && q.s.notebook.runs[ref.input.RunID].owner == q.target {
					return workflowArtifactPage{}, driver.NotebookArtifactStale
				}
			}
			return workflowArtifactPage{}, driver.NotebookFailed
		}
		if !slices.Contains(body.TextPorts, a.PortID) {
			return workflowArtifactPage{}, driver.NotebookNotInline
		}
		page := workflowArtifactPage{NodeID: a.NodeID, AttemptNo: a.AttemptNo, ResultSeq: w.ResultSeq(a.NodeID), PortID: a.PortID, SHA256: a.SHA256, Text: text}
		return page.chunk(a.Offset)
	}
	return workflowArtifactPage{}, driver.NotebookFailed
}

func (page workflowArtifactPage) chunk(offset int) (workflowArtifactPage, error) {
	text := page.Text
	if offset < 0 || offset > len(text) || offset < len(text) && !utf8.RuneStart(text[offset]) {
		return workflowArtifactPage{}, driver.NotebookFailed
	}
	page.Offset = offset
	for n := driver.MaxNotebookResultBytes; n > 0; n /= 2 {
		page.Text = handoffExcerpt(text[offset:], n, "")
		if end := offset + len(page.Text); end < len(text) {
			page.NextOffset = end
		}
		raw, err := json.Marshal(page)
		if err == nil && len(raw) <= driver.MaxNotebookResultBytes {
			return page, nil
		}
	}
	return workflowArtifactPage{}, driver.NotebookFailed
}
