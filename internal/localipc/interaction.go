package localipc

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type unicodeText string

func (a *unicodeText) UnmarshalJSON(raw []byte) error {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return err
	}
	// The legacy JSON decoder substitutes U+FFFD for a lone surrogate.
	// Preserve literal U+FFFD, but reject malformed Unicode escapes.
	if strings.ContainsRune(text, utf8.RuneError) && !pairedSurrogates(raw) {
		return errors.New("localipc: invalid Unicode escape in text")
	}
	*a = unicodeText(text)
	return nil
}

func pairedSurrogates(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		unit, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		switch {
		case 0xdc00 <= unit && unit <= 0xdfff:
			return false
		case 0xd800 <= unit && unit <= 0xdbff:
			if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
				return false
			}
			low, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
			if low < 0xdc00 || low > 0xdfff {
				return false
			}
			i += 6
		}
	}
	return true
}

const (
	ApprovalKind = "approval"
	QuestionKind = "question"
)

var errQuestion = errors.New("localipc: invalid question")

// Only a method's public code may cross the wire. Host diagnostics can
// contain a native key, a prompt or an answer even on a rejected command.
func questionError(method string, err error) error {
	if err == nil {
		return nil
	}
	var code CommandError
	if errors.As(err, &code) && slices.Contains(Methods[method].Errors, string(code)) {
		return code
	}
	return CommandError(CodeCommandFailed)
}

// QuestionKey names a zero-based position within one committed request.
func QuestionKey(id string, index int) string {
	return id + "." + strconv.Itoa(index+1)
}

// QuestionResult checks a receipt retrieved for answer_question. The generic
// receipt decoder accepts results for other commands, which cannot unlock a group.
func (r CommandReceipt) QuestionResult(id string) error {
	if r.State == "done" && r.ValidateFor(id) == nil {
		frame, _ := decodeFrame([]byte(r.Reply))
		switch reply := frame.(type) {
		case Result:
			if _, ok := reply.Value.(Empty); ok {
				return nil
			}
		case Error:
			if reply.Code != "not_found" && slices.Contains(Methods[methodQuestion].Errors, reply.Code) {
				return Error{RequestID: id, Code: reply.Code}
			}
		}
	}
	return Error{RequestID: id, Code: CodeRunUnresolved}
}

func validQuestionGroup(id string, count int) bool {
	seq, err := strconv.ParseInt(id, 10, 64)
	return err == nil && seq > 0 && strconv.FormatInt(seq, 10) == id && count >= 2 && count <= 4
}

func (p QuestionParams) valid() bool {
	if p.Answers == nil {
		return driver.ValidQuestionAnswer(p.Answer)
	}
	if p.Answer != "" || !validQuestionGroup(p.QuestionID, len(p.Answers)) {
		return false
	}
	for i, answer := range p.Answers {
		if answer.Key != QuestionKey(p.QuestionID, i) || !driver.ValidQuestionAnswer(answer.Answer) {
			return false
		}
	}
	return true
}

func (a *QuestionAnswer) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"key": (*unicodeText)(&a.Key), "answer": (*unicodeText)(&a.Answer),
	}, nil) != nil {
		return errQuestion
	}
	return nil
}

func decodeQuestionParams(o object) (QuestionParams, error) {
	var p QuestionParams
	fields := map[string]any{
		"tree_id": &p.TreeID, "task_id": &p.TaskID, "question_id": (*unicodeText)(&p.QuestionID),
	}
	if o["answers"] != nil {
		fields["answers"] = &p.Answers
	} else {
		fields["answer"] = (*unicodeText)(&p.Answer)
	}
	if o.decode(fields, nil) != nil || !p.valid() {
		return p, errQuestion
	}
	return p, checkTreeID(p.TreeID)
}

// A null element must not become an empty description or option.
type questionStrings []string

func (s *questionStrings) UnmarshalJSON(raw []byte) error {
	var values []*string
	if json.Unmarshal(raw, &values) != nil || len(values) > 12 {
		return errQuestion
	}
	*s = make(questionStrings, len(values))
	for i, value := range values {
		if value == nil {
			return errQuestion
		}
		(*s)[i] = *value
	}
	return nil
}

func questionOptions(options, descriptions *[]string, choiceOnly *bool, separator *string) map[string]any {
	return map[string]any{
		"options": (*questionStrings)(options), "descriptions": (*questionStrings)(descriptions),
		"choice_only": choiceOnly, "answer_separator": separator,
	}
}

// QuestionAt provides a common view for single questions and ordered groups.
func (d InteractionDetail) QuestionAt(index int) InteractionQuestion {
	if d.Questions != nil {
		return d.Questions[index]
	}
	return InteractionQuestion{
		Question: d.Question, Options: d.Options, Descriptions: d.Descriptions, Multiple: *d.Multiple,
		ChoiceOnly: d.ChoiceOnly, AnswerSeparator: d.AnswerSeparator,
	}
}

func (q *InteractionQuestion) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	*q = InteractionQuestion{}
	if err != nil || o.decode(map[string]any{
		"key": &q.Key, "question": &q.Question, "multiple": &q.Multiple,
	}, questionOptions(&q.Options, &q.Descriptions, &q.ChoiceOnly, &q.AnswerSeparator)) != nil ||
		!q.valid(o) || q.Multiple && q.AnswerSeparator == "" {
		return errQuestion
	}
	return nil
}

func (q InteractionQuestion) valid(o object) bool {
	if strings.TrimSpace(q.Question) == "" || len(q.Question) > 4<<10 || len(q.Options) > 12 ||
		q.Descriptions != nil && len(q.Descriptions) != len(q.Options) ||
		o["choice_only"] != nil && (!q.ChoiceOnly || q.Multiple || len(q.Options) == 0) ||
		o["answer_separator"] != nil && (q.AnswerSeparator != ", " || !q.Multiple || len(q.Options) < 2 || len(q.Options) > 4) {
		return false
	}
	for _, option := range q.Options {
		if len(option) > 512 || q.ChoiceOnly && strings.TrimSpace(option) == "" {
			return false
		}
	}
	for _, description := range q.Descriptions {
		if len(description) > 4<<10 {
			return false
		}
	}
	return true
}

func (p InteractionParams) matches(value any) bool {
	v, ok := value.(InteractionResult)
	return ok && v.Interaction.InteractionParams == p
}

type interactionHost interface {
	GetInteraction(InteractionParams) (InteractionResult, error)
}

func interactionMethod(method string) bool {
	return method == GetInteraction || method == methodApproval || method == methodQuestion
}

func decodeInteractionParams(o object) (InteractionParams, error) {
	var p InteractionParams
	if err := o.decode(map[string]any{
		"tree_id": &p.TreeID, "task_id": &p.TaskID, "kind": &p.Kind, "id": &p.ID,
	}, nil); err != nil {
		return p, err
	}
	return p, checkTreeID(p.TreeID)
}

func (l *LineageEntry) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	if err := o.decode(map[string]any{
		"task_id": &l.TaskID, "admission_seq": (*wireSequence)(&l.AdmissionSeq),
	}, nil); err != nil {
		return err
	}
	if !hexIDPattern.MatchString(l.TaskID) || l.AdmissionSeq <= 0 {
		return errors.New("localipc: invalid interaction lineage entry")
	}
	return nil
}

func (d *InteractionDetail) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil {
		return err
	}
	*d = InteractionDetail{}
	if err := o.take("kind", &d.Kind); err != nil {
		return err
	}
	required := map[string]any{
		"tree_id": &d.TreeID, "task_id": &d.TaskID, "id": &d.ID,
		"run_id": &d.RunID, "lineage": &d.Lineage,
	}
	var optional map[string]any
	var media []json.RawMessage
	switch d.Kind {
	case ApprovalKind:
		required["effects"], required["summary"] = &d.Effects, &d.Summary
		optional = map[string]any{"media": &media}
	case QuestionKind:
		if !driver.ValidJSONUnicode(raw) {
			return errQuestion
		}
		if o["questions"] != nil {
			required["questions"] = &d.Questions
		} else {
			required["question"], required["multiple"] = &d.Question, &d.Multiple
			optional = questionOptions(&d.Options, &d.Descriptions, &d.ChoiceOnly, &d.AnswerSeparator)
		}
	default:
		return errors.New("localipc: unknown interaction kind")
	}
	if err := o.decode(required, optional); err != nil {
		return err
	}
	if !hexIDPattern.MatchString(d.TreeID) || !hexIDPattern.MatchString(d.RunID) ||
		len(d.Lineage) == 0 || d.Lineage[0].TaskID != d.TreeID ||
		d.Lineage[len(d.Lineage)-1].TaskID != d.TaskID || !validLabel(d.ID) {
		return errors.New("localipc: invalid interaction identity")
	}
	if d.Questions != nil {
		if !validQuestionGroup(d.ID, len(d.Questions)) {
			return errQuestion
		}
		for i, q := range d.Questions {
			if q.Key != QuestionKey(d.ID, i) {
				return errQuestion
			}
		}
	} else if d.Kind == QuestionKind && !d.QuestionAt(0).valid(o) {
		return errQuestion
	}
	if media != nil && len(media) == 0 {
		return errMediaResult
	}
	for _, item := range media {
		ref, err := decodeMediaRef(item)
		if err != nil || ref.TreeID != d.TreeID {
			return errMediaResult
		}
		d.Media = append(d.Media, ref)
	}
	return nil
}

func checkInteractionDetail(d InteractionDetail) error {
	for _, entry := range d.Lineage {
		if err := checkFrameStrings(entry.TaskID); err != nil {
			return err
		}
	}
	if err := checkFrameStrings(d.Options...); err != nil {
		return err
	}
	if err := checkFrameStrings(d.Descriptions...); err != nil {
		return err
	}
	for _, q := range d.Questions {
		if checkFrameStrings(q.Key, q.Question, q.AnswerSeparator) != nil || checkFrameStrings(q.Options...) != nil || checkFrameStrings(q.Descriptions...) != nil {
			return errFrameUTF8
		}
	}
	return checkFrameStrings(d.TreeID, d.RunID, d.TaskID, d.Kind, d.ID, d.Summary, d.Question, d.AnswerSeparator)
}
