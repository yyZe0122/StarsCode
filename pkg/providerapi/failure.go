package providerapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// Failure is a closed, public diagnostic. Retryable is a display hint only.
// ProviderError and RequestRejection retain all execution policy.
type Failure struct {
	Category          string `json:"category"`
	Code              string `json:"code"`
	Source            string `json:"source"`
	Stage             string `json:"stage"`
	Retryable         bool   `json:"retryable"`
	Check             string `json:"check,omitempty"`
	RuntimeReason     string `json:"runtime_reason,omitempty"`
	File              string `json:"file,omitempty"`
	Offset            int64  `json:"offset,omitempty"`
	HTTPStatus        int    `json:"http_status,omitempty"`
	RPCCode           *int32 `json:"rpc_code,omitempty"`
	ExitCode          *int32 `json:"exit_code,omitempty"`
	RetryAfterSeconds int64  `json:"retry_after_seconds,omitempty"`
}

type failureSpec struct {
	category, source, stage string
	retryable               bool
}

// Keep the same closed combinations in the desktop wire decoder.
var failureSpecs = map[string]failureSpec{
	"invalid_json":            {"config", "config", "parse", false},
	"duplicate_key":           {"config", "config", "parse", false},
	"invalid_fields":          {"config", "config", "parse", false},
	"invalid_env":             {"config", "config", "parse", false},
	"credential_missing":      {"config", "config", "resolve", false},
	"instance_disabled":       {"config", "config", "admission", false},
	"config_invalid":          {"config", "config", "resolve", false},
	"config_fallback":         {"config", "codex", "initialize", false},
	"config_policy_conflict":  {"config", "codex", "initialize", false},
	"config_unverified":       {"config", "codex", "initialize", false},
	"executable_missing":      {"executable", "agentenv", "launch", false},
	"executable_unsafe":       {"executable", "agentenv", "launch", false},
	"verification_unknown":    {"unclassified", "agentenv", "initialize", false},
	"update_plan_invalid":     {"version", "core", "admission", false},
	"installation_busy":       {"executable", "core", "admission", false},
	"installation_changed":    {"version", "agentenv", "admission", false},
	"update_unverified":       {"version", "agentenv", "update", false},
	"update_timeout":          {"executable", "agentenv", "update", false},
	"update_cancelled":        {"executable", "agentenv", "update", false},
	"executable_unavailable":  {"executable", "agentenv", "launch", false},
	"runtime_directory_error": {"runtime_directory", "agentenv", "launch", false},
	"version_mismatch":        {"version", "official", "initialize", false},
	"digest_mismatch":         {"version", "official", "initialize", false},
	"not_authenticated":       {"authentication", "official", "initialize", false},
	"permission_denied":       {"permission", "official", "admission", false},
	"rpc_authentication":      {"authentication", "acp", "rpc", false},
	"rpc_permission":          {"permission", "codex", "rpc", false},
	"rpc_rejected":            {"driver", "official", "rpc", false},
	"process_exit":            {"driver", "official", "process", false},
	"process_start":           {"driver", "official", "process", false},
	"protocol_invalid":        {"driver", "official", "protocol", false},
	"session_reset":           {"driver", "claude", "protocol", false},
	"tool_deferred":           {"driver", "claude", "turn", false},
	"turn_failed":             {"driver", "official", "turn", false},
	"driver_unknown":          {"unclassified", "official", "turn", false},
	"dns":                     {"network", "http", "request", true},
	"connection_refused":      {"network", "http", "request", true},
	"tls":                     {"network", "http", "request", false},
	"timeout":                 {"network", "http", "request", true},
	"connection_interrupted":  {"network", "http", "request", true},
	"transport_unknown":       {"unclassified", "http", "request", false},
	"proxy_connect":           {"proxy", "http", "request", false},
	"proxy_authentication":    {"proxy", "http", "response", false},
	"http_authentication":     {"authentication", "http", "response", false},
	"http_permission":         {"permission", "http", "response", false},
	"http_rate_limit":         {"rate_limit", "http", "response", true},
	"http_quota":              {"quota", "http", "response", false},
	"http_upstream":           {"upstream", "http", "response", true},
	"http_invalid_request":    {"invalid_request", "http", "response", false},
	"http_unknown":            {"unclassified", "http", "response", false},
	"stream_rate_limit":       {"rate_limit", "http", "stream", true},
	"stream_quota":            {"quota", "http", "stream", false},
	"stream_upstream":         {"upstream", "http", "stream", true},
	"stream_authentication":   {"authentication", "http", "stream", false},
	"stream_permission":       {"permission", "http", "stream", false},
	"stream_invalid_request":  {"invalid_request", "http", "stream", false},
	"stream_unknown":          {"unclassified", "http", "stream", false},
	"invalid_request":         {"invalid_request", "http", "request", false},
	"response_invalid":        {"unclassified", "http", "response", false},
	"command_failed":          {"unclassified", "core", "command", false},
	"turn_unknown":            {"unclassified", "core", "turn", false},
	"admission_denied":        {"permission", "core", "admission", false},
}

func NewFailure(code string) *Failure {
	s := failureSpecs[code]
	return &Failure{Category: s.category, Code: code, Source: s.source, Stage: s.stage, Retryable: s.retryable}
}

// OfficialFailure also accepts agentenv for verification before startup.
func OfficialFailure(source, code string) *Failure {
	f := NewFailure(code)
	f.Source = source
	return f
}

// A runtime reason describes the observed failure point. It never replaces a
// more specific failure or supplies the model-discovery-only check field.
func (f Failure) validRuntimeReason() bool {
	if f.Check != "" {
		return false
	}
	switch f.Code {
	case "protocol_invalid":
		switch f.RuntimeReason {
		case "tool_interface", "tool_identity", "tool_permission", "tool_input", "tool_completion", "request_duplicate", "receipt":
			return f.Source == "codex"
		}
	case "driver_unknown":
		switch f.RuntimeReason {
		case "approval", "receipt":
			return f.Source == "codex" || f.Source == "claude" || f.Source == "acp"
		case "request_withdrawn":
			return f.Source == "codex" || f.Source == "claude"
		case "request_duplicate":
			return f.Source == "codex"
		}
	case "turn_unknown":
		return f.RuntimeReason == "workflow_supervision"
	}
	return false
}

func (f Failure) Valid() bool {
	s, ok := failureSpecs[f.Code]
	if !ok || f.Category != s.category || f.Stage != s.stage || f.Retryable != s.retryable {
		return false
	}
	if s.source == "official" {
		switch f.Source {
		case "codex", "claude", "acp", "antigravity":
		case "agentenv":
			if f.Category != "version" {
				return false
			}
		default:
			return false
		}
	} else if f.Source != s.source {
		return false
	}
	if f.RuntimeReason != "" && !f.validRuntimeReason() {
		return false
	}
	if f.Check != "" {
		if f.Source != "codex" || f.Code != "protocol_invalid" {
			return false
		}
		switch f.Check {
		case "version_probe", "initialize", "initialize_rpc", "initialize_response", "initialize_user_agent",
			"initialize_codex_home", "initialize_exchange", "config_read", "config_hooks", "config_requirements",
			"model_provider", "account_read", "model_list", "result_validation":
		default:
			return false
		}
	}
	if f.RPCCode != nil && f.Stage != "rpc" || f.ExitCode != nil && f.Code != "process_exit" {
		return false
	}
	if f.Code == "rpc_authentication" && (f.RPCCode == nil || *f.RPCCode != -32000) ||
		f.Code == "rpc_rejected" && (f.Source != "codex" && f.Source != "acp" || f.Source == "acp" && f.RPCCode != nil && *f.RPCCode == -32000) {
		return false
	}
	if f.Stage == "parse" || f.Code == "credential_missing" {
		if f.Code == "invalid_env" {
			if f.File != "env" || f.Offset != 0 {
				return false
			}
		} else if f.File != "agent.json" && f.File != "agent.local.json" {
			return false
		}
		if f.Offset < 0 || f.Offset > 1<<20+1 || (f.Code == "invalid_json" || f.Code == "duplicate_key") && f.Offset == 0 {
			return false
		}
	} else if f.File != "" || f.Offset != 0 {
		return false
	}
	if f.RetryAfterSeconds < 0 || f.RetryAfterSeconds > 86400 || f.RetryAfterSeconds != 0 && f.HTTPStatus != 429 && f.HTTPStatus != 503 {
		return false
	}
	switch f.Code {
	case "http_authentication":
		return f.HTTPStatus == 401
	case "http_permission":
		return f.HTTPStatus == 403
	case "proxy_authentication":
		return f.HTTPStatus == 407
	case "http_quota", "http_rate_limit":
		return f.HTTPStatus == 429
	case "http_invalid_request":
		return f.HTTPStatus == 400 || f.HTTPStatus == 422
	case "http_upstream":
		return f.HTTPStatus >= 500 && f.HTTPStatus <= 599
	case "http_unknown":
		return f.HTTPStatus >= 100 && f.HTTPStatus < 500 && (f.HTTPStatus < 200 || f.HTTPStatus >= 300) && f.HTTPStatus != 400 && f.HTTPStatus != 401 && f.HTTPStatus != 403 && f.HTTPStatus != 407 && f.HTTPStatus != 422
	default:
		return f.HTTPStatus == 0
	}
}

var errFailure = errors.New("invalid failure")

type wireFailure Failure

func (f Failure) MarshalJSON() ([]byte, error) {
	if !f.Valid() {
		return nil, errFailure
	}
	return json.Marshal(wireFailure(f))
}

func (f *Failure) UnmarshalJSON(data []byte) error {
	var v Failure
	fields := map[string]any{"category": &v.Category, "code": &v.Code, "source": &v.Source, "stage": &v.Stage, "retryable": &v.Retryable,
		"check": &v.Check, "runtime_reason": &v.RuntimeReason, "file": &v.File, "offset": &v.Offset, "http_status": &v.HTTPStatus,
		"rpc_code": &v.RPCCode, "exit_code": &v.ExitCode, "retry_after_seconds": &v.RetryAfterSeconds}
	d := json.NewDecoder(bytes.NewReader(data))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return errFailure
	}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		var raw json.RawMessage
		if err != nil || !ok || fields[key] == nil || d.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, fields[key]) != nil {
			return errFailure
		}
		delete(fields, key)
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return errFailure
	}
	if _, err := d.Token(); err != io.EOF || fields["retryable"] != nil || !v.Valid() ||
		fields["check"] == nil && v.Check == "" || fields["runtime_reason"] == nil && v.RuntimeReason == "" ||
		fields["file"] == nil && v.File == "" || fields["offset"] == nil && v.Offset == 0 ||
		fields["http_status"] == nil && v.HTTPStatus == 0 || fields["retry_after_seconds"] == nil && v.RetryAfterSeconds == 0 {
		return errFailure
	}
	*f = v
	return nil
}

type failureError struct {
	cause   error
	failure *Failure
}

func (e failureError) Error() string                 { return e.failure.Code }
func (e failureError) Unwrap() error                 { return e.cause }
func (e failureError) StructuredFailure() *Failure   { return e.failure }
func (e *ProviderError) StructuredFailure() *Failure { return e.Failure }

// WithFailure preserves local errors.Is/As semantics without quoting the cause.
func WithFailure(cause error, f *Failure) error { return failureError{cause, f} }

func FailureOf(err error) *Failure {
	var carrier interface{ StructuredFailure() *Failure }
	if errors.As(err, &carrier) {
		if f := carrier.StructuredFailure(); f != nil && f.Valid() {
			return f
		}
	}
	return nil
}
