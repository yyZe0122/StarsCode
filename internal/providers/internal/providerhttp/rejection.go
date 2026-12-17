package providerhttp

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// An ambiguous envelope cannot attest non-execution. Accept exact keys once
// and exclude responses carrying output, usage, tool calls or other data.
func rejectionFields(raw []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if first, err := d.Token(); err != nil || first != json.Delim('{') || !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return false
		}
		name := key.(string)
		dst, ok := fields[name]
		var value json.RawMessage
		if !ok || d.Decode(&value) != nil || name != "param" && bytes.Equal(value, []byte("null")) || json.Unmarshal(value, dst) != nil {
			return false
		}
		delete(fields, name)
	}
	return true
}

// A successful HTTP response can carry a stream error but cannot attest
// non-execution. Accept only a single error and an optional error event tag.
func OpenAIEnvelopeError(provider string, raw []byte, redact bool) error {
	var detail json.RawMessage
	var event string
	fields := map[string]any{"error": &detail, "type": &event}
	if !rejectionFields(raw, fields) || fields["type"] == nil && event != "error" {
		detail = nil
	}
	return StreamError(provider, detail, redact)
}

func OpenAIRejection(raw []byte) providerapi.RequestRejection {
	var detail json.RawMessage
	var code, kind, message, param string
	if !rejectionFields(raw, map[string]any{"error": &detail}) ||
		!rejectionFields(detail, map[string]any{"code": &code, "type": &kind, "message": &message, "param": &param}) {
		return ""
	}
	return openAIReason(code, kind)
}

func openAIReason(code, kind string) providerapi.RequestRejection {
	switch code {
	case "rate_limit_exceeded":
		switch kind {
		case "", "tokens", "requests", "rate_limit_error", "rate_limit_exceeded":
			return providerapi.RejectedRateLimit
		}
	case "insufficient_quota":
		if kind == "" || kind == "insufficient_quota" {
			return providerapi.RejectedQuota
		}
	}
	return ""
}

func AnthropicRejection(raw []byte) providerapi.RequestRejection {
	var detail json.RawMessage
	var envelope, kind, message, requestID string
	if rejectionFields(raw, map[string]any{"type": &envelope, "error": &detail, "request_id": &requestID}) && envelope == "error" &&
		rejectionFields(detail, map[string]any{"type": &kind, "message": &message}) && kind == "rate_limit_error" {
		return providerapi.RejectedRateLimit
	}
	return ""
}

func GeminiRejection(raw []byte) providerapi.RequestRejection {
	var failure json.RawMessage
	var details []json.RawMessage
	var code int
	var status, message string
	if !rejectionFields(raw, map[string]any{"error": &failure}) ||
		!rejectionFields(failure, map[string]any{"code": &code, "status": &status, "message": &message, "details": &details}) ||
		code != 429 || status != "RESOURCE_EXHAUSTED" {
		return ""
	}
	// RESOURCE_EXHAUSTED alone can describe other resource failures.
	var reason providerapi.RequestRejection
	for _, detail := range details {
		var kind, delay string
		var links []map[string]string
		var violations []json.RawMessage
		if !rejectionFields(detail, map[string]any{"@type": &kind, "violations": &violations, "retryDelay": &delay, "links": &links}) {
			return ""
		}
		switch kind {
		case "type.googleapis.com/google.rpc.Help", "type.googleapis.com/google.rpc.RetryInfo":
			if violations != nil {
				return ""
			}
		case "type.googleapis.com/google.rpc.QuotaFailure":
			if len(violations) == 0 {
				return ""
			}
			for _, violation := range violations {
				var metric, id, value, subject, description string
				var dimensions map[string]string
				if !rejectionFields(violation, map[string]any{
					"quotaMetric": &metric, "quotaId": &id, "quotaValue": &value, "quotaDimensions": &dimensions,
					"subject": &subject, "description": &description,
				}) || metric == "" || id == "" {
					return ""
				}
			}
			reason = providerapi.RejectedQuota
		default:
			return ""
		}
	}
	return reason
}

// Rejection is only for diagnostics. Candidate attempts use the classifier
// selected by the exact protocol in Do.
func Rejection(raw []byte) providerapi.RequestRejection {
	if v := OpenAIRejection(raw); v != "" {
		return v
	}
	if v := AnthropicRejection(raw); v != "" {
		return v
	}
	return GeminiRejection(raw)
}
