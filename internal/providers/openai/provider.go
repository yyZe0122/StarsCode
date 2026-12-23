// Package openai implements an OpenAI-compatible Chat Completions provider.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	defaultMaxResponseBytes int64 = 4 << 20
	maxProviderErrorBytes   int64 = 32 << 10
)

const (
	ResponseFormatAuto       = "auto"
	ResponseFormatJSONSchema = "json_schema"
	ResponseFormatJSONObject = "json_object"
)

type Config struct {
	Name           string
	BaseURL        string
	APIKey         string
	HTTPClient     *http.Client
	MaxBodyBytes   int64
	CompletionPath string
	ResponseFormat string
	Headers        map[string]string
}

type Provider struct {
	name            string
	baseURL         *url.URL
	apiKey          string
	client          *http.Client
	maxBodyBytes    int64
	completionPath  string
	responseFormat  string
	responseFormats sync.Map
	headers         http.Header
	redactErrors    bool
}

func New(config Config) (*Provider, error) {
	name := strings.TrimSpace(config.Name)
	if name == "" {
		name = "openai-compatible"
	}
	parsed, err := url.Parse(strings.TrimSpace(config.BaseURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("openai-compatible base URL must be an absolute HTTP(S) URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("openai-compatible base URL must not contain userinfo, query, or fragment")
	}
	client := config.HTTPClient
	if client == nil {
		client = providerhttp.NewClient()
	}
	maxBody := config.MaxBodyBytes
	if maxBody == 0 {
		maxBody = defaultMaxResponseBytes
	}
	if maxBody < 1 {
		return nil, errors.New("maximum response body size must be positive")
	}
	completionPath := strings.TrimSpace(config.CompletionPath)
	if completionPath == "" {
		completionPath = "/v1/chat/completions"
	}
	if _, err := providerhttp.Endpoint(parsed, completionPath); err != nil {
		return nil, err
	}
	responseFormat := strings.TrimSpace(config.ResponseFormat)
	if responseFormat == "" {
		responseFormat = ResponseFormatAuto
	}
	if responseFormat != ResponseFormatAuto && responseFormat != ResponseFormatJSONSchema && responseFormat != ResponseFormatJSONObject {
		return nil, fmt.Errorf("unsupported response format %q", responseFormat)
	}
	headers, err := providerhttp.Headers(config.Headers)
	if err != nil {
		return nil, err
	}
	return &Provider{
		name: name, baseURL: parsed, apiKey: config.APIKey,
		client: client, maxBodyBytes: maxBody,
		completionPath: completionPath, responseFormat: responseFormat, headers: headers,
		redactErrors: providerhttp.RedactErrors(config.APIKey, headers, completionPath),
	}, nil
}

func (p *Provider) Complete(ctx context.Context, request providerapi.CompletionRequest) (providerapi.CompletionResponse, error) {
	redact := request.SingleAttempt || p.redactErrors || providerhttp.HasMedia(request.Messages)
	response, err := p.doCompletion(ctx, request, false, redact)
	if err != nil {
		return providerapi.CompletionResponse{}, err
	}
	defer response.Body.Close()
	payload, err := providerhttp.ReadLimited(response.Body, p.maxBodyBytes)
	if err != nil {
		return providerapi.CompletionResponse{}, p.responseError(ctx, err)
	}
	var decoded chatResponse
	decodeErr := json.Unmarshal(payload, &decoded)
	var counts tokenUsage
	var identity choiceIdentity
	if decodeErr == nil && (!decoded.Error.failed || identity.acceptsErrorUsage(decoded.Choices)) {
		counts.update(response, decoded.Usage)
		providerhttp.ReportUsage(ctx, usageFrom(counts))
	}
	if decoded.Error.failed {
		return providerapi.CompletionResponse{}, providerhttp.OpenAIEnvelopeError(p.name, payload, redact)
	}
	if decodeErr != nil {
		return providerapi.CompletionResponse{}, p.protocol(errors.New("invalid JSON response"))
	}
	if len(decoded.Choices) == 0 {
		return providerapi.CompletionResponse{}, p.protocol(errors.New("response has no choices"))
	}
	choice, err := identity.primaryChoice(decoded.Choices)
	if err != nil {
		return providerapi.CompletionResponse{}, p.protocol(err)
	}
	result := providerapi.CompletionResponse{Usage: usageFrom(counts)}
	if choice != nil {
		result.Content, result.Thinking = choice.Message.Content, choice.Message.ReasoningContent
		result.FinishReason = providerhttp.FinishReason(choice.FinishReason, redact)
	}
	var blockedFallback, refused bool
	var incompleteReason string
	for _, candidate := range decoded.Choices {
		if candidate.Message.hasInlineMedia() {
			return providerapi.CompletionResponse{}, p.protocol(errors.New("unexpected media in chat output"))
		}
		blockedFallback = blockedFallback || len(candidate.Message.ToolCalls) > 0 || candidate.Message.FunctionCall != nil
		if incompleteReason == "" {
			incompleteReason = candidate.incompleteFinishReason()
		}
		refused = refused || candidate.FinishReason == "refusal"
		if candidate.Message.Refusal != nil {
			refused = true
			result.Content += *candidate.Message.Refusal
		}
	}
	if refused {
		result.FinishReason = "refusal"
		return result, nil
	}
	if choice == nil {
		return result, p.protocol(errors.New("response has no choice with index 0"))
	}
	result.Outcome = completionOutcome(choice.FinishReason, strings.TrimSpace(result.Content) != "" && !blockedFallback && incompleteReason == "")
	if result.Outcome == providerapi.CompletionComplete && incompleteReason != "" {
		result.FinishReason = providerhttp.FinishReason(incompleteReason, redact)
		result.Outcome = completionOutcome(incompleteReason, false)
		return result, nil
	}
	if choice.Message.FunctionCall != nil && result.Outcome == providerapi.CompletionComplete {
		return result, p.protocol(errors.New("legacy function_call is unsupported"))
	}
	result.Replay = p.replay(request.Model, result.Thinking)
	for _, call := range choice.Message.ToolCalls {
		toolCall := providerapi.ToolCall{
			ID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments,
		}
		if !validToolCall(toolCall) {
			if result.Outcome == providerapi.CompletionComplete {
				return result, p.protocol(errors.New("invalid completed tool call"))
			}
			continue
		}
		result.ToolCalls = append(result.ToolCalls, toolCall)
	}
	return result, nil
}

func validToolCall(call providerapi.ToolCall) bool {
	return strings.TrimSpace(call.ID) != "" && strings.TrimSpace(call.Name) != "" && json.Valid([]byte(call.Arguments))
}

func completionOutcome(reason string, textOnly bool) providerapi.CompletionOutcome {
	switch reason {
	case "stop", "tool_calls", "function_call":
		return providerapi.CompletionComplete
	case "length":
		return providerapi.CompletionTruncated
	case "":
		if textOnly {
			return providerapi.CompletionComplete
		}
	}
	return providerapi.CompletionUnknown
}

func (p *Provider) Stream(ctx context.Context, request providerapi.CompletionRequest, handler providerapi.StreamHandler) error {
	if handler == nil {
		return p.invalid(errors.New("stream handler is required"))
	}
	redact := request.SingleAttempt || p.redactErrors || providerhttp.HasMedia(request.Messages)
	response, err := p.doCompletion(ctx, request, true, redact)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	var toolCalls []providerapi.ToolCall
	var finishReason, incompleteReason, thinking string
	var hasText, blockedFallback, legacyCall, refused bool
	var counts tokenUsage
	defer func() { providerhttp.ReportUsage(ctx, usageFrom(counts)) }()
	var identity choiceIdentity
	handleFrame := func(eventName string, raw []byte) (bool, error) {
		eventName = strings.TrimSpace(eventName)
		if bytes.Equal(bytes.TrimSpace(raw), []byte("[DONE]")) && eventName != "error" {
			usage := usageFrom(counts)
			if refused {
				return true, handler(providerapi.StreamEvent{Type: providerapi.StreamComplete, FinishReason: "refusal", Usage: &usage})
			}
			outcome := completionOutcome(finishReason, hasText && !blockedFallback && incompleteReason == "")
			if outcome == providerapi.CompletionComplete && incompleteReason != "" {
				return true, handler(providerapi.StreamEvent{
					Type: providerapi.StreamComplete, FinishReason: providerhttp.FinishReason(incompleteReason, redact),
					Outcome: completionOutcome(incompleteReason, false), Usage: &usage,
				})
			}
			if finishReason == "" && outcome != providerapi.CompletionComplete {
				return false, p.protocol(errors.New("stream completed without finish reason"))
			}
			if legacyCall && outcome == providerapi.CompletionComplete {
				return false, p.protocol(errors.New("legacy function_call is unsupported"))
			}
			var completedCalls []providerapi.ToolCall
			for _, toolCall := range toolCalls {
				if !validToolCall(toolCall) {
					if outcome == providerapi.CompletionComplete {
						return false, p.protocol(errors.New("invalid completed streaming tool call"))
					}
					continue
				}
				completedCalls = append(completedCalls, toolCall)
			}
			return true, providerapi.EmitResponse(providerapi.CompletionResponse{
				FinishReason: providerhttp.FinishReason(finishReason, redact), Outcome: outcome,
				ToolCalls: completedCalls, Usage: usage, Replay: p.replay(request.Model, thinking),
			}, handler)
		}
		var chunk chatResponse
		decodeErr := json.Unmarshal(raw, &chunk)
		if decodeErr == nil && (chunk.Error.failed || eventName == "error") && identity.acceptsErrorUsage(chunk.Choices) {
			counts.update(response, chunk.Usage)
		}
		if chunk.Error.failed {
			return false, providerhttp.OpenAIEnvelopeError(p.name, raw, redact)
		}
		if decodeErr != nil && eventName != "error" {
			return false, p.protocol(errors.New("invalid streaming JSON response"))
		}
		if eventName == "error" {
			return false, providerhttp.StreamError(p.name, raw, redact)
		}
		var delta choiceMessage
		choice, err := identity.primaryChoice(chunk.Choices)
		if err != nil {
			return false, p.protocol(err)
		}
		if choice != nil {
			if finishReason != "" {
				// Some providers repeat the finished choice when reporting usage.
				if len(chunk.Choices) == 1 && choice.FinishReason == finishReason &&
					choice.Delta.empty() && choice.Message.empty() {
					counts.update(response, chunk.Usage)
					return false, nil
				}
				return false, p.protocol(errors.New("stream event after finish reason"))
			}
			delta = choice.Delta
			finishReason = choice.FinishReason
		}
		var refusal string
		for _, candidate := range chunk.Choices {
			if candidate.Delta.hasInlineMedia() {
				return false, p.protocol(errors.New("unexpected media in chat output"))
			}
			blockedFallback = blockedFallback || len(candidate.Delta.ToolCalls) > 0 || candidate.Delta.FunctionCall != nil
			if incompleteReason == "" {
				incompleteReason = candidate.incompleteFinishReason()
			}
			refused = refused || candidate.FinishReason == "refusal"
			if candidate.Delta.Refusal != nil {
				refused = true
				refusal += *candidate.Delta.Refusal
			}
		}
		counts.update(response, chunk.Usage)
		legacyCall = legacyCall || delta.FunctionCall != nil
		if delta.ReasoningContent != "" {
			thinking += delta.ReasoningContent
			if err := handler(providerapi.StreamEvent{
				Type: providerapi.StreamThinking, ThinkingDelta: delta.ReasoningContent,
			}); err != nil {
				return false, err
			}
		}
		hasText = hasText || strings.TrimSpace(delta.Content) != ""
		if text := delta.Content + refusal; text != "" {
			if err := handler(providerapi.StreamEvent{Type: providerapi.StreamDelta, ContentDelta: text}); err != nil {
				return false, err
			}
		}
		for _, call := range delta.ToolCalls {
			if call.Index < 0 || call.Index > 1024 {
				return false, p.protocol(errors.New("invalid streaming tool call index"))
			}
			for len(toolCalls) <= call.Index {
				toolCalls = append(toolCalls, providerapi.ToolCall{})
			}
			current := &toolCalls[call.Index]
			if call.ID != "" {
				if current.ID != "" && current.ID != call.ID {
					return false, p.protocol(errors.New("conflicting streaming tool call ID"))
				}
				current.ID = call.ID
			}
			if call.Function.Name != "" {
				if current.Name != "" && current.Name != call.Function.Name {
					return false, p.protocol(errors.New("conflicting streaming tool call name"))
				}
				current.Name = call.Function.Name
			}
			current.Arguments += call.Function.Arguments
		}
		return false, nil
	}
	var frameErr error
	err = providerhttp.SSE(response.Body, p.maxBodyBytes, func(name string, raw []byte) (bool, error) {
		var done bool
		done, frameErr = handleFrame(name, raw)
		return done, frameErr
	})
	if frameErr != nil {
		return frameErr
	}
	if errors.Is(err, providerhttp.ErrStreamEOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return p.protocol(fmt.Errorf("stream ended before [DONE]: %w", err))
	}
	if err != nil {
		return p.responseError(ctx, err)
	}
	return nil
}

type streamRetryKey struct{}

type completionFallback uint8

const (
	noFallback completionFallback = iota
	omitStreamUsage
	useJSONObject
)

// The engine may reopen a stream serially before its first output. Carry
// the one negotiated change through those attempts, never to the next call.
func WithStreamRetries(ctx context.Context) context.Context {
	return context.WithValue(ctx, streamRetryKey{}, new(completionFallback))
}

func (p *Provider) doCompletion(ctx context.Context, request providerapi.CompletionRequest, stream, redact bool) (*http.Response, error) {
	fallback := new(completionFallback)
	if shared, ok := ctx.Value(streamRetryKey{}).(*completionFallback); stream && ok {
		fallback = shared
	}
	format := p.responseFormatFor(request.Model)
	for {
		if *fallback == useJSONObject {
			format = ResponseFormatJSONObject
		}
		body, err := p.completionBody(ctx, request, stream, format, stream && *fallback != omitStreamUsage)
		if err != nil {
			return nil, p.invalid(err)
		}
		response, err := p.do(ctx, http.MethodPost, p.completionPath, body, request.SingleAttempt)
		if err != nil {
			return nil, err
		}
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			if *fallback == useJSONObject {
				p.responseFormats.Store(strings.TrimSpace(request.Model), format)
			}
			return response, nil
		}
		statusErr := p.requestStatusError(response, redact)
		_ = response.Body.Close()
		// Non-2xx only, before opening SSE. Share the existing single
		// fallback budget with response_format, never stack retries.
		if request.SingleAttempt || *fallback != noFallback || ctx.Err() != nil || providerhttp.ReportedUsage(ctx) != (providerapi.Usage{}) {
			return nil, statusErr
		}
		if stream && errors.Is(statusErr, errStreamOptions) &&
			request.WriteImage == nil && !slices.ContainsFunc(request.Messages, func(m providerapi.Message) bool {
			ref, ok := m.MediaRef()
			return ok && ref.IsVideo()
		}) {
			*fallback = omitStreamUsage
			continue
		}
		if request.ResponseSchema == nil || format != ResponseFormatJSONSchema || !p.shouldFallbackToJSONObject(response.StatusCode, statusErr) {
			return nil, statusErr
		}
		*fallback = useJSONObject
	}
}

func (p *Provider) shouldFallbackToJSONObject(statusCode int, err error) bool {
	if p.responseFormat != ResponseFormatAuto || (statusCode != http.StatusBadRequest && statusCode != http.StatusNotFound && statusCode != http.StatusUnprocessableEntity) {
		return false
	}
	message := strings.ToLower(err.Error())
	mentionsFormat := strings.Contains(message, "response_format") || strings.Contains(message, "json_schema")
	unsupported := strings.Contains(message, "unavailable") || strings.Contains(message, "unsupported") ||
		strings.Contains(message, "not support") || strings.Contains(message, "unknown") || strings.Contains(message, "invalid")
	return mentionsFormat && unsupported
}

func (p *Provider) responseFormatFor(model string) string {
	if p.responseFormat != ResponseFormatAuto {
		return p.responseFormat
	}
	if value, ok := p.responseFormats.Load(strings.TrimSpace(model)); ok {
		return value.(string)
	}
	return ResponseFormatJSONSchema
}

func (p *Provider) requestBody(request providerapi.CompletionRequest, stream bool) ([]byte, error) {
	return p.requestBodyWithFormat(nil, request, stream, p.responseFormatFor(request.Model))
}

func (p *Provider) requestBodyWithFormat(ctx context.Context, request providerapi.CompletionRequest, stream bool, format string) ([]byte, error) {
	return p.completionBody(ctx, request, stream, format, stream)
}

func (p *Provider) completionBody(ctx context.Context, request providerapi.CompletionRequest, stream bool, format string, includeUsage bool) ([]byte, error) {
	if strings.TrimSpace(request.Model) == "" || len(request.Messages) == 0 {
		return nil, errors.New("model and at least one message are required")
	}
	var media providerhttp.Media
	messages := make([]chatMessage, 0, len(request.Messages))
	for i, message := range request.Messages {
		if message.Role != providerapi.RoleSystem && message.Role != providerapi.RoleUser &&
			message.Role != providerapi.RoleAssistant && message.Role != providerapi.RoleTool {
			return nil, fmt.Errorf("message %d has invalid role", i)
		}
		if message.Role == providerapi.RoleTool {
			if strings.TrimSpace(message.ToolCallID) == "" || len(message.ToolCalls) > 0 {
				return nil, fmt.Errorf("tool message %d requires a tool call ID and cannot contain tool calls", i)
			}
		} else if strings.TrimSpace(message.ToolCallID) != "" {
			return nil, fmt.Errorf("non-tool message %d cannot contain a tool call ID", i)
		}
		if len(message.ToolCalls) > 0 && message.Role != providerapi.RoleAssistant {
			return nil, fmt.Errorf("non-assistant message %d cannot contain tool calls", i)
		}
		if err := message.Validate(); err != nil {
			return nil, err
		}
		text := message.Text()
		if message.Blocks != nil && message.Role == providerapi.RoleAssistant && text == "" {
			continue
		}
		converted := chatMessage{Role: string(message.Role), Content: text, ToolCallID: message.ToolCallID}
		if message.Blocks != nil && message.Role == providerapi.RoleUser {
			var parts []map[string]any
			for _, block := range message.Blocks {
				if block.Type == "text" {
					parts = append(parts, map[string]any{"type": "text", "text": block.Text})
				} else {
					parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": media.ImageURL(block.Ref)}})
				}
			}
			converted.Content = parts
		}
		if replay := message.ReplayFor(p.name+"/openai-chat", request.Model); len(replay) > 0 {
			_ = json.Unmarshal(replay, &converted.ReasoningContent)
		}
		for _, call := range message.ToolCalls {
			if !validToolCall(call) {
				return nil, fmt.Errorf("assistant message %d has an invalid tool call", i)
			}
			converted.ToolCalls = append(converted.ToolCalls, chatToolCall{
				ID:       call.ID,
				Type:     "function",
				Function: chatFunction{Name: call.Name, Arguments: call.Arguments},
			})
		}
		messages = append(messages, converted)
	}
	if len(messages) == 0 {
		return nil, errors.New("no replayable messages")
	}
	payload := chatRequest{
		Model: request.Model, Messages: messages, Stream: stream,
		MaxTokens: request.MaxOutputTokens, Temperature: request.Temperature,
		ReasoningEffort: strings.TrimSpace(request.ReasoningEffort),
	}
	if includeUsage {
		payload.StreamOptions = map[string]bool{"include_usage": true}
	}
	toolNames := make(map[string]struct{}, len(request.Tools))
	for i, definition := range request.Tools {
		name := strings.TrimSpace(definition.Name)
		if name == "" || !json.Valid(definition.InputSchema) {
			return nil, fmt.Errorf("tool %d requires a name and valid input schema", i)
		}
		if _, exists := toolNames[name]; exists {
			return nil, fmt.Errorf("duplicate tool name %q", name)
		}
		toolNames[name] = struct{}{}
		payload.Tools = append(payload.Tools, chatTool{
			Type:     "function",
			Function: chatToolDefinition{Name: name, Description: definition.Description, Parameters: definition.InputSchema},
		})
	}
	if request.ResponseSchema != nil {
		if strings.TrimSpace(request.ResponseSchema.Name) == "" || !json.Valid(request.ResponseSchema.Schema) {
			return nil, errors.New("response JSON schema name and valid schema are required")
		}
		payload.ResponseFormat = &responseFormat{Type: format}
		if format == ResponseFormatJSONSchema {
			payload.ResponseFormat.JSONSchema = &responseJSONSchema{
				Name: request.ResponseSchema.Name, Description: request.ResponseSchema.Description,
				Strict: request.ResponseSchema.Strict, Schema: request.ResponseSchema.Schema,
			}
		}
	}
	return media.Marshal(ctx, request, providerconfig.ProtocolOpenAIChat, payload)
}

func (p *Provider) do(ctx context.Context, method, endpoint string, body []byte, singleAttempt bool) (*http.Response, error) {
	if ctx == nil {
		return nil, p.invalid(errors.New("context is required"))
	}
	requestURL, err := providerhttp.Endpoint(p.baseURL, endpoint)
	if err != nil {
		return nil, p.invalid(err)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, requestURL.String(), reader)
	if err != nil {
		return nil, p.invalid(errors.New("cannot create HTTP request"))
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if p.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	providerhttp.ApplyHeaders(request, p.headers)
	return providerhttp.Do(p.name, p.client, request, singleAttempt, providerhttp.OpenAIRejection, errorUsage)
}

func (p *Provider) responseError(ctx context.Context, err error) error {
	classified := providerhttp.NetworkError(p.name, ctx, err)
	var providerError *providerapi.ProviderError
	if errors.As(classified, &providerError) &&
		(providerError.Kind == providerapi.ErrorTimeout || errors.Is(classified, context.Canceled)) {
		return classified
	}
	return p.protocol(err)
}

func (p *Provider) invalid(err error) error {
	return providerhttp.Invalid(p.name, err)
}

func (p *Provider) protocol(err error) error {
	return providerhttp.Protocol(p.name, err)
}

func (p *Provider) statusError(response *http.Response) error {
	return p.requestStatusError(response, p.redactErrors)
}

var errStreamOptions = errors.New("unsupported stream_options")

// Require a rejection of this exact parameter. A model error that merely
// echoes the request (including stream_options) must never cause a replay.
const streamParameter = `stream_options(?:\.include_usage)?`

var streamRejection = regexp.MustCompile(`(?i)\b(?:unsupported|unknown|unrecognized|unexpected|does not support|not supported)[ :]+(?:(?:request |keyword )?(?:parameter|field|argument|option)(?: supplied)?[ :]+)?` + streamParameter + `(?:$|[ ,:;)]|\.(?: |$))` +
	`|(?:^|[ :(])` + streamParameter + ` (?:is |are )?(?:unsupported|not supported|not allowed|not permitted|unrecognized)\b`)

func rejectsStreamOptions(message, param, code string) bool {
	switch param {
	case "stream_options", "stream_options.include_usage":
		switch code {
		case "unsupported_parameter", "unknown_parameter", "unrecognized_parameter", "extra_forbidden":
			return true
		}
		switch strings.TrimSuffix(strings.ToLower(message), ".") {
		case "unknown parameter", "unsupported parameter", "parameter is not supported", "extra inputs are not permitted":
			return true
		}
	case "":
	default:
		return false
	}
	message = strings.NewReplacer("'", "", "\"", "", "\x60", "").Replace(message)
	return streamRejection.MatchString(message)
}

func (p *Provider) requestStatusError(response *http.Response, _ bool) error {
	if response.StatusCode == http.StatusTooManyRequests {
		return providerhttp.StatusError(p.name, response, errorUsage)
	}
	kind := providerapi.ErrorProtocol
	retryable := false
	switch response.StatusCode {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		kind = providerapi.ErrorInvalidRequest
	case http.StatusUnauthorized, http.StatusForbidden:
		kind = providerapi.ErrorAuthentication
	default:
		if response.StatusCode >= 500 {
			kind, retryable = providerapi.ErrorUnavailable, true
		}
	}
	raw, _ := providerhttp.ReadStatus(response, maxProviderErrorBytes, errorUsage)
	failure := &providerapi.ProviderError{
		Failure: providerhttp.StatusFailure(response, ""), Provider: p.name, Kind: kind, StatusCode: response.StatusCode,
		Retryable: retryable, RetryAfter: providerhttp.ParseRetryAfter(response.Header.Get("Retry-After")),
		Err: providerStatusMessage(bytes.NewReader(raw)),
	}
	// Classify the original envelope locally, including code and param.
	if (response.StatusCode == 400 || response.StatusCode == 422) && errors.Is(failure.Err, errStreamOptions) {
		return failure
	}
	detail := "provider rejected the request"
	if p.shouldFallbackToJSONObject(response.StatusCode, failure) {
		detail = "unsupported response_format"
	}
	failure.Err = providerhttp.RedactedDetail(failure.Err, detail)
	return failure
}

func providerStatusMessage(body io.Reader) error {
	fallback := errors.New("provider rejected the request")
	if body == nil {
		return fallback
	}
	payload, err := providerhttp.ReadLimited(body, maxProviderErrorBytes)
	if err != nil {
		return fallback
	}
	var envelope struct {
		Error struct {
			Message string          `json:"message"`
			Type    string          `json:"type"`
			Code    json.RawMessage `json:"code"`
			Param   json.RawMessage `json:"param"`
		} `json:"error"`
	}
	if json.Unmarshal(payload, &envelope) != nil {
		return fallback
	}
	message := boundedStatusText(envelope.Error.Message, 512)
	if rejectsStreamOptions(message, statusScalar(envelope.Error.Param), statusScalar(envelope.Error.Code)) {
		return errStreamOptions
	}
	if message == "" {
		return fallback
	}
	details := make([]string, 0, 3)
	if value := boundedStatusText(envelope.Error.Type, 96); value != "" {
		details = append(details, "type="+value)
	}
	if value := statusScalar(envelope.Error.Code); value != "" {
		details = append(details, "code="+value)
	}
	if value := statusScalar(envelope.Error.Param); value != "" {
		details = append(details, "param="+value)
	}
	if len(details) != 0 {
		message += " (" + strings.Join(details, ", ") + ")"
	}
	return errors.New(message)
}

func statusScalar(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return boundedStatusText(typed, 96)
	case float64, bool:
		return fmt.Sprint(typed)
	default:
		return ""
	}
}

func boundedStatusText(value string, maximum int) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > maximum {
		return string(runes[:maximum]) + "..."
	}
	return value
}

type chatRequest struct {
	Model           string          `json:"model"`
	Messages        []chatMessage   `json:"messages"`
	Tools           []chatTool      `json:"tools,omitempty"`
	StreamOptions   map[string]bool `json:"stream_options,omitempty"`
	Stream          bool            `json:"stream,omitempty"`
	MaxTokens       int64           `json:"max_tokens,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	ResponseFormat  *responseFormat `json:"response_format,omitempty"`
}

type chatMessage struct {
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	Role             string         `json:"role"`
	Content          any            `json:"content"`
	ToolCallID       string         `json:"tool_call_id,omitempty"`
	ToolCalls        []chatToolCall `json:"tool_calls,omitempty"`
}

type chatTool struct {
	Type     string             `json:"type"`
	Function chatToolDefinition `json:"function"`
}

type chatToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type chatToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type,omitempty"`
	Function chatFunction `json:"function"`
}

type chatFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type responseFormat struct {
	Type       string              `json:"type"`
	JSONSchema *responseJSONSchema `json:"json_schema,omitempty"`
}

type responseJSONSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Strict      bool            `json:"strict"`
	Schema      json.RawMessage `json:"schema"`
}

// Record presence only. A later null must not erase a previous error, and
// only the strict decoder of the original envelope may extract its details.
type errorMarker struct{ seen, failed bool }

func (m *errorMarker) UnmarshalJSON(raw []byte) error {
	m.failed = m.seen || !bytes.Equal(raw, []byte("null"))
	m.seen = true
	return nil
}

type chatResponse struct {
	Error   errorMarker  `json:"error"`
	Choices []chatChoice `json:"choices"`
	Usage   chatUsage    `json:"usage"`
}

type choiceIdentity struct {
	sawMissingIndex     bool
	sawSecondaryOrMulti bool
}

// An error may carry the failed primary choice alongside its usage. Check
// the index against the stream without consuming any part of the choice.
func (s choiceIdentity) acceptsErrorUsage(choices []chatChoice) bool {
	if len(choices) == 0 {
		return true
	}
	choice, err := s.primaryChoice(choices)
	return len(choices) == 1 && err == nil && choice != nil
}

func (s *choiceIdentity) primaryChoice(choices []chatChoice) (*chatChoice, error) {
	s.sawSecondaryOrMulti = s.sawSecondaryOrMulti || len(choices) > 1
	var primary *chatChoice
	for i := range choices {
		choice := &choices[i]
		switch {
		case choice.Index == nil:
			s.sawMissingIndex = true
			if len(choices) > 1 {
				return nil, errors.New("response with multiple choices has a missing index")
			}
			primary = choice
		case *choice.Index != 0:
			s.sawSecondaryOrMulti = true
		default:
			if primary != nil {
				return nil, errors.New("response has multiple choices with index 0")
			}
			primary = choice
		}
	}
	if s.sawMissingIndex && s.sawSecondaryOrMulti {
		return nil, errors.New("response mixes a missing choice index with secondary or multiple choices")
	}
	if primary == nil && len(choices) > 1 {
		return nil, errors.New("response has no choice with index 0")
	}
	return primary, nil
}

type chatChoice struct {
	Index        *int          `json:"index"`
	Message      choiceMessage `json:"message"`
	Delta        choiceMessage `json:"delta"`
	FinishReason string        `json:"finish_reason"`
}

func (c chatChoice) incompleteFinishReason() string {
	if c.FinishReason != "" && completionOutcome(c.FinishReason, false) != providerapi.CompletionComplete {
		return c.FinishReason
	}
	return ""
}

type choiceMessage struct {
	Role             string           `json:"role"`
	ReasoningContent string           `json:"reasoning_content"`
	Content          string           `json:"content"`
	Refusal          *string          `json:"refusal"`
	FunctionCall     *json.RawMessage `json:"function_call"`
	ToolCalls        []struct {
		Index    int          `json:"index"`
		ID       string       `json:"id"`
		Function chatFunction `json:"function"`
	} `json:"tool_calls"`
	Reasoning        json.RawMessage `json:"reasoning"`
	ReasoningDetails json.RawMessage `json:"reasoning_details"`
	Audio            json.RawMessage `json:"audio"`
	Images           json.RawMessage `json:"images"`
}

func (m choiceMessage) empty() bool {
	if m.Role != "" && m.Role != "assistant" || m.Content != "" || m.ReasoningContent != "" ||
		m.Refusal != nil || m.FunctionCall != nil || len(m.ToolCalls) != 0 {
		return false
	}
	// Compatibility fields can carry output even when content is empty.
	for _, raw := range []json.RawMessage{m.Reasoning, m.ReasoningDetails, m.Audio, m.Images} {
		switch string(raw) {
		case "", "null", `""`, "[]":
		default:
			return false
		}
	}
	return true
}

func (m choiceMessage) hasInlineMedia() bool {
	if providerhttp.HasInlineMedia(m.Content) || providerhttp.HasInlineMedia(m.ReasoningContent) ||
		m.Refusal != nil && providerhttp.HasInlineMedia(*m.Refusal) {
		return true
	}
	for _, call := range m.ToolCalls {
		if providerhttp.HasInlineMedia(call.Function.Arguments) {
			return true
		}
	}
	return false
}

type chatUsage struct {
	PromptTokens        *int64          `json:"prompt_tokens"`
	CompletionTokens    *int64          `json:"completion_tokens"`
	TotalTokens         *int64          `json:"total_tokens"`
	Cost                json.RawMessage `json:"cost"`
	PromptTokensDetails struct {
		CachedTokens     *int64          `json:"cached_tokens"`
		CacheWriteTokens json.RawMessage `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails struct {
		ReasoningTokens *int64 `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

type promptDetails = struct {
	CachedTokens int64 `json:"cached_tokens"`
}

type tokenUsage struct {
	PromptTokens, CompletionTokens, TotalTokens, ReasoningTokens int64
	PromptTokensDetails                                          *promptDetails
	cacheWrite                                                   int64
	cost                                                         providerapi.Cost
	reported                                                     providerapi.UsageFields
}

func errorUsage(response *http.Response, raw []byte) providerapi.Usage {
	var frame struct {
		Usage chatUsage `json:"usage"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return providerapi.Usage{}
	}
	var counts tokenUsage
	counts.update(response, frame.Usage)
	return usageFrom(counts)
}

func (u *tokenUsage) update(response *http.Response, next chatUsage) {
	u.merge(next)
	if cost := providerhttp.OpenRouterCost(response, "/api/v1/chat/completions", next.Cost); cost.Currency != "" {
		u.cost = cost
	}
}

func (u *tokenUsage) merge(next chatUsage) {
	set := func(field providerapi.UsageFields, dst *int64, src *int64) {
		if src != nil && (*src >= 0 || field == providerapi.UsageCacheWrite) {
			*dst = *src
			u.reported |= field
		}
	}
	set(providerapi.UsageInput, &u.PromptTokens, next.PromptTokens)
	set(providerapi.UsageOutput, &u.CompletionTokens, next.CompletionTokens)
	set(providerapi.UsageTotal, &u.TotalTokens, next.TotalTokens)
	set(providerapi.UsageReasoning, &u.ReasoningTokens, next.CompletionTokensDetails.ReasoningTokens)
	set(providerapi.UsageCacheWrite, &u.cacheWrite, providerhttp.CacheWrite(next.PromptTokensDetails.CacheWriteTokens))
	if tokens := next.PromptTokensDetails.CachedTokens; tokens != nil {
		u.PromptTokensDetails = &promptDetails{CachedTokens: *tokens}
		u.reported |= providerapi.UsageCacheRead
	}
}

func usageFrom(value tokenUsage) providerapi.Usage {
	u := providerapi.Usage{
		Reported:         value.reported,
		InputTokens:      providerapi.TokenCount(value.PromptTokens),
		OutputTokens:     providerapi.TokenCount(value.CompletionTokens),
		TotalTokens:      providerapi.TokenCount(value.TotalTokens),
		ReasoningTokens:  providerapi.TokenCount(value.ReasoningTokens),
		CacheWriteTokens: providerapi.TokenCount(value.cacheWrite),
		Cost:             value.cost,
	}
	if value.PromptTokensDetails != nil {
		u.CacheReadTokens = providerapi.TokenCount(value.PromptTokensDetails.CachedTokens)
	}
	return providerhttp.SplitInclusivePrompt(u)
}

func (p *Provider) replay(model, thinking string) *providerapi.Replay {
	if thinking == "" {
		return nil
	}
	raw, _ := json.Marshal(thinking)
	return &providerapi.Replay{Provider: p.name + "/openai-chat", Model: model, Data: raw}
}
