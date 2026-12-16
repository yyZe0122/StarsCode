package core

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// Only a settlement, never a tool name match against a prior start, supplies
// evidence. The reference is private even on the public copy of the same row.
type sharedEvidence struct {
	Kind  string       `json:"kind"`
	State string       `json:"state"`
	Input *inputRecord `json:"input,omitempty"`
}

func (e *sharedEvidence) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"kind": &e.Kind, "state": &e.State}, map[string]any{"input": &e.Input})
}

type sharedToolDetails struct {
	Path     string `json:"path,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

func sharedToolPermission(kind string) (driver.Permission, bool) {
	switch kind {
	case "read", "search", "web", "view_image", "generate_image", "list_models", "other":
		return 0, true
	case "write", "edit":
		return driver.FileWrite, true
	case "shell":
		return driver.Shell, true
	case "mcp":
		return driver.MCP, true
	}
	return 0, false
}

func validSharedToolState(state string) bool {
	switch state {
	case "completed", "failed", "declined", "interrupted", "unknown":
		return true
	}
	return false
}

func validSharedPath(path string) bool {
	return len(path) <= 1024 && localipc.ValidDiffPath(path) && strings.IndexFunc(path, unicode.IsControl) < 0
}

func (d sharedToolDetails) validFor(kind string) bool {
	if d.Path != "" && (kind != "read" && kind != "write" && kind != "edit" && kind != "search" && kind != "view_image" || !validSharedPath(d.Path)) ||
		d.SHA256 != "" && (d.Path == "" || !ruleHashPattern.MatchString(d.SHA256)) ||
		d.ExitCode != nil && kind != "shell" {
		return false
	}
	switch d.Reason {
	case "", "permission_denied", "not_found", "invalid_input", "timeout", "cancelled", "tool_failed", "failed", "declined", "interrupted", "nonzero_exit":
		return true
	}
	return false
}

type sharedExcerpt struct {
	text   string
	prefix bool
}

func (s *treeState) sharedInput(run, task, kind string, excerpt sharedExcerpt) (*inputRecord, error) {
	body, err := session.NewTreeInput(s.view.TreeID, run, task, s.view.Seq+1, excerpt.text)
	if err != nil {
		return nil, err
	}
	in := inputWithBody(kind, inputRecorded, body)
	in.SharedPrefix = excerpt.prefix
	return in, nil
}

func (c *Core) sharedTool(s *treeState, proof driver.ToolEvidence) *sharedEvidence {
	run, ok := s.shared.runs[s.active]
	if !ok || proof.Kind == "task" {
		return nil
	}
	need, valid := sharedToolPermission(proof.Kind)
	if !valid || !validSharedToolState(proof.State) {
		return &sharedEvidence{Kind: "other", State: "unknown"}
	}
	if need&^s.selection.Permission != 0 {
		return nil
	}
	e := &sharedEvidence{Kind: proof.Kind, State: proof.State}
	detail := sharedToolDetails{proof.Path, proof.SHA256, proof.ExitCode, proof.Reason}
	if run.restricted || proof.State == "unknown" || proof.Kind == "other" || detail == (sharedToolDetails{}) ||
		!detail.validFor(proof.Kind) || c.shouldWithholdInput(proof.Path) || c.shouldWithholdInput(proof.Reason) || c.shouldWithholdInput(proof.SHA256) {
		return e
	}
	text, _ := json.Marshal(detail)
	if len(text) <= sharedPartBytes && !c.shouldWithholdInput(string(text)) {
		e.Input, _ = s.sharedInput(s.active, s.view.TreeID, "tool", sharedExcerpt{text: string(text)})
	}
	return e
}

func (s *treeState) directChild(id string) bool {
	root := s.view.TreeID
	call := s.calls[id]
	return s.schedulerVersion == schedulerVersion && s.nodes[id].parent == root && call.parentSeq == s.calls[root].seq &&
		call.seq > call.parentSeq && s.calls[root].selection.Permission&driver.Task != 0
}

func (s *treeState) canShareChild(id string) bool {
	run, ok := s.shared.runs[s.active]
	return ok && !run.restricted && s.directChild(id) && s.nodes[id].profile == (profileRecord{}) &&
		s.calls[id].started && !s.cancelledScope(id)
}

func (s *treeState) childEvidence(id string, answer sharedExcerpt) *sharedEvidence {
	in, err := s.sharedInput(s.active, id, "child", answer)
	if err != nil {
		return nil
	}
	return &sharedEvidence{Kind: "child", State: completed, Input: in}
}

func (s *treeState) checkSharedEvidence(seq int64, row outputRecord) error {
	e := row.Shared
	if row.Event.ToolEvidence != nil || recallTool(row.Event.Tool) && (row.Event.Text != "" || e != nil) {
		return errInvalidShared
	}
	if e == nil {
		return nil
	}
	run, ok := s.shared.runs[row.RunID]
	if !ok || !s.allowsShared() || row.RunID != s.active || !s.handoffReady() {
		return errInvalidShared
	}
	id := s.outputTaskID(row.Event)
	kind := "tool"
	switch row.Event.Type {
	case "tool_end":
		need, valid := sharedToolPermission(e.Kind)
		if id != s.view.TreeID || row.Event.Tool == "task" || !valid || need&^s.selection.Permission != 0 ||
			!validSharedToolState(e.State) || e.Input != nil && (e.State == "unknown" || e.Kind == "other") {
			return errInvalidShared
		}
	case "task_end":
		if !s.canShareChild(id) || row.Event.State != driver.TaskCompleted || row.Event.Text != completed ||
			e.Kind != "child" || e.State != completed || e.Input == nil || row.AdmissionSeq == nil || *row.AdmissionSeq != s.calls[id].seq {
			return errInvalidShared
		}
		kind = "child"
	default:
		return errInvalidShared
	}
	if in := e.Input; in != nil {
		call := ParentRef{TreeID: s.view.TreeID, RunID: s.active, TaskID: id, Seq: seq}
		if run.restricted || in.State != inputRecorded || in.check(inputVersion, kind, call) != nil || in.Ref.Bytes > sharedPartBytes {
			return errInvalidShared
		}
	}
	return nil
}

func (s *treeState) addSharedEvidence(seq int64, row outputRecord) {
	if row.Event.Type == "task_end" {
		s.addChildSource(seq, row.Event.TaskID, string(row.Event.State), row.Shared)
	} else if e := row.Shared; e != nil {
		need, _ := sharedToolPermission(e.Kind)
		src := sharedSource{seq: seq, run: row.RunID, task: s.view.TreeID, admission: s.calls[s.view.TreeID].seq,
			kind: "tool", tool: e.Kind, status: e.State, requires: need}
		if e.Input != nil {
			src.ref = *e.Input.Ref
		}
		s.shared.add(src)
	}
}

func (s *treeState) addChildSource(seq int64, id, state string, e *sharedEvidence) {
	if _, ok := s.shared.runs[s.active]; !ok || !s.directChild(id) || s.nodes[id].profile != (profileRecord{}) {
		return
	}
	src := sharedSource{seq: seq, run: s.active, task: id, admission: s.calls[id].seq, kind: "child",
		status: state, requires: driver.Task, isolated: s.nodes[id].worktreeOwner != ""}
	if e != nil {
		src.ref, src.prefix = *e.Input.Ref, e.Input.SharedPrefix
	}
	s.shared.add(src)
}

// Do not turn an answer containing a raw transcript or patch into a short
// conclusion by cutting off the incriminating suffix first.
var rawSharedOutput = regexp.MustCompile("(?im)```|~~~|(?:^|\\r)[ \\t>]*(?:\\$ |PS [^>]+>|diff --git |@@ |\\*\\*\\* Begin Patch|--- a/|\\+\\+\\+ b/|(?:command|shell|tool_result|mcp_result|命令|执行命令)[：:]|(?:bash|sh|cmd|powershell|pwsh|curl|wget|sudo|git|npm|go test|go build|cargo|rm|python)[ \\t]+)")

func (c *Core) safeSharedText(text string) bool {
	return utf8.ValidString(text) && strings.TrimSpace(text) != "" && !c.shouldWithholdInput(text)
}

// Whole-source credential checks always come first. Keep only the prose
// preceding a recognizable code block or raw transcript. Never rejoin text
// after the delimiter, including when the block is malformed or unclosed.
func splitSharedProse(text string) sharedExcerpt {
	at := rawSharedOutput.FindStringIndex(text)
	if at == nil {
		return sharedExcerpt{text: text}
	}
	return sharedExcerpt{text: strings.TrimSpace(text[:at[0]]), prefix: true}
}

// Keep no backing string for discarded code or oversized answers. A child
// status always takes more space than the maximum UTF-8 boundary adjustment,
// so the reader can detect truncation without storing a second flag.
func (c *Core) privateSharedProse(text string) sharedExcerpt {
	if !c.safeSharedText(text) {
		return sharedExcerpt{}
	}
	p := splitSharedProse(text)
	p.text = strings.Clone(handoffExcerpt(p.text, sharedPartBytes, ""))
	return p
}

func (src sharedSource) statusText(lang promptlang.Language) string {
	if src.kind == "tool" {
		return src.tool + " " + src.status
	}
	if src.isolated {
		return lang.Text("子任务（独立工作树） ", "Child (separate worktree) ") + src.status
	}
	return lang.Text("子任务 ", "Child ") + src.status
}

func (c *Core) sharedToolText(lang promptlang.Language, src sharedSource, raw string) (string, string, error) {
	var d sharedToolDetails
	if decodeRecordFields([]byte(raw), nil, map[string]any{"path": &d.Path, "sha256": &d.SHA256, "exit_code": &d.ExitCode, "reason": &d.Reason}) != nil ||
		!d.validFor(src.tool) {
		return "", "", errStorage
	}
	text := src.statusText(lang)
	if d.Path != "" {
		text += " path=" + d.Path
	}
	if d.SHA256 != "" {
		text += " sha256=" + d.SHA256
	}
	if d.ExitCode != nil {
		text += fmt.Sprintf(" exit=%d", *d.ExitCode)
	}
	if d.Reason != "" {
		text += " reason=" + d.Reason
	}
	if c.shouldWithholdInput(text) {
		return src.statusText(lang), "", nil
	}
	return text, d.Path, nil
}
