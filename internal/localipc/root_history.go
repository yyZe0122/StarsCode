package localipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	RootHistoryPageEvents = 64
	RootHistoryFrameBytes = MaxPayloadBytes // including the four-byte header
)

type RootHistoryParams struct {
	Workspace              string `json:"workspace"`
	TreeID                 string `json:"tree_id"`
	HeadSeq                int64  `json:"head_seq,string"`
	RunID                  string `json:"run_id,omitempty"`
	BeforeSeq              *int64 `json:"before_seq,string,omitempty"`
	AfterSeq               *int64 `json:"after_seq,string,omitempty"`
	IncludeInput           bool   `json:"include_input,omitempty"`
	IncludeMedia           bool   `json:"include_media,omitempty"`
	ModelFallbackNotice    bool   `json:"-"` // Set from the connection, never a request option.
	ProfileModelCandidates bool   `json:"-"`
	Steering               bool   `json:"-"`
}

type RootHistoryResult struct {
	RootHistory RootHistoryPage `json:"root_history"`
}

type RootHistoryPage struct {
	TreeID        string              `json:"tree_id"`
	HeadSeq       int64               `json:"head_seq,string"`
	RunID         string              `json:"run_id,omitempty"`
	Records       []RootHistoryRecord `json:"records"`
	HasMore       bool                `json:"has_more"`
	NextBeforeSeq int64               `json:"next_before_seq,string,omitempty"`
	NextAfterSeq  int64               `json:"next_after_seq,string,omitempty"`
}

type RootHistoryRecord struct {
	Failure   *providerapi.Failure  `json:"failure,omitempty"`
	SteerID   string                `json:"steer_id,omitempty"`
	Steered   bool                  `json:"steered,omitempty"`
	Seq       int64                 `json:"seq,string"`
	At        string                `json:"at"`
	RunID     string                `json:"run_id"`
	Type      string                `json:"type"`
	Candidate *CandidateNotice      `json:"candidate,omitempty"`
	Text      string                `json:"text,omitempty"`
	Tool      string                `json:"tool,omitempty"`
	State     string                `json:"state,omitempty"`
	Reason    string                `json:"reason,omitempty"`
	Input     *HistoryInput         `json:"input,omitempty"`
	Media     *providerapi.MediaRef `json:"media,omitempty"`
}

type rootHistoryHost interface {
	RootHistory(context.Context, RootHistoryParams) (RootHistoryResult, error)
}

// Inspect just the top-level opt-ins before validating any fields, including
// duplicates. The envelope has already been checked as a single JSON value.
func missingHistoryCapability(raw json.RawMessage, input, media bool) bool {
	if input && media {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, _ := d.Token(); token != json.Delim('{') {
		return false
	}
	for d.More() {
		key, _ := d.Token()
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return false
		}
		if key == "include_input" && !input && string(value) == "true" ||
			key == "include_media" && !media && string(value) != "false" {
			return true
		}
	}
	return false
}

func decodeRootHistoryParams(o object) (RootHistoryParams, error) {
	var p RootHistoryParams
	var run *string
	var before, after *wireSequence
	if err := o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "tree_id": &p.TreeID,
		"head_seq": (*wireSequence)(&p.HeadSeq),
	}, map[string]any{
		"run_id": &run, "before_seq": &before, "after_seq": &after, "include_input": &p.IncludeInput, "include_media": &p.IncludeMedia,
	}); err != nil {
		return p, err
	}
	if run != nil {
		if !hexIDPattern.MatchString(*run) {
			return p, errors.New("localipc: invalid run_id")
		}
		p.RunID = *run
	}
	if before != nil && after != nil {
		return p, errors.New("localipc: before_seq and after_seq are mutually exclusive")
	}
	p.BeforeSeq, p.AfterSeq = (*int64)(before), (*int64)(after)
	return p, checkTreeID(p.TreeID)
}

func (p RootHistoryPage) MarshalJSON() ([]byte, error) {
	if p.Records == nil {
		p.Records = []RootHistoryRecord{}
	}
	type page RootHistoryPage
	return json.Marshal(page(p))
}

func (p *RootHistoryPage) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	_, hasRun := o["run_id"]
	_, hasBefore := o["next_before_seq"]
	_, hasAfter := o["next_after_seq"]
	if err := o.decode(map[string]any{
		"tree_id": &p.TreeID, "head_seq": (*wireSequence)(&p.HeadSeq),
		"records": &p.Records, "has_more": &p.HasMore,
	}, map[string]any{
		"run_id": &p.RunID, "next_before_seq": (*wireSequence)(&p.NextBeforeSeq),
		"next_after_seq": (*wireSequence)(&p.NextAfterSeq),
	}); err != nil {
		return err
	}
	if hasRun && p.RunID == "" || hasBefore && p.NextBeforeSeq == 0 || hasAfter && p.NextAfterSeq == 0 {
		return errors.New("localipc: empty optional root history field")
	}
	return p.validate()
}

func (r *RootHistoryRecord) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	*r = RootHistoryRecord{}
	if err := o.take("type", &r.Type); err != nil {
		return err
	}
	required := map[string]any{"seq": (*wireSequence)(&r.Seq), "at": &r.At, "run_id": &r.RunID}
	optional := historyDisplayFields(r.Type, &r.Text, &r.Tool)
	switch r.Type {
	case "run.started":
		optional = map[string]any{"input": &r.Input, "candidate": &r.Candidate, "steered": &r.Steered}
	case SteerApplied:
		required["steer_id"] = &r.SteerID
		optional = map[string]any{"input": &r.Input}
	case CandidateSwitched:
		required["candidate"] = &r.Candidate
	case "run.finished":
		required["state"] = &r.State
		optional = map[string]any{"candidate": &r.Candidate, "reason": &r.Reason, "failure": &r.Failure}
		if o["media"] != nil {
			ref, err := decodeMediaRef(o["media"])
			if err != nil {
				return err
			}
			r.Media = &ref
			delete(o, "media")
		}
	}
	if err := o.decode(required, optional); err != nil {
		return err
	}
	if r.Failure != nil && r.State != "failed" {
		return errors.New("failure requires a failed run")
	}
	if o["steered"] != nil && !r.Steered {
		return errSteering
	}
	return nil
}

func historyDisplayFields(kind string, text, tool *string) map[string]any {
	switch kind {
	case "delta", "thinking", "assistant_end", driver.ModelFallback:
		return map[string]any{"text": (*unicodeText)(text)}
	case "tool_start", "tool_progress", "tool_end":
		return map[string]any{"text": (*unicodeText)(text), "tool": (*unicodeText)(tool)}
	}
	return nil
}

func (p RootHistoryParams) matches(value any) bool {
	result, ok := value.(RootHistoryResult)
	return ok && result.Matches(p)
}

// Matches binds input, media and notices to this page request and connection.
func (v RootHistoryResult) Matches(p RootHistoryParams) bool {
	page := v.RootHistory
	if page.TreeID != p.TreeID || page.HeadSeq != p.HeadSeq || page.RunID != p.RunID ||
		!v.matchesOptions(p.IncludeInput, p.IncludeMedia, p.ModelFallbackNotice, p.ProfileModelCandidates, p.Steering) {
		return false
	}
	if !p.IncludeInput && !p.IncludeMedia && !p.ProfileModelCandidates || page.NextBeforeSeq == 0 {
		return true
	}
	// A selected run can start or finish inside the requested window.
	return (p.BeforeSeq == nil || page.NextAfterSeq < *p.BeforeSeq) &&
		(p.AfterSeq == nil || page.NextBeforeSeq > *p.AfterSeq)
}

func (v RootHistoryResult) matchesOptions(input, media, notices, candidates, steering bool) bool {
	for _, r := range v.RootHistory.Records {
		if (r.Input != nil) != (input && (r.Type == "run.started" || r.Type == SteerApplied)) || !steering && (r.Type == SteerApplied || r.Steered) || r.Media != nil && !media ||
			r.Type == driver.ModelFallback && !notices || r.Candidate != nil && !candidates {
			return false
		}
	}
	return true
}

func (p RootHistoryPage) validate() error {
	if !hexIDPattern.MatchString(p.TreeID) || p.HeadSeq < 1 ||
		p.RunID != "" && !hexIDPattern.MatchString(p.RunID) {
		return errors.New("localipc: invalid root history identity or head")
	}
	if !validHistoryRange(p.HeadSeq, p.NextBeforeSeq, p.NextAfterSeq, p.HasMore, len(p.Records)) {
		return errors.New("localipc: invalid root history covered range")
	}
	previous := p.NextBeforeSeq - 1
	var chain candidateChain
	var start int64
	for _, record := range p.Records {
		if record.Seq <= previous || record.Seq > p.NextAfterSeq || !validTimestamp(record.At) ||
			!hexIDPattern.MatchString(record.RunID) || p.RunID != "" && p.RunID != record.RunID {
			return errors.New("localipc: invalid root history record position or identity")
		}
		if err := record.validateContent(); err != nil {
			return err
		}
		if record.Type == "run.started" {
			start = record.Seq
		}
		if record.Candidate != nil && start != 0 && record.Candidate.AdmissionSeq != start ||
			!chain.accept(record.RunID, record.Seq, record.Candidate, p.NextBeforeSeq) {
			return errCandidate
		}
		if ref := record.Media; ref != nil && (record.Type != "run.finished" || record.State != string(driver.TaskCompleted) ||
			ref.TreeID != p.TreeID || ref.IsVideo() || ref.Validate() != nil) {
			return errMediaResult
		}
		previous = record.Seq
	}
	return nil
}

func validHistoryRange(head, first, last int64, more bool, count int) bool {
	if first == 0 && last == 0 {
		return !more && count == 0
	}
	return first > 0 && last >= first && last <= head && last-first < RootHistoryPageEvents && int64(count) <= last-first+1
}

func (r RootHistoryRecord) validateContent() error {
	if r.Failure != nil && (r.Type != "run.finished" || r.State != "failed" || !r.Failure.Valid()) {
		return errors.New("invalid root history failure")
	}
	if r.Reason != "" && (r.Type != "run.finished" || r.State != string(driver.TaskFailed) || r.Reason != string(driver.OfficialPermissionUnavailable)) {
		return errors.New("localipc: invalid root failure reason")
	}
	if !r.Candidate.valid(r.Type, r.Seq, r.State, false) {
		return errCandidate
	}
	if r.Steered && r.Type != "run.started" || r.Type != SteerApplied && r.SteerID != "" || r.Type == SteerApplied && (!validRequestID(r.SteerID) || r.Input != nil && r.Input.Bytes > HistoryInputInlineBytes) {
		return errSteering
	}
	if r.Input != nil {
		if r.Type != "run.started" && r.Type != SteerApplied || r.Input.Kind != "user" {
			return errors.New("localipc: invalid root history input")
		}
		if err := r.Input.validate(); err != nil {
			return err
		}
	}
	switch r.Type {
	case "run.started", CandidateSwitched, SteerApplied:
		if r.Text == "" && r.Tool == "" && r.State == "" {
			return nil
		}
	case "run.finished":
		if r.Text == "" && r.Tool == "" && driver.TaskTerminal(r.State).Valid() {
			return nil
		}
	default:
		if r.State == "" {
			return validateHistoryDisplay(r.Type, r.Text, r.Tool)
		}
	}
	return errors.New("localipc: invalid root history record content")
}

func validateHistoryDisplay(kind, text, tool string) error {
	switch kind {
	case driver.ModelFallback:
		if (driver.Event{Type: kind, Text: text, Tool: tool}).IsModelFallback() {
			return nil
		}
	case "delta", "thinking", "assistant_end":
		if tool == "" {
			return checkFrameStrings(text)
		}
	case "tool_start", "tool_progress", "tool_end":
		if tool != "ask_user" || text == "" {
			return checkFrameStrings(text, tool)
		}
	}
	return errors.New("localipc: invalid history display fields")
}
