package localipc

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

const (
	SharedContext        = "shared_context"
	ReadSharedContext    = "read_shared_context"
	UpdateSharedContext  = "update_shared_context"
	MaxSharedContextRefs = 2048
)

type sharedContextHost interface {
	ReadSharedContext(context.Context, ReadSharedContextParams) (ReadSharedContextResult, error)
	UpdateSharedContext(context.Context, UpdateSharedContextParams) error
}

type SharedContextTarget struct {
	Driver string `json:"driver"`
	Model  string `json:"model"`
	Action string `json:"action"`
	Mode   string `json:"mode"` // Requested mode resolved by the preview.
}

type ReadSharedContextParams struct {
	PromptLanguage promptlang.Language  `json:"prompt_language,omitempty"`
	Workspace      string               `json:"workspace"`
	TreeID         string               `json:"tree_id"`
	HeadSeq        int64                `json:"head_seq,string"`
	Target         *SharedContextTarget `json:"target,omitempty"`
	RunID          string               `json:"run_id,omitempty"`
	Path           string               `json:"path,omitempty"`
	Keyword        string               `json:"keyword,omitempty"`
	Cursor         string               `json:"cursor,omitempty"`

	MediaOutput bool `json:"-"` // Negotiated by the server for target admission.
	AllowRecall bool `json:"-"`
}

type ReadSharedContextResult struct {
	SharedContext SharedContextPage `json:"shared_context"`
}

type SharedContextPage struct {
	HeadSeq    int64               `json:"head_seq,string"`
	Items      []SharedContextItem `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

type SharedContextItem struct {
	Ref          string `json:"ref"`
	RunID        string `json:"run_id"`
	TaskID       string `json:"task_id"`
	AdmissionSeq int64  `json:"admission_seq,string"`
	Kind         string `json:"kind"`
	State        string `json:"state"`
	Pinned       bool   `json:"pinned"`
	Confirmed    bool   `json:"confirmed"`
	Path         string `json:"path,omitempty"`
	Excerpt      string `json:"excerpt,omitempty"`
}

type UpdateSharedContextParams struct {
	Workspace   string `json:"workspace"`
	TreeID      string `json:"tree_id"`
	BaseHeadSeq int64  `json:"base_head_seq,string"`
	Ref         string `json:"ref"`
	Op          string `json:"op"`
	Text        string `json:"text,omitempty"`
}

type HandoffContext struct {
	InputBytes  int      `json:"input_bytes"`
	InputSHA256 string   `json:"input_sha256"`
	Include     []string `json:"include,omitempty"`
	Exclude     []string `json:"exclude,omitempty"`
	Fresh       bool     `json:"fresh,omitempty"`
}

type HandoffPlan struct {
	Import       *HandoffImportPlan `json:"import,omitempty"`
	Action       string             `json:"action"`
	Reason       string             `json:"reason,omitempty"`
	Sent         []string           `json:"sent"`
	Skipped      []string           `json:"skipped"`
	OmittedCount int                `json:"omitted_count"`
}

type HandoffImportPlan struct {
	Refs   []string `json:"refs"`
	Mode   string   `json:"mode"`
	Model  string   `json:"model,omitempty"`
	Reason string   `json:"reason,omitempty"`
}

var errSharedContext = errors.New("localipc: invalid shared context")

func sharedContextMethod(m string) bool {
	return m == ReadSharedContext || m == UpdateSharedContext
}

func allowsSharedContext(caps []string) bool {
	return slices.Contains(caps, SharedContext) && slices.Contains(caps, TurnSelection) &&
		slices.Contains(caps, TurnHandoff) && slices.Contains(caps, RootHistory) && slices.Contains(caps, TaskHistory)
}

func (h HelloAck) SupportsSharedContext() bool {
	return h.Minor >= 7 && allowsSharedContext(h.Capabilities)
}

func validSharedPath(s string) bool {
	return len(s) <= 1024 && ValidDiffPath(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Every component is a positive, canonical decimal. Versions cannot precede
// their source, and a fixed-head reply cannot cite a future version.
func sharedRef(ref string, head int64) (source int64, ok bool) {
	for i := range 3 {
		part, rest, more := strings.Cut(ref, ":")
		if more != (i < 2) || part == "" || part[0] < '1' || part[0] > '9' {
			return 0, false
		}
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil || i == 1 && (n < source || head > 0 && n > head) {
			return 0, false
		}
		if i == 0 {
			source = n
		}
		ref = rest
	}
	return source, true
}

func validSharedRefs(head int64, a, b []string) bool {
	if len(a)+len(b) > MaxSharedContextRefs {
		return false
	}
	seen := make(map[string]bool, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, ref := range list {
			if _, ok := sharedRef(ref, head); !ok || seen[ref] {
				return false
			}
			seen[ref] = true
		}
	}
	return true
}

func validHandoffAction(action string) bool {
	return action == "open" || action == "resume" || action == "replace"
}

func (p *HandoffContext) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*p = HandoffContext{}
	if err != nil || o.decode(map[string]any{"input_bytes": &p.InputBytes, "input_sha256": &p.InputSHA256},
		map[string]any{"include": &p.Include, "exclude": &p.Exclude, "fresh": &p.Fresh}) != nil ||
		p.InputBytes < 1 || p.InputBytes > driver.MaxHandoffInputBytes || !driver.ValidProfileRevision(p.InputSHA256) ||
		!validSharedRefs(0, p.Include, p.Exclude) {
		return errSharedContext
	}
	return nil
}

func (p *HandoffPlan) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*p = HandoffPlan{}
	if err != nil || o.decode(map[string]any{"action": &p.Action, "sent": &p.Sent, "skipped": &p.Skipped, "omitted_count": &p.OmittedCount},
		map[string]any{"reason": &p.Reason, "import": &p.Import}) != nil || !validHandoffAction(p.Action) || p.OmittedCount < 0 ||
		(p.Action == "replace") != (o["reason"] != nil) || (p.Action == "replace") != (p.Import != nil) ||
		p.Import != nil && len(p.Sent) > 0 {
		return errSharedContext
	}
	if p.Action == "replace" {
		switch p.Reason {
		case "handoff_resume_unverified", "context_withdrawn", "resume_unsupported", "resume_point_missing":
		default:
			return errSharedContext
		}
	}
	return nil
}

func (p HandoffPlan) selected() []string {
	if p.Import != nil {
		return p.Import.Refs
	}
	return p.Sent
}

func (t *SharedContextTarget) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{"driver": &t.Driver, "model": (*unicodeText)(&t.Model), "action": &t.Action, "mode": &t.Mode}, nil) != nil ||
		!driver.ValidMachineID(t.Driver) || !validHandoffAction(t.Action) || !driver.Mode(t.Mode).Valid() {
		return errSharedContext
	}
	if _, _, ok := driver.SplitModelRef(t.Model); !ok {
		return errSharedContext
	}
	return nil
}

func (p ReadSharedContextParams) usesOfficialAuth() bool {
	return p.Target != nil && (PrepareHandoffParams{Driver: p.Target.Driver}).usesOfficialAuth()
}

func decodeReadSharedContext(o object) (ReadSharedContextParams, error) {
	var p ReadSharedContextParams
	if o.decode(map[string]any{"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "head_seq": (*wireSequence)(&p.HeadSeq)},
		map[string]any{"target": &p.Target, "run_id": &p.RunID, "path": (*unicodeText)(&p.Path), "keyword": (*unicodeText)(&p.Keyword),
			"cursor": (*unicodeText)(&p.Cursor), "prompt_language": &p.PromptLanguage}) != nil ||
		p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) || p.HeadSeq <= 0 ||
		o["run_id"] != nil && !hexIDPattern.MatchString(p.RunID) || o["path"] != nil && !validSharedPath(p.Path) ||
		o["keyword"] != nil && strings.TrimSpace(p.Keyword) == "" || o["cursor"] != nil && strings.TrimSpace(p.Cursor) == "" {
		return ReadSharedContextParams{}, errSharedContext
	}
	return p, nil
}

func decodeUpdateSharedContext(o object) (UpdateSharedContextParams, error) {
	var p UpdateSharedContextParams
	if o.decode(map[string]any{"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID, "base_head_seq": (*wireSequence)(&p.BaseHeadSeq),
		"ref": &p.Ref, "op": &p.Op}, map[string]any{"text": (*unicodeText)(&p.Text)}) != nil ||
		p.Workspace == "" || !hexIDPattern.MatchString(p.TreeID) || p.BaseHeadSeq <= 0 || (o["text"] != nil) != (p.Op == "correct") {
		return UpdateSharedContextParams{}, errSharedContext
	}
	if _, ok := sharedRef(p.Ref, p.BaseHeadSeq); !ok {
		return UpdateSharedContextParams{}, errSharedContext
	}
	switch p.Op {
	case "pin", "unpin", "confirm", "withdraw", "exclude", "restore":
	case "correct":
		if len(p.Text) > 4096 || strings.TrimSpace(p.Text) == "" {
			return UpdateSharedContextParams{}, errSharedContext
		}
	default:
		return UpdateSharedContextParams{}, errSharedContext
	}
	return p, nil
}

func (p *SharedContextPage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*p = SharedContextPage{}
	if err != nil || o.decode(map[string]any{"head_seq": (*wireSequence)(&p.HeadSeq), "items": &p.Items}, map[string]any{"next_cursor": (*unicodeText)(&p.NextCursor)}) != nil ||
		p.HeadSeq <= 0 || o["next_cursor"] != nil && (len(p.Items) == 0 || strings.TrimSpace(p.NextCursor) == "") {
		return errSharedContext
	}
	seen := make(map[string]bool, len(p.Items))
	for _, item := range p.Items {
		source, ok := sharedRef(item.Ref, p.HeadSeq)
		if !ok || seen[item.Ref] || item.AdmissionSeq < 1 || item.AdmissionSeq > source {
			return errSharedContext
		}
		seen[item.Ref] = true
	}
	return nil
}

func (i *SharedContextItem) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*i = SharedContextItem{}
	if err != nil || o.decode(map[string]any{"ref": &i.Ref, "run_id": &i.RunID, "task_id": &i.TaskID, "admission_seq": (*wireSequence)(&i.AdmissionSeq),
		"kind": &i.Kind, "state": &i.State, "pinned": &i.Pinned, "confirmed": &i.Confirmed},
		map[string]any{"path": (*unicodeText)(&i.Path), "excerpt": (*unicodeText)(&i.Excerpt)}) != nil ||
		i.State == "excluded" && (i.Pinned || i.Confirmed || o["path"] != nil || o["excerpt"] != nil) ||
		!hexIDPattern.MatchString(i.RunID) || !hexIDPattern.MatchString(i.TaskID) || o["path"] != nil && (i.Kind != "tool" || !validSharedPath(i.Path)) ||
		o["excerpt"] != nil && (len(i.Excerpt) > 4096 || i.Excerpt == "") ||
		i.State != "known" && i.State != "excluded" && i.State != "eligible" {
		return errSharedContext
	}
	switch i.Kind {
	case "input", "steer", "reply", "tool", "child":
		return nil
	}
	return errSharedContext
}
