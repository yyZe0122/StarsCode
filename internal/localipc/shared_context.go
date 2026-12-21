package localipc

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	MaxSharedContextRefs = 2048
)

type sharedContextHost interface {
	ReadSharedContext(context.Context, ReadSharedContextParams) (ReadSharedContextResult, error)
	UpdateSharedContext(context.Context, UpdateSharedContextParams) error
}

var errSharedContext = errors.New("localipc: invalid shared context")

func sharedContextMethod(m string) bool {
	return m == ReadSharedContext || m == UpdateSharedContext
}

func allowsSharedContext(caps []string) bool { return slices.Contains(caps, GroupCore) }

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
		case "handoff_resume_unverified", string(driver.HandoffHistoryUnverified), "context_withdrawn", CodeResumeUnavailable, CodeResumeUnsupported, "resume_point_missing":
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
	if err := o.takeTurnOverrides(&p.SystemPrompt, &p.SubagentModel, &p.SkipHistoryMedia); err != nil {
		return p, errSharedContext
	}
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
