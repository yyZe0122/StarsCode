package localipc

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const CandidateSwitched = "candidate.switched"

// CandidateNotice is the public prefix as committed at one physical sequence.
// Neither the full declaration nor the private connection binding is sent.
type CandidateNotice struct {
	AdmissionSeq int64           `json:"admission_seq,string"`
	Source       string          `json:"source"`
	Steps        []CandidateStep `json:"steps"`
}

type CandidateStep struct {
	Driver      string `json:"driver"`
	Model       string `json:"model"`
	Effort      string `json:"effort"`
	Reason      string `json:"reason"`
	DuplicateOf int    `json:"duplicate_of,omitempty"`
}

var errCandidate = errors.New("localipc: invalid model candidate notice")

func (n *CandidateNotice) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var v CandidateNotice
	if err != nil || o.decode(map[string]any{
		"admission_seq": (*wireSequence)(&v.AdmissionSeq), "source": &v.Source, "steps": &v.Steps,
	}, nil) != nil || v.Source != "profile" || v.AdmissionSeq < 1 || len(v.Steps) == 0 {
		return errCandidate
	}
	*n = v
	return nil
}

func (s *CandidateStep) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	var v CandidateStep
	if err != nil || o.decode(map[string]any{
		"driver": &v.Driver, "model": (*unicodeText)(&v.Model), "effort": (*unicodeText)(&v.Effort), "reason": &v.Reason,
	}, map[string]any{"duplicate_of": &v.DuplicateOf}) != nil || o["duplicate_of"] != nil && v.DuplicateOf < 1 {
		return errCandidate
	}
	*s = v
	return nil
}

// These are public model keys and effective efforts, never headers, key
// material, data URLs, executable paths or arbitrary diagnostic strings.
var sensitiveCandidate = regexp.MustCompile(
	`(?i)\b(?:authorization|cookie|api-?key|x-auth|(?:x|auth|access|private|api)-token)["']?[ \t]*:[ \t]*["']?[^\s"']` +
		`|-----BEGIN (?:[a-z0-9-]+ )*PRIVATE KEY(?: BLOCK)?-----|data:(?:image|audio|video)/[^,\s]+,`)

// ValidTurnTarget checks a published model and effort pair. An ACP thought
// level is only meaningful for an ordinary root, never a template candidate.
func (s CandidateStep) ValidTurnTarget() bool {
	if s.Driver == providerconfig.ACPDriver {
		return providerconfig.ValidACPThoughtLevel(s.Effort) && workflow.ValidModel(s.Model) &&
			!sensitiveCandidate.MatchString(s.Model)
	}
	return s.validTarget(false)
}

func (s CandidateStep) validTarget(child bool) bool {
	switch s.Driver {
	case driver.NativeID, "codex", "claude":
	case "acp", "antigravity":
		if child {
			return false
		}
	default:
		return false
	}
	b := agentprofile.Binding{Driver: s.Driver, Model: s.Model, Effort: s.Effort}
	return b.Valid() && workflow.ValidModel(s.Model) && !sensitiveCandidate.MatchString(s.Model) &&
		!sensitiveCandidate.MatchString(s.Effort) && !strings.ContainsAny(s.Effort, "\\{}") &&
		!strings.Contains(s.Effort, ":/") && !strings.ContainsFunc(s.Effort, unicode.IsControl)
}

func (s CandidateStep) duplicates(original CandidateStep) bool {
	if original.Reason == "duplicate" || original.Driver != s.Driver || original.Effort != s.Effort {
		return false
	}
	// Only resolved Native aliases can share a target under different keys.
	a, _, _ := driver.SplitModelRef(s.Model)
	b, _, _ := driver.SplitModelRef(original.Model)
	return s.Model == original.Model || s.Driver == driver.NativeID && a == b &&
		original.Reason != "model_missing" && original.Reason != "instance_missing"
}

func (s CandidateStep) Rejected() bool {
	return s.Reason == "rate_limited" || s.Reason == "insufficient_quota"
}

// A page can start mid-call. Once a prefix is visible, only its last
// selection can become a rejection. The rest of that prefix is immutable.
type candidateChain struct {
	run  string
	last *CandidateNotice
}

func (c *candidateChain) accept(run string, seq int64, n *CandidateNotice, first int64) bool {
	if n == nil {
		return true
	}
	if n.AdmissionSeq != seq {
		if prev := c.last; prev != nil {
			i := len(prev.Steps) - 1
			if c.run != run || n.AdmissionSeq != prev.AdmissionSeq || len(n.Steps) <= i ||
				prev.Steps[i].Reason != "selected" || !n.Steps[i].Rejected() || !slices.Equal(prev.Steps[:i], n.Steps[:i]) {
				return false
			}
			replaced := n.Steps[i]
			replaced.Reason = "selected"
			if replaced != prev.Steps[i] || slices.ContainsFunc(n.Steps[i+1:], CandidateStep.Rejected) {
				return false
			}
		} else if n.AdmissionSeq >= first {
			return false // An admission inside the window must have its own prefix.
		}
	}
	c.run, c.last = run, n
	return true
}

func (n *CandidateNotice) valid(kind string, seq int64, state string, child bool) bool {
	if n == nil {
		return kind != CandidateSwitched
	}
	if n.Source != "profile" || len(n.Steps) == 0 || n.AdmissionSeq < 1 || n.AdmissionSeq > seq {
		return false
	}
	initial := kind == "run.started" || kind == "task.admitted"
	exhausted := kind == "run.finished" || kind == "task_end"
	if initial != (seq == n.AdmissionSeq) || !initial && !exhausted && kind != CandidateSwitched ||
		exhausted && (state != "failed" || len(n.Steps) < 2) {
		return false
	}
	rejected := false
	seen := make(map[agentprofile.Binding]bool)
	for i, s := range n.Steps {
		if !s.validTarget(child) || (s.Reason == "duplicate") != (s.DuplicateOf != 0) ||
			(s.Reason == "selected") != (!exhausted && i == len(n.Steps)-1) {
			return false
		}
		b := agentprofile.Binding{Driver: s.Driver, Model: s.Model, Effort: s.Effort}
		if seen[b] && s.Reason != "duplicate" {
			return false
		}
		seen[b] = true
		switch s.Reason {
		case "selected", "instance_missing":
		case "model_missing", "credential_missing":
			if s.Driver != driver.NativeID {
				return false
			}
		case "executable_missing":
			if s.Driver == driver.NativeID {
				return false
			}
		case "duplicate":
			if s.DuplicateOf < 1 || s.DuplicateOf > i || !s.duplicates(n.Steps[s.DuplicateOf-1]) {
				return false
			}
		default:
			if !s.Rejected() || s.Driver != driver.NativeID {
				return false
			}
			rejected = true
		}
	}
	return rejected != initial
}

// Walk one already well-formed value. Only the top-level object needs raw
// fields for the notice checks. Nested objects retain just their key sets.
func readEventValue(d *json.Decoder, raw []byte) (object, error) {
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	var fields object
	switch token {
	case json.Delim('{'):
		fields = make(object)
		for d.More() {
			name, err := d.Token()
			if err != nil {
				return nil, err
			}
			key := name.(string)
			switch key {
			case "media", "media_id", "attachments", "shared", "shared_context", "shared_delivery", "resume_handoff", "resume_point",
				"input_sha256", "tools_sha256", "native_sha256", "sent", "skipped", "import":
				return nil, errSharedContext
			case "candidate", "candidate_count", "candidate_exhausted", "session_binding", "initial_prompt", "fallbacks":
				return nil, errCandidate
			}
			if _, duplicate := fields[key]; duplicate {
				return nil, errCandidate
			}
			start := d.InputOffset()
			if _, err := readEventValue(d, nil); err != nil {
				return nil, err
			}
			var value json.RawMessage
			if raw != nil {
				// The offset after the key precedes the colon and whitespace.
				value = bytes.TrimLeft(raw[start:d.InputOffset()], ": \t\r\n")
			}
			fields[key] = value
		}
	case json.Delim('['):
		for d.More() {
			if _, err := readEventValue(d, nil); err != nil {
				return nil, err
			}
		}
	default:
		return nil, nil
	}
	_, err = d.Token()
	return fields, err
}

// Every payload is public, even when the sibling notice is withheld. Only a
// switch has a closed payload of its own on a connection without the notice.
func (e TreeEvent) validateCandidate() error {
	var p object
	raw := bytes.TrimSpace(e.Payload)
	if raw[0] == '{' || raw[0] == '[' {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var err error
		p, err = readEventValue(d, raw)
		if err != nil {
			return err
		}
	}
	if err := e.takeFailure(p); err != nil {
		return err
	}
	if e.Type == "task.state" && p["reason"] != nil {
		var run, task, state, reason string
		var admission int64
		if p.decode(map[string]any{
			"run_id": &run, "task_id": &task, "admission_seq": &admission, "state": &state, "reason": &reason,
		}, nil) != nil || !hexIDPattern.MatchString(run) || !hexIDPattern.MatchString(task) || task == e.TreeID ||
			admission < 1 || admission >= e.Seq || state != "failed" || !driver.ValidTaskStartReason(reason) {
			return errors.New("localipc: invalid task startup failure reason")
		}
	}
	n := e.Candidate
	if n == nil && e.Type != CandidateSwitched {
		return nil
	}
	var run, task, state string
	if p.take("run_id", &run) != nil || !hexIDPattern.MatchString(run) || p["error"] != nil {
		return errCandidate
	}
	kind := e.Type
	switch kind {
	case CandidateSwitched:
		if p.take("task_id", &task) != nil || !hexIDPattern.MatchString(task) || len(p) != 0 {
			return errCandidate
		}
		if n == nil {
			return nil
		}
	case "run.started", "task.admitted":
		if kind == "task.admitted" {
			if p.take("task_id", &task) != nil || !hexIDPattern.MatchString(task) || task == e.TreeID {
				return errCandidate
			}
		} else if p["task_id"] != nil {
			return errCandidate
		}
		selection, err := parseObject(p["selection"])
		var id, model string
		if err != nil || p["handoff"] != nil || selection.take("driver", &id) != nil || selection.take("model", (*unicodeText)(&model)) != nil ||
			len(n.Steps) == 0 || n.Steps[len(n.Steps)-1].Driver != id || n.Steps[len(n.Steps)-1].Model != model {
			return errCandidate
		}
	case "run.finished":
		if p.take("state", &state) != nil || p["task_id"] != nil {
			return errCandidate
		}
	case "driver.event":
		event, err := parseObject(p["event"])
		var admission int64
		var text *string
		if err != nil || event.decode(map[string]any{"type": &kind, "task_id": &task, "state": &state}, map[string]any{"text": &text}) != nil ||
			kind != "task_end" || !hexIDPattern.MatchString(task) || task == e.TreeID ||
			text != nil && *text != "failed" && *text != "profile_candidates_exhausted" ||
			p.take("admission_seq", &admission) != nil || admission != n.AdmissionSeq {
			return errCandidate
		}
	default:
		return errCandidate
	}
	if !n.valid(kind, e.Seq, state, task != "" && task != e.TreeID) {
		return errCandidate
	}
	return nil
}
