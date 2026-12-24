package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type workflowOutputSource struct {
	port        workflow.Port
	declaration bool
	file        bool
	value       string
}

func (o *workflowOutputSource) UnmarshalJSON(raw []byte) error {
	var text, path json.RawMessage
	if !driver.ValidJSONUnicode(raw) {
		return workflow.ErrInvalid
	}
	if err := decodeRecordFields(raw, map[string]any{
		"port_id": &o.port.PortID, "type_id": &o.port.TypeID, "modality": &o.port.Modality,
	}, map[string]any{"text": &text, "path": &path}); err != nil {
		return workflow.ErrInvalid
	}
	if text == nil && path == nil && (o.port.Modality == agentprofile.Image || o.port.Modality == agentprofile.Video) {
		o.declaration = true
		return nil
	}
	if (text == nil) == (path == nil) {
		return workflow.ErrInvalid
	}
	o.file = path != nil
	if o.file {
		text = path
	}
	if json.Unmarshal(text, &o.value) != nil || !losslessBackendRef(text, o.value) {
		return workflow.ErrInvalid
	}
	return nil
}

func (c *Core) publishWorkflowSeed(ctx context.Context, s *treeState, root ParentRef, outputs json.RawMessage) ([]workflow.Output, error) {
	row, err := c.prepareWorkflowSeed(ctx, s, root, outputs)
	return row.Outputs, err
}

func (c *Core) prepareWorkflowSeed(ctx context.Context, s *treeState, root ParentRef, outputs json.RawMessage) (workflowSeedRecord, error) {
	r := s.workflow
	if r == nil || root != r.Root || !r.Actions().CanSeed {
		return workflowSeedRecord{}, workflow.ErrConflict
	}
	var sources []workflowOutputSource
	if !utf8.Valid(outputs) || json.Unmarshal(outputs, &sources) != nil || len(sources) == 0 {
		return workflowSeedRecord{}, workflow.ErrInvalid
	}
	star, _ := r.Graph.Node(r.Graph.StarID())
	if s.seedMedia != nil {
		i := slices.IndexFunc(sources, func(o workflowOutputSource) bool {
			return o.declaration && o.port.PortID == s.seedPortID
		})
		if i < 0 || !slices.Contains(star.Outputs, sources[i].port) {
			return workflowSeedRecord{}, workflow.ErrInvalid
		}
		sources = slices.Delete(sources, i, i+1)
	}
	row := workflowSeedRecord{Root: recordWorkflowCall(root)}
	// Capture provenance before resolving paths. Equal bytes do not imply
	// that the supervisor supplied those bytes inline.
	if s.taskSummaryEnabled() {
		for _, source := range sources {
			if source.port == taskSummaryPort {
				row.TaskSummarySource = new("text")
				if source.file {
					row.TaskSummarySource = new("path")
				}
				break
			}
		}
	}
	var err error
	row.Outputs, err = c.storeWorkflowOutputs(ctx, s, root, star.NodeID, sources, "", s.seedMedia)
	return row, err
}

func (c *Core) publishWorkflowResult(ctx context.Context, s *treeState, child ParentRef, final string) ([]workflow.Output, string, error) {
	return c.publishWorkflowMediaResult(ctx, s, child, final, nil)
}

// final is the one complete final reply from this successful call. Do not
// recover a publication from events, partial messages or tool results.
// Only the host may supply the current call's generated image or input video.
func (c *Core) publishWorkflowMediaResult(ctx context.Context, s *treeState, child ParentRef, final string, media *providerapi.MediaRef) ([]workflow.Output, string, error) {
	return c.publishPlanet(ctx, s, child, final, media, &workflowResultBody{})
}

func (c *Core) publishPlanet(ctx context.Context, s *treeState, child ParentRef, final string, media *providerapi.MediaRef, body *workflowResultBody, privateInputs ...string) ([]workflow.Output, string, error) {
	r := s.workflow
	if r == nil || r.InFlight == "" {
		return nil, "", driver.TaskParentMismatch
	}
	producer := r.Nodes[r.InFlight]
	if producer.Status != workflow.NodeRunning || producer.CancelRequested ||
		child != (ParentRef{TreeID: r.TreeID, RunID: producer.RunID, TaskID: producer.TaskID, Seq: producer.AdmissionSeq}) {
		return nil, "", driver.TaskParentMismatch
	}
	// An image-only generation can have no text reply. End still requires
	// every declared port and any mandatory structured review.
	if final == "" && media != nil && !media.IsVideo() {
		out, err := c.storeWorkflowOutputs(ctx, s, child, r.InFlight, nil, "", media)
		return out, "", err
	}
	text := strings.TrimSpace(final)
	if text == "" || !utf8.ValidString(text) {
		return nil, "", workflow.ErrInvalid
	}
	required := r.Graph.RequiresReview(r.InFlight)
	raw, err := workflowReplyJSON(text, required)
	if err != nil {
		return nil, "", err
	}
	var sources []workflowOutputSource
	var review *string
	var report optionalJSON
	var feedback string
	var feedbackJSON json.RawMessage
	if raw == nil {
		node, _ := r.Graph.Node(r.InFlight)
		if len(node.Outputs) != 1 || node.Outputs[0].Modality != agentprofile.Text ||
			required || len(text) > workflow.MaxPublicationBytes {
			return nil, "", workflow.ErrInvalid
		}
		sources = []workflowOutputSource{{port: node.Outputs[0], value: text}}
	} else if decodeRecordFields(raw, map[string]any{"outputs": &sources},
		map[string]any{"review": &review, "report": &report, "review_feedback": &feedbackJSON}) != nil ||
		feedbackJSON != nil && (!driver.ValidJSONUnicode(feedbackJSON) || json.Unmarshal(feedbackJSON, &feedback) != nil) {
		return nil, "", workflow.ErrInvalid
	}
	var decision string
	if review != nil {
		if *review != workflow.Approved && *review != workflow.ChangesRequested {
			return nil, "", workflow.ErrInvalid
		}
		// Standalone findings are deliverables. An accidental return from
		// such a node must never manufacture a blocked review decision.
		if required || *review == workflow.Approved {
			decision = *review
		} else if _, err := workflowReplyJSON(text, true); err == nil {
			// A standalone reviewer can explicitly report failure without
			// manufacturing a rework edge. Never infer it from prose.
			body.findingFailed = true
		}
	}
	if required && (decision == workflow.ChangesRequested || feedback != "") {
		if decision != workflow.ChangesRequested || len(feedback) > session.MaxWorkflowFeedbackBytes ||
			strings.ContainsRune(feedback, 0) || !c.safeSharedText(feedback) {
			return nil, "", workflow.ErrInvalid
		}
		body.ReviewFeedback = feedback
	}
	out, err := c.storeWorkflowOutputs(ctx, s, child, r.InFlight, sources, decision, media)
	if err != nil {
		return nil, "", err
	}
	if limit := s.workflowReportLimit(r.Root, r.InFlight); limit != 0 {
		private := append(privateInputs, feedback)
		// File values have already been resolved to immutable text. Preserve
		// their origin even when repeated in a second port or annotation.
		for _, source := range sources {
			if source.file {
				private = append(private, source.value)
			}
		}
		for _, source := range sources {
			if !source.file && !echoesPrivateText(source.value, private) && !strings.ContainsRune(source.value, 0) &&
				!c.shouldWithholdInput(source.value) {
				body.TextPorts = append(body.TextPorts, source.port.PortID)
			}
		}
		if !c.shouldWithholdInput(final) &&
			!slices.ContainsFunc(sources, func(o workflowOutputSource) bool { return c.shouldWithholdInput(o.value) }) {
			body.workflowReport = c.planetAnnotation(report.RawMessage, private, limit)
		}
	}
	return out, decision, nil
}

func echoesPrivateText(text string, private []string) bool {
	for _, comment := range private {
		if comment = strings.TrimSpace(comment); comment != "" && strings.Contains(text, comment) {
			return true
		}
	}
	return false
}

// The annotation is advice. Decode it independently of the required ports
// and decision, and screen complete values before reserving space for gaps.
func (c *Core) planetAnnotation(raw json.RawMessage, private []string, limit int) workflowReport {
	var report workflowReport
	if len(raw) == 0 || !driver.ValidJSONUnicode(raw) {
		return report
	}
	if raw[0] == '{' {
		if decodeRecordFields(raw, nil, map[string]any{
			"summary": &report.Report, "evidence": &report.Evidence, "gaps": &report.Gaps,
		}) != nil {
			return workflowReport{}
		}
	} else if json.Unmarshal(raw, &report.Report) != nil {
		return workflowReport{}
	}
	for _, value := range []string{report.Gaps, report.Evidence, report.Report} {
		if value != "" && (!c.safeSharedText(value) || strings.ContainsRune(value, 0) || echoesPrivateText(value, private)) {
			return workflowReport{}
		}
	}
	return report.excerpt(limit)
}

// A complete JSON value must pass the original publication grammar. Only
// unstructured text may fall back to a single text port.
func workflowReplyJSON(text string, requireReview bool) ([]byte, error) {
	if raw := []byte(text); json.Valid(raw) {
		return raw, nil
	}
	if first, body, ok := strings.Cut(text, "\n"); ok && strings.HasPrefix(first, "```") {
		tag := strings.TrimSpace(first[3:])
		if (tag == "" || strings.EqualFold(tag, "json")) && strings.HasSuffix(body, "\n```") {
			body = strings.TrimSuffix(body, "\n```")
			if strings.Contains(body, "\n```") {
				return nil, workflow.ErrInvalid
			}
			if json.Valid([]byte(body)) {
				return []byte(body), nil
			}
			// A fence can also enclose ordinary text. Preserve the full
			// reply in that case, subject to the single-port checks.
			text = body
		}
	}
	// Never extract a decision out of prose, a partial reply or an example.
	if requireReview {
		return nil, workflow.ErrInvalid
	}
	// Scan once, keeping arrays and quoted braces inside the enclosing
	// value. Never pick one of several possible JSON publications.
	var candidate []byte
	start, depth := 0, 0
	quoted := false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if quoted {
			switch ch {
			case '\\':
				i++
			case '"':
				quoted = false
			}
			continue
		}
		switch ch {
		case '"':
			quoted = depth > 0
		case '{', '[':
			if depth == 0 {
				start = i
			}
			depth++
		case '}', ']':
			if depth == 0 {
				continue
			}
			depth--
			if depth == 0 && text[start] == '{' {
				raw := []byte(text[start : i+1])
				if json.Valid(raw) {
					if candidate != nil {
						return nil, workflow.ErrInvalid
					}
					candidate = raw
				}
			}
		}
	}
	return candidate, nil
}

// Project the host's private reference onto the sole frozen media port.
// Neither the reference nor its storage key belongs in graph metadata.
func (s *treeState) workflowMediaOutput(node workflow.Node, ref providerapi.MediaRef) (workflow.Output, error) {
	if ref.Validate() != nil || !ref.IsVideo() && ref.Bytes > providerapi.MaxImageBytes || ref.TreeID != s.workflow.TreeID || ref.WorkspaceKey != workspaceKey(s.workspaceID) {
		return workflow.Output{}, workflow.ErrInvalid
	}
	modality := agentprofile.Image
	if ref.IsVideo() {
		modality = agentprofile.Video
	}
	for _, p := range node.Outputs {
		if p.Modality != modality {
			continue
		}
		switch {
		case node.Kind == workflow.Star:
			if p.PortID != s.seedPortID || s.seedMedia == nil || ref != *s.seedMedia {
				return workflow.Output{}, workflow.ErrInvalid
			}
		case ref.IsVideo():
			if s.checkWorkflowInputMedia(s.workflow.Nodes[node.NodeID].Inputs, &ref) != nil {
				return workflow.Output{}, workflow.ErrInvalid
			}
		default:
			if _, committed := s.media[ref.MediaID]; committed || ref.MIME != "image/webp" {
				return workflow.Output{}, workflow.ErrInvalid
			}
		}
		return workflow.Output{PortID: p.PortID, TypeID: p.TypeID, Modality: modality, SHA256: ref.SHA256, Bytes: ref.Bytes}, nil
	}
	return workflow.Output{}, workflow.ErrInvalid
}

func (c *Core) storeWorkflowOutputs(ctx context.Context, s *treeState, call ParentRef, nodeID string, sources []workflowOutputSource, review string, media *providerapi.MediaRef) ([]workflow.Output, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := s.workflow
	node, _ := r.Graph.Node(nodeID)
	out := make([]workflow.Output, len(sources))
	if media != nil {
		version, err := s.workflowMediaOutput(node, *media)
		if err != nil {
			return nil, err
		}
		out = append(out, version)
	}
	if len(out) != len(node.Outputs) {
		return nil, workflow.ErrInvalid
	}
	remaining := workflow.MaxPublicationBytes
	for i, source := range sources {
		if source.port.Modality != agentprofile.Text {
			return nil, driver.ModalityUnsupported
		}
		if source.file {
			text, err := c.workflowArtifactFile(ctx, s, call.TaskID, source.value, remaining)
			if err != nil {
				return nil, workflow.ErrInvalid
			}
			sources[i].value = text
		}
		text := sources[i].value
		if len(text) > remaining || !utf8.ValidString(text) {
			return nil, workflow.ErrInvalid
		}
		remaining -= len(text)
		out[i] = workflow.Output{
			PortID: source.port.PortID, TypeID: source.port.TypeID, Modality: source.port.Modality,
			SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(text))), Bytes: len(text),
		}
	}
	// Use the same pure transition as commit/replay for the complete set of
	// ports, version and review. No file is staged for an invalid publication.
	var next *workflow.Runtime
	var err error
	if node.Kind == workflow.Star {
		next, err = r.Seed(r.HeadSeq+1, call, out)
	} else {
		next, err = r.End(r.HeadSeq+1, call, workflow.NodeCompleted, out, review)
	}
	if err != nil {
		return nil, err
	}
	// Only the text prefix belongs in the artifact store.
	for i, source := range sources {
		o := out[i]
		ref := session.TreeArtifactRef{
			TreeID: r.TreeID, NodeID: nodeID, AttemptNo: r.Nodes[nodeID].AttemptNo,
			PortID: o.PortID, SHA256: o.SHA256, Bytes: o.Bytes,
		}
		if err := c.log.WriteTreeArtifact(ctx, ref, source.value); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errStorage
		}
	}
	return next.Nodes[nodeID].Outputs, nil
}

type workflowInputText struct {
	workflow.Input
	Text string `json:"text"`
}

// Keep empty text bodies explicit. Media carries only the pinned version.
func (in workflowInputText) MarshalJSON() ([]byte, error) {
	if in.Modality != agentprofile.Text {
		return json.Marshal(in.Input)
	}
	type body workflowInputText
	return json.Marshal(body(in))
}

// inputs must come from this admission, never from the supervisor or from
// the latest producer state. The returned bodies are private prompt data.
func (c *Core) readWorkflowInputs(ctx context.Context, treeID string, inputs []workflow.Input) ([]workflowInputText, error) {
	return readPinnedInputs(ctx, treeID, inputs, c.log.ReadTreeArtifact)
}

func readPinnedInputs(ctx context.Context, treeID string, inputs []workflow.Input,
	read func(context.Context, session.TreeArtifactRef) (string, error),
) ([]workflowInputText, error) {
	result := make([]workflowInputText, len(inputs))
	var budget workflow.PortBudget
	for i, in := range inputs {
		if !budget.AddInput(in.Modality, in.Bytes) {
			return nil, workflow.ErrInvalid
		}
		result[i].Input = in
		if in.Modality != agentprofile.Text {
			continue
		}
		ref := session.TreeArtifactRef{
			TreeID: treeID, NodeID: in.NodeID, AttemptNo: in.AttemptNo,
			PortID: in.OutputPort, SHA256: in.SHA256, Bytes: in.Bytes,
		}
		text, err := read(ctx, ref)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errStorage
		}
		result[i].Text = text
	}
	return result, nil
}
