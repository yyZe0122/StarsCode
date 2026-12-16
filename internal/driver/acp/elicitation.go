package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const elicitationMethod = "elicitation/create"

type elicitationForm struct {
	instance, tool string
	fields         []formField
}

type formField struct {
	name, kind string
	required   bool
	question   driver.Question
	choices    []string
	min, max   *float64
}

type formAnswer struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitzero"`
}

func formResult(id json.RawMessage, result formAnswer) any {
	return struct {
		Version string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  formAnswer      `json:"result"`
	}{rpcVersion, id, result}
}

func (p *promptTurn) enqueueForm(m rpcMessage, ref string, active bool) promptEnd {
	invalid := promptEnd{err: errClientRequest, rejectID: m.id, invalidParams: true}
	if !active || !p.canAsk || len(p.pending) >= maxPendingApprovals || len(m.params) > 32<<10 {
		return invalid
	}
	params, valid := permissionFields(m, ref)
	mode, _ := readString(params["mode"])
	if !valid || mode != "form" || !formKeys(params, "sessionId", "toolCallId", "message", "mode", "requestedSchema") {
		return invalid
	}
	form := &elicitationForm{instance: p.instance}
	if raw := params["toolCallId"]; !absentOrNull(raw) {
		id, ok := readString(raw)
		if !ok || !permissionToken(id) {
			return invalid
		}
		form.tool = id
	}
	job := &permissionRequest{id: m.id, form: form}
	if _, _, err := p.approval(job); err != nil || !form.parse(params) {
		return invalid
	}
	p.pending = append(p.pending, job)
	// Core requires a committed handoff before the first human interaction.
	if p.applyHandoff != nil {
		return promptEnd{err: p.confirmHandoff()}
	}
	return promptEnd{}
}

// Form mode is deliberately limited to flat, non-sensitive fields. Reject
// unsupported constraints, sensitive markers and link prompts before Ask.
var sensitiveForm = regexp.MustCompile(`password|passwd|passphrase|passcode|credential|secret|token|apikey|privatekey|accesskey|sshkey|otpcode|onetimecode|verificationcode|recoverycode|recoveryphrase|seedphrase|securitycode|authcode|authorizationcode|bearer|creditcard|payment|cardnumber|bankaccount|密码|密碼|口令|密钥|密鑰|令牌|私钥|私鑰|凭据|憑證|验证码|驗證碼|助记词|助記詞|银行卡|信用卡|支付`)
var formAcronym = regexp.MustCompile(`([A-Z])([A-Z][a-z])`)
var formCamelCase = regexp.MustCompile(`([a-z])([A-Z]|2[fF][aA])`)
var secretCode = regexp.MustCompile(`(?i)(^|[^a-z0-9])(pin|otp|cvv2?|cvc2?|totp|2fa|mfa)([^a-z0-9]|$)`)

func safeFormText(text string) bool {
	if strings.ContainsFunc(text, func(r rune) bool {
		return unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) {
		return false
	}
	normalized := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, text)
	// Check short codes as words in both prose and identifiers (user_pin,
	// cardCVV, mfaCode, MFACode). Substrings alone would also match "shipping".
	if strings.Contains(text, "://") || secretCode.MatchString(text) || sensitiveForm.MatchString(normalized) {
		return false
	}
	words := formAcronym.ReplaceAllString(text, "$1 $2")
	words = formCamelCase.ReplaceAllString(words, "$1 $2")
	return !secretCode.MatchString(words)
}

func formKeys(fields map[string]json.RawMessage, allowed ...string) bool {
	for key, raw := range fields {
		if key == "_meta" && (absentOrNull(raw) || string(raw) == "{}") {
			continue
		}
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

func formLabel(fields map[string]json.RawMessage) (string, bool) {
	var label string
	for _, key := range []string{"title", "description"} {
		if raw := fields[key]; !absentOrNull(raw) {
			value, ok := readString(raw)
			if !ok || !safeFormText(value) {
				return "", false
			}
			label += "\n" + value
		}
	}
	return label, true
}

func (f *elicitationForm) parse(params map[string]json.RawMessage) bool {
	message, ok := readString(params["message"])
	schema, valid := decodeObject(params["requestedSchema"])
	props, hasFields := decodeObject(schema["properties"])
	label, safe := formLabel(schema)
	kind, _ := readString(schema["type"])
	if !ok || strings.TrimSpace(message) == "" || !safeFormText(message) || !safe ||
		!valid || !formKeys(schema, "type", "properties", "required", "title", "description") ||
		schema["type"] != nil && kind != "object" || !hasFields || len(props) == 0 || len(props) > 8 {
		return false
	}
	var required []string
	if raw := schema["required"]; !absentOrNull(raw) && json.Unmarshal(raw, &required) != nil {
		return false
	}
	for i, key := range required {
		if props[key] == nil || slices.Contains(required[:i], key) {
			return false
		}
	}
	for _, name := range slices.Sorted(maps.Keys(props)) {
		field := formField{name: name, required: slices.Contains(required, name)}
		if !permissionToken(name) || !safeFormText(name) || !field.parse(props[name]) {
			return false
		}
		question := fmt.Sprintf("ACP %s · Do not enter secrets.\n%s%s\n%q (%s)%s",
			f.instance, message, label, name, field.kind, field.question.Question)
		if len(question) > maxApprovalSummary {
			return false
		}
		field.question.Question = question
		opts := slices.Clone(field.choices)
		if !field.required {
			opts = append(opts, "/skip")
		}
		field.question.Options = append(opts, "/decline", "/cancel")
		f.fields = append(f.fields, field)
	}
	return true
}

func (f *formField) parse(raw json.RawMessage) bool {
	fields, ok := decodeObject(raw)
	label, safe := formLabel(fields)
	if !ok || !safe {
		return false
	}
	f.question.Question = label
	f.kind, _ = readString(fields["type"])
	allowed := []string{"type", "title", "description", "default"}
	var minKey, maxKey string
	switch f.kind {
	case "string":
		allowed = append(allowed, "enum")
		if raw := fields["enum"]; !absentOrNull(raw) {
			if json.Unmarshal(raw, &f.choices) != nil || len(f.choices) == 0 || len(f.choices) > 9 {
				return false
			}
			for i, value := range f.choices {
				if !permissionToken(value) || len(value) > 512 || strings.HasPrefix(value, "/") ||
					!safeFormText(value) || slices.Contains(f.choices[:i], value) {
					return false
				}
			}
		}
		minKey, maxKey = "minLength", "maxLength"
	case "boolean":
		f.choices = []string{"true", "false"}
	case "integer", "number":
		minKey, maxKey = "minimum", "maximum"
	default:
		return false
	}
	if minKey != "" {
		allowed = append(allowed, minKey, maxKey)
		for key, dest := range map[string]**float64{minKey: &f.min, maxKey: &f.max} {
			if raw := fields[key]; !absentOrNull(raw) {
				if json.Unmarshal(raw, dest) != nil || f.kind == "string" && !unsignedCount(raw) {
					return false
				}
			}
		}
		if f.min != nil {
			f.question.Question += fmt.Sprintf("\n%s = %g", minKey, *f.min)
		}
		if f.max != nil {
			f.question.Question += fmt.Sprintf("\n%s = %g", maxKey, *f.max)
		}
	}
	return formKeys(fields, allowed...) && (f.min == nil || f.max == nil || *f.min <= *f.max)
}

func (f formField) value(text string) (any, bool) {
	if !utf8.ValidString(text) || text == "" || len(f.choices) > 0 && !slices.Contains(f.choices, text) {
		return nil, false
	}
	var n float64
	var value any = text
	switch f.kind {
	case "boolean":
		return text == "true", true
	case "integer":
		integer, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, false
		}
		n, value = float64(integer), integer
	case "number":
		if strings.TrimSpace(text) == "null" || json.Unmarshal([]byte(text), &n) != nil {
			return nil, false
		}
		value = n
	case "string":
		n = float64(utf8.RuneCountInString(text))
	}
	return value, (f.min == nil || n >= *f.min) && (f.max == nil || n <= *f.max)
}

func (f *elicitationForm) ask(ctx context.Context, ask func(context.Context, driver.Question) (string, error)) (formAnswer, error) {
	cancel := formAnswer{Action: "cancel"}
	for {
		content := make(map[string]any)
		for _, field := range f.fields {
			if err := contextError(ctx); err != nil {
				return cancel, err
			}
			text, err := ask(ctx, field.question)
			if err != nil {
				return cancel, err
			}
			switch text {
			case "/decline":
				return formAnswer{Action: "decline"}, nil
			case "/cancel":
				return cancel, nil
			case "/skip":
				if field.required {
					return cancel, nil
				}
				continue
			}
			value, ok := field.value(text)
			if !ok {
				return cancel, nil
			}
			content[field.name] = value
		}
		raw, _ := json.Marshal(content)
		question := fmt.Sprintf("ACP %s · Review the complete response. Only /submit sends it.\n%s", f.instance, raw)
		if len(question) > maxApprovalSummary {
			return cancel, nil
		}
		if err := contextError(ctx); err != nil {
			return cancel, err
		}
		choice, err := ask(ctx, driver.Question{Question: question, Options: []string{"/cancel", "/decline", "/edit", "/submit"}})
		if err != nil {
			return cancel, err
		}
		switch choice {
		case "/submit":
			return formAnswer{Action: "accept", Content: content}, nil
		case "/edit":
			continue
		case "/decline":
			return formAnswer{Action: "decline"}, nil
		default:
			return cancel, nil
		}
	}
}
