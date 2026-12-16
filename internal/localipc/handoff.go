package localipc

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
)

const (
	TurnHandoff    = "turn_handoff"
	PrepareHandoff = "prepare_handoff"
	GetTurnHandoff = "get_turn_handoff"

	HandoffPending     = "pending"
	HandoffApplied     = "applied"
	HandoffUnconfirmed = "unconfirmed"

	// JSON payloads, excluding the length header. Only the two user strings
	// can use the extra space, at up to six encoded bytes per UTF-8 byte.
	MaxHandoffPreviewPayloadBytes = MaxPayloadBytes + 6*driver.MaxHandoffBytes
	MaxHandoffStartPayloadBytes   = MaxHandoffPreviewPayloadBytes + 6*driver.MaxHandoffInputBytes
)

type PrepareHandoffParams struct {
	PromptLanguage promptlang.Language `json:"prompt_language,omitempty"`
	Workspace      string              `json:"workspace"`
	TreeID         string              `json:"tree_id"`
	Driver         string              `json:"driver"`
	Model          string              `json:"model"`
	Provider       *string             `json:"provider,omitempty"`
	Mode           *string             `json:"mode,omitempty"`
	Effort         *string             `json:"effort,omitempty"`
	Body           *string             `json:"body,omitempty"`
	Context        *HandoffContext     `json:"context,omitempty"`

	NoProfileCandidates bool `json:"-"`
	NoAntigravity       bool `json:"-"`
	NoInputHistory      bool `json:"-"`
	AllowRecall         bool `json:"-"`
	MediaOutput         bool `json:"-"`
	VideoInput          bool `json:"-"`
	history             *historyReply
}

// BindHandoffTree pins the preview's generation. Core calls it under the
// tree lock after a possible cold Seed. Direct host calls have no IPC reply.
func (s *Server) BindHandoffTree(p PrepareHandoffParams) bool {
	if p.history == nil {
		return true
	}
	value, ok := s.trees.Load(p.TreeID)
	if !ok {
		return false
	}
	if p.history.tree == nil {
		p.history.tree = value.(*tree)
	}
	return p.history.tree == value
}

type HandoffConfirmation struct {
	Context            *HandoffContext `json:"context,omitempty"`
	Action             string          `json:"action,omitempty"`
	ConfirmNew         bool            `json:"confirm_new,omitempty"`
	Confirmed          bool            `json:"confirmed"`
	BaseSeq            int64           `json:"base_seq,string"`
	Body               string          `json:"body"`
	ConfirmationSHA256 string          `json:"confirmation_sha256"`
}

type HandoffSelection struct {
	Driver        string `json:"driver"`
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Role          string `json:"role"`
	RequestedMode string `json:"requested_mode"`
	Mode          string `json:"effective_mode"`
	Permission    uint8  `json:"effective_permission"`
	BackendRef    string `json:"backend_ref,omitempty"`
}

type HandoffBinding struct {
	Seq       int64            `json:"seq,string"`
	Selection HandoffSelection `json:"selection"`
}

type HandoffMetadata struct {
	Source             HandoffBinding   `json:"source"`
	Target             HandoffSelection `json:"target"`
	BaseSeq            int64            `json:"base_seq,string"`
	Bytes              int              `json:"bytes"`
	SHA256             string           `json:"sha256"`
	ConfirmationSHA256 string           `json:"confirmation_sha256"`
}

type PrepareHandoffResult struct {
	HandoffMetadata
	Plan *HandoffPlan `json:"plan,omitempty"`
	Body string       `json:"body"`
}

type TurnHandoffRecord struct {
	HandoffMetadata
	Import    *HandoffImport `json:"import,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	State     string         `json:"state"`
	Effective HandoffBinding `json:"effective_binding"`
}

type HandoffImport struct {
	Mode   string               `json:"mode"`
	Model  string               `json:"model,omitempty"`
	Result *HandoffImportResult `json:"result,omitempty"`
}

type HandoffImportResult struct {
	Mode      string `json:"mode"`
	Attempted bool   `json:"attempted"`
	Reason    string `json:"reason,omitempty"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
}

type TurnHandoffResult struct {
	Handoff *TurnHandoffRecord `json:"handoff"`
}

type handoffHost interface {
	PrepareHandoff(PrepareHandoffParams) (PrepareHandoffResult, error)
	GetTurnHandoff(RunParams) (TurnHandoffResult, error)
}

func handoffQuery(method string) bool {
	return method == PrepareHandoff || method == GetTurnHandoff
}

func validHandoffBody(body string) bool {
	_, err := driver.NewHandoff(body)
	return err == nil
}

func (p StartTurnParams) handoffError() string {
	if !p.Handoff.Confirmed || !validHandoffBody(p.Handoff.Body) {
		return string(driver.InvalidHandoff)
	}
	if len(p.Input) > driver.MaxHandoffInputBytes || strings.TrimSpace(p.Input) == "" {
		return "invalid_input"
	}
	if ctx := p.Handoff.Context; ctx != nil && (ctx.InputBytes != len(p.Input) || ctx.InputSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(p.Input)))) {
		return string(driver.InvalidHandoff)
	}
	return ""
}

func decodePrepareHandoff(o object) (PrepareHandoffParams, error) {
	var p PrepareHandoffParams
	var body *unicodeText
	if !validHandoffTargetText(o) {
		return p, errFrameUTF8
	}
	if err := o.decode(map[string]any{"workspace": &p.Workspace, "tree_id": &p.TreeID, "driver": &p.Driver, "model": &p.Model},
		map[string]any{"provider": &p.Provider, "mode": &p.Mode, "effort": &p.Effort, "body": &body, "context": &p.Context,
			"prompt_language": &p.PromptLanguage}); err != nil {
		return p, err
	}
	if p.Effort != nil && !pairedSurrogates(o["effort"]) {
		return p, errFrameUTF8
	}
	if body != nil {
		p.Body = new(string(*body))
	}
	return p, checkTreeID(p.TreeID)
}

// The preview and its confirmation must address the exact same recipient.
// Do not let encoding/json replace a malformed UTF-16 escape with U+FFFD.
func validHandoffTargetText(o object) bool {
	for _, key := range []string{"workspace", "driver", "provider", "model", "mode"} {
		if !pairedSurrogates(o[key]) {
			return false
		}
	}
	return true
}

// Keep quotes, field names, and all whitespace in the ordinary envelope.
// The typed decoders below still require valid Unicode strings.
func encodedTextBytes(raw []byte) int {
	if len(raw) < 2 || raw[0] != '"' {
		return 0
	}
	return len(raw) - 2
}

func (p *HandoffConfirmation) decode(raw []byte, withoutInput int) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if withoutInput-encodedTextBytes(o["body"]) > MaxPayloadBytes {
		return ErrFrameSize
	}
	*p = HandoffConfirmation{}
	if err := o.decode(map[string]any{
		"base_seq": (*wireSequence)(&p.BaseSeq), "body": (*unicodeText)(&p.Body), "confirmation_sha256": &p.ConfirmationSHA256,
	}, map[string]any{"confirmed": &p.Confirmed, "context": &p.Context, "action": &p.Action, "confirm_new": &p.ConfirmNew}); err != nil {
		return err
	}
	if p.Context == nil {
		if o["action"] != nil || o["confirm_new"] != nil {
			return errSharedContext
		}
		return nil
	}
	if !p.Confirmed || p.BaseSeq < 1 || !driver.ValidProfileRevision(p.ConfirmationSHA256) ||
		!validHandoffAction(p.Action) || (p.Action == "replace") != p.ConfirmNew ||
		o["confirm_new"] != nil && !p.ConfirmNew || p.Context.Fresh && !p.ConfirmNew ||
		!validSharedRefs(p.BaseSeq, p.Context.Include, p.Context.Exclude) {
		return errSharedContext
	}
	return nil
}

func (p *HandoffConfirmation) UnmarshalJSON(raw []byte) error {
	return p.decode(raw, 0)
}

func (s *HandoffSelection) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if !pairedSurrogates(raw) {
		return errFrameUTF8
	}
	return o.decode(map[string]any{
		"driver": &s.Driver, "provider": &s.Provider, "model": &s.Model, "role": (*unicodeText)(&s.Role),
		"requested_mode": &s.RequestedMode, "effective_mode": &s.Mode, "effective_permission": &s.Permission,
	}, map[string]any{"backend_ref": &s.BackendRef})
}

func (b *HandoffBinding) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	return o.decode(map[string]any{"seq": (*wireSequence)(&b.Seq), "selection": &b.Selection}, nil)
}

func (m *HandoffMetadata) fields() map[string]any {
	return map[string]any{
		"source": &m.Source, "target": &m.Target, "base_seq": (*wireSequence)(&m.BaseSeq),
		"bytes": &m.Bytes, "sha256": &m.SHA256, "confirmation_sha256": &m.ConfirmationSHA256,
	}
}

func decodePreparedHandoff(o object) (PrepareHandoffResult, error) {
	var p PrepareHandoffResult
	fields := p.HandoffMetadata.fields()
	fields["body"] = (*unicodeText)(&p.Body)
	if err := o.decode(fields, map[string]any{"plan": &p.Plan}); err != nil {
		return p, err
	}
	if plan := p.Plan; plan != nil && (p.BaseSeq < 1 || p.Source.Seq < 1 || p.Source.Seq > p.BaseSeq ||
		!driver.ValidProfileRevision(p.ConfirmationSHA256) || !validSharedRefs(p.BaseSeq, plan.selected(), plan.Skipped)) {
		return PrepareHandoffResult{}, errSharedContext
	}
	body, err := driver.NewHandoff(p.Body)
	if err != nil || p.Bytes != body.Bytes() || p.SHA256 != body.SHA256() {
		return PrepareHandoffResult{}, errors.New("localipc: invalid handoff preview")
	}
	return p, nil
}

func (r *TurnHandoffRecord) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	fields := r.HandoffMetadata.fields()
	fields["state"], fields["effective_binding"] = &r.State, &r.Effective
	r.Reason, r.Import = "", nil
	if err := o.decode(fields, map[string]any{"reason": &r.Reason, "import": &r.Import}); err != nil {
		return err
	}
	if o["reason"] != nil && (r.State != HandoffUnconfirmed || r.Reason != "handoff_resume_unverified" &&
		r.Reason != string(driver.HandoffContextOverflow) && r.Reason != string(driver.HandoffUnconfirmed)) {
		return errSharedContext
	}
	if r.Source.Seq < 1 || r.Source.Seq > r.BaseSeq || r.Bytes < 1 || r.Bytes > driver.MaxHandoffBytes ||
		!driver.ValidProfileRevision(r.SHA256) || !driver.ValidProfileRevision(r.ConfirmationSHA256) ||
		r.Import != nil && (r.Reason == "handoff_resume_unverified" || r.State == HandoffApplied && r.Import.Result == nil) {
		return errSharedContext
	}
	switch r.State {
	case HandoffPending, HandoffUnconfirmed:
		if r.Effective != r.Source {
			return errSharedContext
		}
	case HandoffApplied:
		if r.Effective.Seq <= r.BaseSeq || r.Effective.Selection != r.Target || r.Target.BackendRef == "" {
			return errSharedContext
		}
	default:
		return errors.New("localipc: invalid handoff delivery state")
	}
	return nil
}

func checkHandoffSelection(s HandoffSelection) error {
	return checkFrameStrings(s.Driver, s.Provider, s.Model, s.Role, s.RequestedMode, s.Mode, s.BackendRef)
}

func checkHandoffMetadata(m HandoffMetadata) error {
	if err := checkHandoffSelection(m.Source.Selection); err != nil {
		return err
	}
	if err := checkHandoffSelection(m.Target); err != nil {
		return err
	}
	return checkFrameStrings(m.SHA256, m.ConfirmationSHA256)
}
