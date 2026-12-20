package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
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
	min, max   *big.Rat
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
		for key, dest := range map[string]**big.Rat{minKey: &f.min, maxKey: &f.max} {
			if raw := fields[key]; !absentOrNull(raw) {
				bound, ok := formNumber(string(raw))
				if !ok || f.kind == "string" && !unsignedCount(raw) {
					return false
				}
				*dest = bound
			}
		}
		if f.min != nil {
			f.question.Question += fmt.Sprintf("\n%s = %s", minKey, fields[minKey])
		}
		if f.max != nil {
			f.question.Question += fmt.Sprintf("\n%s = %s", maxKey, fields[maxKey])
		}
	}
	return formKeys(fields, allowed...) && (f.min == nil || f.max == nil || f.min.Cmp(f.max) <= 0)
}

// Keep the existing finite JSON number limit, but compare the original
// decimals. Rounding both sides to float64 can hide an out-of-range answer.
func formNumber(text string) (*big.Rat, bool) {
	var finite float64
	if json.Unmarshal([]byte(text), &finite) != nil {
		return nil, false
	}
	return new(big.Rat).SetString(text)
}

func (f formField) value(text string) (any, string) {
	if text == "/skip" {
		if f.required {
			return nil, "必填项不能跳过。This field is required."
		}
		return nil, ""
	}
	if !driver.ValidQuestionAnswer(text) {
		return nil, fmt.Sprintf("请输入有效文本。Enter valid UTF-8 text (1–%d bytes).", driver.MaxQuestionAnswerBytes)
	}
	var n *big.Rat
	var value any = text
	switch f.kind {
	case "boolean":
		if !slices.Contains(f.choices, text) {
			return nil, "请选择布尔值。Choose true or false."
		}
		return text == "true", ""
	case "integer":
		integer, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, "请输入整数。Enter a signed 64-bit integer."
		}
		n, value = new(big.Rat).SetInt64(integer), integer
	case "number":
		text = strings.Trim(text, " \t\r\n")
		number, ok := formNumber(text)
		if !ok {
			return nil, "请输入有效数字。Enter a valid JSON number."
		}
		n, value = number, json.Number(text)
	case "string":
		if len(f.choices) != 0 && !slices.Contains(f.choices, text) {
			return nil, "请从给定选项中选择。Choose a listed option."
		}
		n = new(big.Rat).SetInt64(int64(utf8.RuneCountInString(text)))
	}
	if f.min != nil && n.Cmp(f.min) < 0 {
		if f.kind == "string" {
			return nil, "文字过短。Shorter than minLength."
		}
		return nil, "数字过小。Below the minimum."
	}
	if f.max != nil && n.Cmp(f.max) > 0 {
		if f.kind == "string" {
			return nil, "文字过长。Longer than maxLength."
		}
		return nil, "数字过大。Above the maximum."
	}
	return value, ""
}

func (f *elicitationForm) review(content map[string]any) []string {
	raw, _ := json.Marshal(content)
	header := fmt.Sprintf("ACP %s · Review the complete response. Only /submit sends it.\n", f.instance)
	if len(header)+len(raw) <= maxApprovalSummary {
		return []string{header + string(raw)}
	}

	// A page contains at least one byte. Reserve room for both page numbers
	// before splitting the actual JSON, keeping each rune and escape intact.
	const title = "ACP %s · 复核 / Review %d/%d · 仅末页提交。Only /submit on the last page sends it.\n"
	limit := maxApprovalSummary - len(fmt.Sprintf(title, f.instance, len(raw), len(raw)))
	var pages []string
	start := 0
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRune(raw[i:])
		if r == '\\' {
			size = 2
			if raw[i+1] == 'u' {
				size = 6
			}
		}
		if i+size-start > limit {
			pages = append(pages, string(raw[start:i]))
			start = i
		}
		i += size
	}
	pages = append(pages, string(raw[start:]))
	for i := range pages {
		pages[i] = fmt.Sprintf(title, f.instance, i+1, len(pages)) + pages[i]
	}
	return pages
}

func (f *elicitationForm) ask(ctx context.Context, ask func(context.Context, driver.Question) (string, error)) (formAnswer, error) {
	prompt := func(q driver.Question) (string, error) {
		if err := contextError(ctx); err != nil {
			return "", err
		}
		text, err := ask(ctx, q)
		if err != nil {
			return "", err
		}
		return text, contextError(ctx)
	}
fill:
	for {
		content := make(map[string]any)
		for i, field := range f.fields {
			q := field.question
			for {
				text, err := prompt(q)
				if err != nil {
					return formAnswer{}, err
				}
				if text == "/cancel" || text == "/decline" {
					return formAnswer{Action: text[1:]}, nil
				}
				value, reason := field.value(text)
				if reason == "" {
					if value != nil {
						content[field.name] = value
					}
					break
				}
				q.Question = reason + "\n" + field.question.Question
				if len(q.Question) > maxApprovalSummary {
					// The original prompt can already occupy the entire question.
					q.Question = fmt.Sprintf("ACP %s · 重填 / Retry %d/%d (%s). Do not enter secrets.\n%s", f.instance, i+1, len(f.fields), field.kind, reason)
					if name := fmt.Sprintf("\n%q", field.name); len(q.Question)+len(name) <= maxApprovalSummary {
						q.Question += name
					}
				}
			}
		}
		pages := f.review(content)
		for page, invalid := 0, false; ; {
			q := driver.Question{Question: pages[page], Options: []string{"/cancel", "/decline", "/edit"}}
			if invalid {
				// Replace just the header, even when the page is already full.
				_, body, _ := strings.Cut(q.Question, "\n")
				q.Question = fmt.Sprintf("ACP %s · 操作无效 / Invalid action %d/%d\n%s", f.instance, page+1, len(pages), body)
			}
			if page > 0 {
				q.Options = append(q.Options, "/back")
			}
			if page+1 < len(pages) {
				q.Options = append(q.Options, "/next")
			} else {
				q.Options = append(q.Options, "/submit")
			}
			choice, err := prompt(q)
			if err != nil {
				return formAnswer{}, err
			}
			// ACP questions also accept typed answers. Only the actions on
			// this page can advance or submit the review.
			invalid = !slices.Contains(q.Options, choice)
			if invalid {
				continue
			}
			switch choice {
			case "/submit":
				return formAnswer{Action: "accept", Content: content}, nil
			case "/edit":
				continue fill
			case "/cancel", "/decline":
				return formAnswer{Action: choice[1:]}, nil
			case "/next":
				page++
			case "/back":
				page--
			}
		}
	}
}
