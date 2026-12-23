// Package openairesponses implements the OpenAI Responses protocol.
package openairesponses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type Config struct {
	Name          string
	BaseURL       string
	APIKey        string
	HTTPClient    *http.Client
	MaxBodyBytes  int64
	ResponsesPath string
	Headers       map[string]string
}

type Provider struct {
	name          string
	baseURL       *url.URL
	apiKey        string
	client        *http.Client
	maxBodyBytes  int64
	responsesPath string
	headers       http.Header
	redactErrors  bool
}

func New(config Config) (*Provider, error) {
	name := strings.TrimSpace(config.Name)
	if name == "" {
		name = "openai"
	}
	baseURL, err := providerhttp.ParseBaseURL("openai-responses", config.BaseURL)
	if err != nil {
		return nil, err
	}
	client := config.HTTPClient
	if client == nil {
		client = providerhttp.NewClient()
	}
	maxBody := config.MaxBodyBytes
	if maxBody == 0 {
		maxBody = providerhttp.DefaultMaxResponseBytes
	}
	if maxBody < 1 {
		return nil, errors.New("maximum response body size must be positive")
	}
	responsesPath := strings.TrimSpace(config.ResponsesPath)
	if responsesPath == "" {
		responsesPath = "/v1/responses"
	}
	if _, err := providerhttp.Endpoint(baseURL, responsesPath); err != nil {
		return nil, err
	}
	headers, err := providerhttp.Headers(config.Headers)
	if err != nil {
		return nil, err
	}
	return &Provider{
		name: name, baseURL: baseURL, apiKey: config.APIKey,
		client: client, maxBodyBytes: maxBody, responsesPath: responsesPath, headers: headers,
		redactErrors: providerhttp.RedactErrors(config.APIKey, headers, responsesPath),
	}, nil
}

func (p *Provider) Complete(ctx context.Context, request providerapi.CompletionRequest) (providerapi.CompletionResponse, error) {
	body, err := p.encodeRequest(ctx, request, false)
	if err != nil {
		return providerapi.CompletionResponse{}, providerhttp.Invalid(p.name, err)
	}
	if request.WriteImage != nil {
		return p.generate(ctx, body, request.WriteImage)
	}
	response, err := p.do(ctx, http.MethodPost, p.responsesPath, body, request.SingleAttempt)
	if err != nil {
		return providerapi.CompletionResponse{}, err
	}
	defer response.Body.Close()
	redact := request.SingleAttempt || p.redactErrors || providerhttp.HasMedia(request.Messages)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return providerapi.CompletionResponse{}, p.statusError(response, redact)
	}
	raw, err := providerhttp.ReadLimited(response.Body, p.maxBodyBytes)
	if err != nil {
		return providerapi.CompletionResponse{}, providerhttp.Protocol(p.name, err)
	}
	var decoded responsesResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return providerapi.CompletionResponse{}, providerhttp.Protocol(p.name, err)
	}
	usage := decoded.Usage.counts(response).InclusivePromptUsage()
	providerhttp.ReportUsage(ctx, usage)
	return p.decode(decoded, request.Model, nil, redact, usage)
}

func (p *Provider) decode(decoded responsesResponse, model string, streamed *streamedResponse, redact bool, usage providerapi.Usage) (providerapi.CompletionResponse, error) {
	if decoded.Status == "failed" || len(decoded.Error) != 0 && string(decoded.Error) != "null" {
		return providerapi.CompletionResponse{}, providerhttp.StreamError(p.name, decoded.Error, redact || containsMedia(decoded.Error))
	}
	result := providerapi.CompletionResponse{FinishReason: providerhttp.FinishReason(decoded.Status, redact), Usage: usage}
	switch decoded.Status {
	case "completed":
		result.Outcome = providerapi.CompletionComplete
	case "incomplete":
		if reason := decoded.IncompleteDetails.Reason; reason != "" {
			result.FinishReason = providerhttp.FinishReason(reason, redact)
		}
		if decoded.IncompleteDetails.Reason == "max_output_tokens" {
			result.Outcome = providerapi.CompletionTruncated
		}
	}
	var refused, invalidCall bool
	var incompleteItemReason, remainingRefusal string
	if streamed != nil {
		incompleteItemReason = streamed.incompleteItemReason
	}
	for outputIndex, rawItem := range decoded.Output {
		if containsMedia(rawItem) {
			return providerapi.CompletionResponse{}, providerhttp.Protocol(p.name, errUnexpectedMedia)
		}
		var item struct {
			Type      string                `json:"type"`
			CallID    string                `json:"call_id"`
			Name      string                `json:"name"`
			Arguments string                `json:"arguments"`
			Status    string                `json:"status"`
			Content   []responseContentPart `json:"content"`
			Summary   []struct {
				Text string `json:"text"`
			} `json:"summary"`
		}
		if err := json.Unmarshal(rawItem, &item); err != nil {
			return result, providerhttp.Protocol(p.name, err)
		}
		incomplete := item.Status != "" && item.Status != "completed"
		if incomplete && incompleteItemReason == "" && (item.Type == "message" || item.Type == "function_call") {
			incompleteItemReason = item.Type + " status " + providerhttp.FinishReason(item.Status, redact)
		}
		switch item.Type {
		case "message":
			for contentIndex, part := range item.Content {
				result.Content += part.Text
				if !part.isRefusal() {
					continue
				}
				if streamed == nil {
					refused = true
					result.Content += part.Refusal
				} else {
					remainingRefusal += streamed.recordDoneRefusal(responsePartPosition{outputIndex, contentIndex}, part.Refusal)
				}
			}
		case "reasoning":
			for _, part := range item.Summary {
				result.Thinking += part.Text
			}
		case "function_call":
			if incomplete {
				continue
			}
			if strings.TrimSpace(item.CallID) == "" || strings.TrimSpace(item.Name) == "" || !json.Valid([]byte(item.Arguments)) {
				invalidCall = true
				continue
			}
			result.ToolCalls = append(result.ToolCalls, providerapi.ToolCall{ID: item.CallID, Name: item.Name, Arguments: item.Arguments})
		}
	}
	if streamed != nil {
		// Even an empty refusal blocks tool delivery.
		refused = len(streamed.refusals) > 0
		if refused {
			remainingRefusal += streamed.flushPendingRefusals()
		}
		if !strings.HasPrefix(result.Content, streamed.text) {
			if !refused {
				return result, providerhttp.Protocol(p.name, errors.New("stream text differs from final response"))
			}
			result.Content = ""
		}
		result.Content = strings.TrimPrefix(result.Content, streamed.text) + remainingRefusal
		if strings.HasPrefix(result.Thinking, streamed.thinking) {
			result.Thinking = strings.TrimPrefix(result.Thinking, streamed.thinking)
		} else {
			result.Thinking = ""
		}
	}
	if refused {
		result.FinishReason, result.Outcome, result.ToolCalls = "refusal", providerapi.CompletionUnknown, nil
		return result, nil
	}
	if incompleteItemReason != "" {
		if result.Outcome == providerapi.CompletionComplete {
			result.FinishReason, result.Outcome = incompleteItemReason, providerapi.CompletionUnknown
		}
		result.ToolCalls = nil
		return result, nil
	}
	if invalidCall && result.Outcome == providerapi.CompletionComplete {
		return result, providerhttp.Protocol(p.name, errors.New("invalid function_call"))
	}
	data, _ := json.Marshal(decoded.Output)
	result.Replay = &providerapi.Replay{Provider: p.name + "/openai-responses", Model: model, Data: data}
	return result, nil
}

func (p *Provider) Stream(ctx context.Context, request providerapi.CompletionRequest, handler providerapi.StreamHandler) error {
	if request.WriteImage != nil {
		if handler == nil {
			return providerhttp.Invalid(p.name, errors.New("stream handler is required"))
		}
		result, err := p.Complete(ctx, request)
		if err != nil {
			return err
		}
		return providerapi.EmitResponse(result, handler)
	}
	body, err := p.encodeRequest(ctx, request, true)
	if err != nil {
		return providerhttp.Invalid(p.name, err)
	}
	response, err := p.do(ctx, http.MethodPost, p.responsesPath, body, request.SingleAttempt)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	redact := request.SingleAttempt || p.redactErrors || providerhttp.HasMedia(request.Messages)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return p.statusError(response, redact)
	}
	streamed := streamedResponse{refusals: make(map[responsePartPosition]streamedRefusal)}
	var counts providerhttp.TokenCounts
	defer func() { providerhttp.ReportUsage(ctx, counts.InclusivePromptUsage()) }()
	err = providerhttp.SSE(response.Body, p.maxBodyBytes, func(name string, raw []byte) (bool, error) {
		var event struct {
			Type         string              `json:"type"`
			Delta        string              `json:"delta"`
			Refusal      string              `json:"refusal"`
			OutputIndex  int                 `json:"output_index"`
			ContentIndex int                 `json:"content_index"`
			Part         responseContentPart `json:"part"`
			Item         struct {
				Type    string                `json:"type"`
				Status  string                `json:"status"`
				Content []responseContentPart `json:"content"`
			} `json:"item"`
			Response json.RawMessage `json:"response"`
			Error    json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			return false, providerhttp.Protocol(p.name, err)
		}
		hasError := len(event.Error) != 0 && string(event.Error) != "null"
		errorEvent := strings.TrimSpace(name) == "error" || event.Type == "error"
		if hasError || errorEvent {
			// Error events can report usage directly, outside a response snapshot.
			counts.Merge(errorCounts(response, raw))
		}
		// Response snapshots can echo ordinary tool schemas with properties
		// named "image". Inspect their output items in decode instead.
		if strings.HasPrefix(name, "response.image_generation_call.") {
			return false, providerhttp.Protocol(p.name, errUnexpectedMedia)
		}
		var snapshot responsesResponse
		var snapshotErr error
		switch event.Type {
		case "response.created", "response.queued", "response.in_progress", "response.completed", "response.incomplete", "response.failed":
			status := strings.TrimPrefix(event.Type, "response.")
			if err := json.Unmarshal(event.Response, &snapshot); err != nil {
				snapshotErr = providerhttp.Protocol(p.name, err)
			} else if snapshot.Status != "" && snapshot.Status != status &&
				!(status == "created" && (snapshot.Status == "queued" || snapshot.Status == "in_progress")) {
				snapshotErr = providerhttp.Protocol(p.name, fmt.Errorf("response status %q differs from event status %q",
					providerhttp.FinishReason(snapshot.Status, redact), status))
			} else {
				// Creation is an event, not a terminal response status.
				if snapshot.Status == "" {
					snapshot.Status = status
				}
				counts.Merge(snapshot.Usage.counts(response))
			}
		default:
			if containsMedia(raw) {
				return false, providerhttp.Protocol(p.name, errUnexpectedMedia)
			}
		}
		if hasError {
			return false, providerhttp.StreamError(p.name, event.Error, redact || containsMedia(event.Error))
		}
		if errorEvent {
			return false, providerhttp.StreamError(p.name, raw, redact)
		}
		position := responsePartPosition{event.OutputIndex, event.ContentIndex}
		switch event.Type {
		case "response.output_text.delta":
			if event.Delta != "" {
				streamed.text += event.Delta
				return false, handler(providerapi.StreamEvent{Type: providerapi.StreamDelta, ContentDelta: event.Delta})
			}
		case "response.refusal.delta":
			return false, streamed.emitRefusalDelta(position, event.Delta, handler)
		case "response.refusal.done":
			return false, emitRefusal(streamed.recordDoneRefusal(position, event.Refusal), handler)
		case "response.content_part.added":
			if event.Part.isRefusal() {
				streamed.recordAddedRefusal(position, event.Part.Refusal)
			}
		case "response.content_part.done":
			if event.Part.isRefusal() {
				return false, emitRefusal(streamed.recordDoneRefusal(position, event.Part.Refusal), handler)
			}
		case "response.output_item.added", "response.output_item.done":
			item := event.Item
			done := event.Type == "response.output_item.done"
			// A newly added call can still be in progress.
			if status := item.Status; streamed.incompleteItemReason == "" &&
				(item.Type == "function_call" || (done && item.Type == "message")) &&
				status != "" && status != "completed" && (done || status != "in_progress") {
				streamed.incompleteItemReason = item.Type + " status " + providerhttp.FinishReason(status, redact)
			}
			if item.Type == "message" {
				for index, part := range item.Content {
					if !part.isRefusal() {
						continue
					}
					position := responsePartPosition{event.OutputIndex, index}
					if !done {
						streamed.recordAddedRefusal(position, part.Refusal)
						continue
					}
					if err := emitRefusal(streamed.recordDoneRefusal(position, part.Refusal), handler); err != nil {
						return false, err
					}
				}
			}
		case "response.reasoning_summary_text.delta":
			if event.Delta != "" {
				streamed.thinking += event.Delta
				return false, handler(providerapi.StreamEvent{Type: providerapi.StreamThinking, ThinkingDelta: event.Delta})
			}
		case "response.completed", "response.incomplete", "response.failed":
			if snapshotErr != nil {
				return false, snapshotErr
			}
			result, err := p.decode(snapshot, request.Model, &streamed, redact, counts.InclusivePromptUsage())
			if err != nil {
				return false, err
			}
			return true, providerapi.EmitResponse(result, handler)
		}
		return false, nil
	})
	if errors.Is(err, providerhttp.ErrStreamEOF) {
		return providerhttp.Protocol(p.name, err)
	}
	return err
}

type responseContentPart struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Refusal string `json:"refusal"`
}

func (p responseContentPart) isRefusal() bool {
	return p.Type == "refusal" || p.Refusal != ""
}

type responsePartPosition struct {
	output, content int
}

type streamedRefusal struct {
	emitted string
	added   string
	deltas  string
}

type streamedResponse struct {
	text, thinking       string
	refusals             map[responsePartPosition]streamedRefusal
	incompleteItemReason string
}

func (s *streamedResponse) recordAddedRefusal(position responsePartPosition, text string) {
	refusal := s.refusals[position]
	if refusal.emitted == "" && text != "" &&
		(refusal.added == "" || strings.HasPrefix(text, refusal.added) || len(text) > len(refusal.added)) {
		refusal.added = text
	}
	s.refusals[position] = refusal
}

func (s *streamedResponse) emitRefusalDelta(position responsePartPosition, delta string, handler providerapi.StreamHandler) error {
	refusal := s.refusals[position]
	if refusal.added != "" {
		// A final snapshot resolves whether these deltas replay or extend the added text.
		refusal.deltas += delta
		s.refusals[position] = refusal
		return nil
	}
	refusal.emitted += delta
	s.refusals[position] = refusal
	return emitRefusal(delta, handler)
}

func (s *streamedResponse) recordDoneRefusal(position responsePartPosition, full string) string {
	refusal := s.refusals[position]
	var delta string
	if full != "" {
		refusal.added = ""
		refusal.deltas = ""
		delta = refusalSuffix(refusal.emitted, full)
		refusal.emitted += delta
	}
	s.refusals[position] = refusal
	return delta
}

func (s *streamedResponse) flushPendingRefusals() string {
	var positions []responsePartPosition
	for position, refusal := range s.refusals {
		if refusal.added != "" || refusal.deltas != "" {
			positions = append(positions, position)
		}
	}
	sort.Slice(positions, func(i, j int) bool {
		a, b := positions[i], positions[j]
		if a.output != b.output {
			return a.output < b.output
		}
		return a.content < b.content
	})
	var remaining strings.Builder
	for _, position := range positions {
		refusal := s.refusals[position]
		// With no final snapshot for this part, prefer a full replay over concatenation.
		pending := refusal.deltas
		if !strings.HasPrefix(pending, refusal.added) {
			pending = refusal.added + pending
		}
		remaining.WriteString(s.recordDoneRefusal(position, pending))
	}
	return remaining.String()
}

func emitRefusal(delta string, handler providerapi.StreamHandler) error {
	if delta == "" {
		return nil
	}
	return handler(providerapi.StreamEvent{Type: providerapi.StreamDelta, ContentDelta: delta})
}

func refusalSuffix(seen, full string) string {
	if strings.HasPrefix(seen, full) {
		return ""
	}
	if suffix, extends := strings.CutPrefix(full, seen); extends {
		return suffix
	}
	if strings.HasSuffix(seen, full) {
		return ""
	}
	return full
}

func (p *Provider) requestBody(request providerapi.CompletionRequest) ([]byte, error) {
	return p.encodeRequest(nil, request, false)
}

func (p *Provider) encodeRequest(ctx context.Context, request providerapi.CompletionRequest, stream bool) ([]byte, error) {
	if strings.TrimSpace(request.Model) == "" || len(request.Messages) == 0 {
		return nil, errors.New("model and at least one message are required")
	}

	var media providerhttp.Media
	payload := responsesRequest{
		Stream: stream,
		Model:  request.Model, MaxOutputTokens: request.MaxOutputTokens, Temperature: request.Temperature, Include: []string{"reasoning.encrypted_content"},
	}
	if effort := strings.TrimSpace(request.ReasoningEffort); effort != "" {
		payload.Reasoning = &reasoningConfig{Effort: effort}
	}
	for index, message := range request.Messages {
		if err := message.Validate(); err != nil {
			return nil, err
		}
		switch message.Role {
		case providerapi.RoleSystem, providerapi.RoleUser:
			if message.ToolCallID != "" || len(message.ToolCalls) > 0 {
				return nil, fmt.Errorf("message %d cannot contain tool calls", index)
			}
			var content any = message.Content
			if message.Blocks != nil {
				var parts []map[string]string
				for _, block := range message.Blocks {
					if block.Type == "text" {
						parts = append(parts, map[string]string{"type": "input_text", "text": block.Text})
					} else {
						parts = append(parts, map[string]string{"type": "input_image", "image_url": media.ImageURL(block.Ref)})
					}
				}
				content = parts
			}
			payload.Input = append(payload.Input, inputItem{Role: string(message.Role), Content: content})
		case providerapi.RoleAssistant:
			if raw := message.ReplayFor(p.name+"/openai-responses", request.Model); raw != nil {
				var items []json.RawMessage
				if err := json.Unmarshal(raw, &items); err != nil {
					return nil, err
				}
				for _, item := range items {
					if containsMedia(item) {
						return nil, errUnexpectedMedia
					}
					payload.Input = append(payload.Input, item)
				}
				continue
			}
			if message.ToolCallID != "" {
				return nil, fmt.Errorf("assistant message %d cannot contain a tool call ID", index)
			}
			if text := message.Text(); text != "" {
				payload.Input = append(payload.Input, inputItem{Role: "assistant", Content: text})
			}
			for _, call := range message.ToolCalls {
				if strings.TrimSpace(call.ID) == "" || strings.TrimSpace(call.Name) == "" || !json.Valid([]byte(call.Arguments)) {
					return nil, fmt.Errorf("assistant message %d has an invalid tool call", index)
				}
				payload.Input = append(payload.Input, inputItem{Type: "function_call", CallID: call.ID, Name: call.Name, Arguments: call.Arguments})
			}
			if message.Blocks == nil && message.Content == "" && len(message.ToolCalls) == 0 {
				return nil, fmt.Errorf("assistant message %d is empty", index)
			}
		case providerapi.RoleTool:
			if strings.TrimSpace(message.ToolCallID) == "" || len(message.ToolCalls) > 0 {
				return nil, fmt.Errorf("tool message %d requires a tool call ID and cannot contain tool calls", index)
			}
			payload.Input = append(payload.Input, inputItem{Type: "function_call_output", CallID: message.ToolCallID, Output: &message.Content})
		default:
			return nil, fmt.Errorf("message %d has invalid role", index)
		}
	}
	if len(payload.Input) == 0 {
		return nil, errors.New("no replayable messages")
	}
	if request.WriteImage != nil {
		payload.Include = nil
		payload.Tools = []any{map[string]string{"type": "image_generation", "action": "generate", "output_format": "webp"}}
		payload.ToolChoice = map[string]string{"type": "image_generation"}
	} else {
		for index, tool := range request.Tools {
			if strings.TrimSpace(tool.Name) == "" || !json.Valid(tool.InputSchema) {
				return nil, fmt.Errorf("tool %d requires a name and valid input schema", index)
			}
			payload.Tools = append(payload.Tools, responseTool{
				Type: "function", Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema, Strict: false,
			})
		}
	}
	if request.ResponseSchema != nil {
		if strings.TrimSpace(request.ResponseSchema.Name) == "" || !json.Valid(request.ResponseSchema.Schema) {
			return nil, errors.New("response JSON schema name and valid schema are required")
		}
		payload.Text = &responseText{Format: responseFormat{
			Type: "json_schema", Name: request.ResponseSchema.Name, Description: request.ResponseSchema.Description,
			Strict: request.ResponseSchema.Strict, Schema: request.ResponseSchema.Schema,
		}}
	}
	return media.Marshal(ctx, request, providerconfig.ProtocolOpenAIResponses, payload)
}

func (p *Provider) do(ctx context.Context, method, endpoint string, body []byte, singleAttempt bool) (*http.Response, error) {
	request, err := p.newRequest(ctx, method, endpoint, body)
	if err != nil {
		return nil, err
	}
	return providerhttp.Do(p.name, p.client, request, singleAttempt, providerhttp.OpenAIRejection, errorUsage)
}

func (p *Provider) newRequest(ctx context.Context, method, endpoint string, body []byte) (*http.Request, error) {
	if ctx == nil {
		return nil, providerhttp.Invalid(p.name, errors.New("context is required"))
	}
	requestURL, err := providerhttp.Endpoint(p.baseURL, endpoint)
	if err != nil {
		return nil, providerhttp.Invalid(p.name, err)
	}
	request, err := http.NewRequestWithContext(ctx, method, requestURL.String(), bytes.NewReader(body))
	if err != nil {
		return nil, providerhttp.Invalid(p.name, errors.New("cannot create HTTP request"))
	}
	request.Header.Set("Accept", "application/json, text/event-stream")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if p.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	providerhttp.ApplyHeaders(request, p.headers)
	return request, nil
}

type responsesRequest struct {
	Store           bool              `json:"store"`
	Stream          bool              `json:"stream,omitempty"`
	Include         []string          `json:"include,omitempty"`
	Model           string            `json:"model"`
	Input           []any             `json:"input"`
	Tools           []any             `json:"tools,omitempty"`
	ToolChoice      map[string]string `json:"tool_choice,omitempty"`
	Text            *responseText     `json:"text,omitempty"`
	MaxOutputTokens int64             `json:"max_output_tokens,omitempty"`
	Temperature     *float64          `json:"temperature,omitempty"`
	Reasoning       *reasoningConfig  `json:"reasoning,omitempty"`
}

type reasoningConfig struct {
	Effort string `json:"effort"`
}

type inputItem struct {
	Type      string  `json:"type,omitempty"`
	Role      string  `json:"role,omitempty"`
	Content   any     `json:"content,omitempty"`
	CallID    string  `json:"call_id,omitempty"`
	Name      string  `json:"name,omitempty"`
	Arguments string  `json:"arguments,omitempty"`
	Output    *string `json:"output,omitempty"`
}

type responseTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"`
}

type responseText struct {
	Format responseFormat `json:"format"`
}

type responseFormat struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Strict      bool            `json:"strict"`
	Schema      json.RawMessage `json:"schema"`
}

type responsesResponse struct {
	Status            string            `json:"status"`
	Output            []json.RawMessage `json:"output"`
	Usage             responsesUsage    `json:"usage"`
	Error             json.RawMessage   `json:"error"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}

type responsesUsage struct {
	InputTokens        *int64          `json:"input_tokens"`
	OutputTokens       *int64          `json:"output_tokens"`
	TotalTokens        *int64          `json:"total_tokens"`
	Cost               json.RawMessage `json:"cost"`
	InputTokensDetails struct {
		CachedTokens     *int64          `json:"cached_tokens"`
		CacheWriteTokens json.RawMessage `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens *int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (u responsesUsage) counts(response *http.Response) providerhttp.TokenCounts {
	return providerhttp.TokenCounts{
		Input: u.InputTokens, Output: u.OutputTokens, Total: u.TotalTokens,
		CacheRead: u.InputTokensDetails.CachedTokens, CacheWrite: providerhttp.CacheWrite(u.InputTokensDetails.CacheWriteTokens),
		Reasoning: u.OutputTokensDetails.ReasoningTokens, Cost: providerhttp.OpenRouterCost(response, "/api/v1/responses", u.Cost),
	}
}

func errorUsage(response *http.Response, raw []byte) providerapi.Usage {
	return errorCounts(response, raw).InclusivePromptUsage()
}

func errorCounts(response *http.Response, raw []byte) providerhttp.TokenCounts {
	var frame struct {
		Usage responsesUsage `json:"usage"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return providerhttp.TokenCounts{}
	}
	return frame.Usage.counts(response)
}
