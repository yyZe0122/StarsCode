// Package gemini implements the Google Gemini generateContent protocol.
package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type Config struct {
	Name         string
	BaseURL      string
	APIKey       string
	HTTPClient   *http.Client
	MaxBodyBytes int64
	GeneratePath string
	Headers      map[string]string
}

type Provider struct {
	name         string
	baseURL      *url.URL
	apiKey       string
	client       *http.Client
	maxBodyBytes int64
	generatePath string
	headers      http.Header
	redactErrors bool
}

func New(config Config) (*Provider, error) {
	name := strings.TrimSpace(config.Name)
	if name == "" {
		name = "gemini"
	}
	baseURL, err := providerhttp.ParseBaseURL("gemini", config.BaseURL)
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
	generatePath := strings.TrimSpace(config.GeneratePath)
	if generatePath == "" {
		generatePath = "/v1beta/models/{model}:generateContent"
	}
	if !strings.Contains(generatePath, "{model}") {
		return nil, errors.New("gemini completionPath must contain {model}")
	}
	if _, err := providerhttp.Endpoint(baseURL, strings.ReplaceAll(generatePath, "{model}", "model")); err != nil {
		return nil, err
	}
	headers, err := providerhttp.Headers(config.Headers)
	if err != nil {
		return nil, err
	}
	return &Provider{
		name: name, baseURL: baseURL, apiKey: config.APIKey,
		client: client, maxBodyBytes: maxBody, generatePath: generatePath, headers: headers,
		redactErrors: providerhttp.RedactErrors(config.APIKey, headers, generatePath),
	}, nil
}

func (p *Provider) Complete(ctx context.Context, request providerapi.CompletionRequest) (providerapi.CompletionResponse, error) {
	return p.generate(ctx, request, nil)
}

func (p *Provider) Stream(ctx context.Context, request providerapi.CompletionRequest, handler providerapi.StreamHandler) error {
	if handler == nil {
		return providerhttp.Invalid(p.name, errors.New("stream handler is required"))
	}
	_, err := p.generate(ctx, request, handler)
	return err
}

// Keep error redaction and redirect policy local to this call.
func (p Provider) generate(ctx context.Context, request providerapi.CompletionRequest, handler providerapi.StreamHandler) (_ providerapi.CompletionResponse, err error) {
	var empty providerapi.CompletionResponse
	payload, err := p.requestBody(request)
	if err != nil {
		return empty, providerhttp.Invalid(p.name, err)
	}
	endpoint := strings.ReplaceAll(p.generatePath, "{model}", url.PathEscape(request.Model))
	if handler != nil {
		if !strings.Contains(endpoint, ":generateContent") {
			return empty, providerhttp.Invalid(p.name, errors.New("streaming completionPath must end with :generateContent"))
		}
		parsed, err := url.Parse(strings.Replace(endpoint, ":generateContent", ":streamGenerateContent", 1))
		if err != nil {
			return empty, err
		}
		query := parsed.Query()
		query.Set("alt", "sse")
		parsed.RawQuery = query.Encode()
		endpoint = parsed.String()
	}
	body, err := payload.marshal(ctx, request)
	if err != nil {
		return empty, providerhttp.Invalid(p.name, err)
	}
	req, err := p.newRequest(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return empty, err
	}
	video := len(payload.videos) != 0
	classify := providerhttp.GeminiRejection
	p.redactErrors = p.redactErrors || request.SingleAttempt || len(payload.media) != 0
	if video {
		classify = nil
		defer func() { err = videoFailure(p.name, err) }()
	}
	response, err := providerhttp.Do(p.name, p.client, req, video || request.SingleAttempt, classify, errorUsage)
	if err != nil {
		return empty, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return empty, providerhttp.StatusError(p.name, response, errorUsage)
	}
	if handler != nil {
		return empty, p.readStream(ctx, response.Body, request.Model, payload.videos, handler)
	}
	raw, err := providerhttp.ReadLimited(response.Body, p.maxBodyBytes)
	if err != nil {
		return empty, providerhttp.Protocol(p.name, err)
	}
	decoded, err := p.decodeFrame(raw, payload.videos)
	providerhttp.ReportUsage(ctx, decoded.UsageMetadata.counts().InclusivePromptUsage())
	if err != nil {
		return empty, err
	}
	return p.decode(decoded, request.Model)
}

func (p *Provider) decodeFrame(raw []byte, videos [][]byte) (generateResponse, error) {
	var decoded generateResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return generateResponse{}, providerhttp.Protocol(p.name, err)
	}
	if err := rejectMedia(raw, videos); err != nil {
		return decoded, providerhttp.Protocol(p.name, err)
	}
	if len(decoded.Error) > 0 && string(decoded.Error) != "null" {
		return decoded, providerhttp.StreamError(p.name, decoded.Error, p.redactErrors)
	}
	return decoded, nil
}

func (p *Provider) decode(decoded generateResponse, model string) (providerapi.CompletionResponse, error) {
	result := providerapi.CompletionResponse{Usage: decoded.UsageMetadata.counts().InclusivePromptUsage()}
	if reason := decoded.blockReason(); reason != "" {
		result.FinishReason = providerhttp.FinishReason(reason, p.redactErrors)
		return result, nil
	}
	if len(decoded.Candidates) == 0 {
		return providerapi.CompletionResponse{}, providerhttp.Protocol(p.name, errors.New("response has no candidates"))
	}
	candidate := decoded.Candidates[0]
	result.FinishReason = providerhttp.FinishReason(candidate.FinishReason, p.redactErrors)
	switch candidate.FinishReason {
	case "STOP":
		result.Outcome = providerapi.CompletionComplete
	case "MAX_TOKENS":
		result.Outcome = providerapi.CompletionTruncated
	}
	var parts []json.RawMessage
	for index, rawPart := range candidate.Content.Parts {
		if !providerapi.IsReplayBlock(rawPart) {
			continue
		}
		var item part
		if err := json.Unmarshal(rawPart, &item); err != nil {
			return result, providerhttp.Protocol(p.name, err)
		}
		parts = append(parts, rawPart)
		if item.Thought {
			result.Thinking += item.Text
		} else {
			result.Content += item.Text
		}
		if call := item.FunctionCall; call != nil {
			if len(call.Args) == 0 {
				call.Args = json.RawMessage(`{}`)
			}
			if strings.TrimSpace(call.Name) == "" || (call.ID != "" && strings.TrimSpace(call.ID) == "") || !json.Valid(call.Args) {
				if result.Outcome == providerapi.CompletionComplete {
					return result, providerhttp.Protocol(p.name, errors.New("invalid function call"))
				}
				continue
			}
			id := call.ID
			if id == "" {
				id = fmt.Sprintf("gemini-call-%d", index)
			}
			result.ToolCalls = append(result.ToolCalls, providerapi.ToolCall{ID: id, Name: call.Name, Arguments: string(call.Args)})
		}
	}
	if len(parts) > 0 {
		replay, _ := json.Marshal(parts)
		result.Replay = &providerapi.Replay{Provider: p.name + "/gemini", Model: model, Data: replay}
	}
	return result, nil
}

func (p *Provider) readStream(ctx context.Context, body io.Reader, model string, videos [][]byte, handler providerapi.StreamHandler) error {
	var all generateResponse
	var usage providerhttp.TokenCounts
	defer func() { providerhttp.ReportUsage(ctx, usage.InclusivePromptUsage()) }()
	var seenCandidate, ambiguous bool
	all.Candidates = []generateCandidate{{}}
	current := &all.Candidates[0]
	err := providerhttp.SSE(body, p.maxBodyBytes, func(eventName string, raw []byte) (bool, error) {
		chunk, err := p.decodeFrame(raw, videos)
		// A repeated finish or an error with a candidate must identify the
		// same single candidate. A usage-only frame has no such ambiguity.
		if len(chunk.Candidates) != 0 {
			ambiguous = ambiguous || len(chunk.Candidates) != 1 || seenCandidate && chunk.Candidates[0].Index != current.Index
		}
		if err == nil && strings.TrimSpace(eventName) == "error" {
			err = providerhttp.StreamError(p.name, raw, p.redactErrors)
		}
		block := chunk.blockReason()
		if err == nil && current.FinishReason != "" && block != "" {
			err = providerhttp.Protocol(p.name, fmt.Errorf("Gemini frame after finish reason %q", providerhttp.FinishReason(current.FinishReason, p.redactErrors)))
		}
		if err != nil {
			if len(chunk.Candidates) == 0 || !ambiguous {
				usage.Merge(chunk.UsageMetadata.counts())
			}
			return false, err
		}
		if block != "" {
			// Keep the block even if a later usage update repeats STOP.
			all.PromptFeedback.BlockReason = block
		}
		if chunk.PromptFeedback.BlockReason != "" {
			usage.Merge(chunk.UsageMetadata.counts())
			return true, nil
		}
		if len(chunk.Candidates) == 0 {
			usage.Merge(chunk.UsageMetadata.counts())
			return false, nil
		}
		candidate := chunk.Candidates[0]
		if previous := current.FinishReason; previous != "" {
			if reason := candidate.FinishReason; reason != "" && reason != previous {
				return false, providerhttp.Protocol(p.name, fmt.Errorf("conflicting finish reasons %q and %q",
					providerhttp.FinishReason(previous, p.redactErrors), providerhttp.FinishReason(reason, p.redactErrors)))
			}
			if ambiguous || candidate.FinishReason == "" || !candidate.Content.empty() {
				return false, providerhttp.Protocol(p.name, fmt.Errorf("Gemini frame after finish reason %q", providerhttp.FinishReason(previous, p.redactErrors)))
			}
			usage.Merge(chunk.UsageMetadata.counts())
			return false, nil
		}
		usage.Merge(chunk.UsageMetadata.counts())
		seenCandidate = true
		current.Index, current.FinishReason = candidate.Index, candidate.FinishReason
		if all.PromptFeedback.BlockReason != "" {
			return false, nil
		}
		current.Content.Parts = append(current.Content.Parts, candidate.Content.Parts...)
		for _, rawPart := range candidate.Content.Parts {
			if !providerapi.IsReplayBlock(rawPart) {
				continue
			}
			var item part
			if err := json.Unmarshal(rawPart, &item); err != nil {
				return false, providerhttp.Protocol(p.name, err)
			}
			if item.Text != "" {
				event := providerapi.StreamEvent{Type: providerapi.StreamDelta, ContentDelta: item.Text}
				if item.Thought {
					event = providerapi.StreamEvent{Type: providerapi.StreamThinking, ThinkingDelta: item.Text}
				}
				if err := handler(event); err != nil {
					return false, err
				}
			}
		}
		return false, nil
	})
	if err != nil && !errors.Is(err, providerhttp.ErrStreamEOF) {
		return err
	}
	if current.FinishReason == "" && all.PromptFeedback.BlockReason == "" {
		return providerhttp.Protocol(p.name, fmt.Errorf("incomplete Gemini stream: %w", err))
	}
	final, err := p.decode(all, model)
	if err != nil {
		return err
	}
	final.Content = ""
	final.Thinking = ""
	final.Usage = usage.InclusivePromptUsage()
	return providerapi.EmitResponse(final, handler)
}

func (p *Provider) requestBody(request providerapi.CompletionRequest) (*generateRequest, error) {
	if strings.TrimSpace(request.Model) == "" || len(request.Messages) == 0 {
		return nil, errors.New("model and at least one message are required")
	}
	if strings.TrimSpace(request.ReasoningEffort) != "" {
		return nil, errors.New("reasoning effort is not supported by gemini")
	}
	payload := generateRequest{}
	toolNamesByID := make(map[string]string)
	wireIDsByID := make(map[string]string)
	for index, message := range request.Messages {
		if message.Blocks != nil {
			if err := message.Validate(); err != nil {
				return nil, err
			}
			if message.Role == providerapi.RoleUser {
				payload.addMedia(message.Blocks)
				continue
			}
			// Assistant images are history only. Keep any accompanying text.
			message.Content = message.Text()
		}
		switch message.Role {
		case providerapi.RoleSystem:
			if message.ToolCallID != "" || len(message.ToolCalls) > 0 {
				return nil, fmt.Errorf("system message %d cannot contain tool calls", index)
			}
			if message.Content != "" {
				if payload.SystemInstruction == nil {
					payload.SystemInstruction = &content{}
				}
				payload.SystemInstruction.Parts = append(payload.SystemInstruction.Parts, rawPart(part{Text: message.Content}))
			}
		case providerapi.RoleUser:
			if message.ToolCallID != "" || len(message.ToolCalls) > 0 {
				return nil, fmt.Errorf("user message %d cannot contain tool calls", index)
			}
			parts := []json.RawMessage{rawPart(part{Text: message.Content})}
			payload.Contents = append(payload.Contents, content{Role: "user", Parts: parts})
		case providerapi.RoleAssistant:
			if message.ToolCallID != "" {
				return nil, fmt.Errorf("assistant message %d cannot contain a tool call ID", index)
			}
			converted := content{Role: "model"}
			if message.Content != "" {
				converted.Parts = append(converted.Parts, rawPart(part{Text: message.Content}))
			}
			for _, call := range message.ToolCalls {
				if strings.TrimSpace(call.ID) == "" || strings.TrimSpace(call.Name) == "" || !json.Valid([]byte(call.Arguments)) {
					return nil, fmt.Errorf("assistant message %d has an invalid tool call", index)
				}
				toolNamesByID[call.ID] = call.Name
				wireIDsByID[call.ID] = call.ID
				converted.Parts = append(converted.Parts, rawPart(part{FunctionCall: &functionCall{ID: call.ID, Name: call.Name, Args: json.RawMessage(call.Arguments)}}))
			}
			replay, err := providerapi.ReplayBlocks(message.ReplayFor(p.name+"/gemini", request.Model))
			if err != nil {
				return nil, err
			}
			if len(replay) > 0 {
				if err := rejectMedia(message.Replay.Data, nil); err != nil {
					return nil, err
				}
				converted.Parts = replay
				callIndex := 0
				for _, rawPart := range converted.Parts {
					var native part
					if err := json.Unmarshal(rawPart, &native); err != nil {
						return nil, err
					}
					if native.FunctionCall != nil {
						if callIndex >= len(message.ToolCalls) {
							return nil, errors.New("native Gemini calls differ from stored tool calls")
						}
						wireIDsByID[message.ToolCalls[callIndex].ID] = native.FunctionCall.ID
						callIndex++
					}
				}
				if callIndex != len(message.ToolCalls) {
					return nil, errors.New("native Gemini tool calls are incomplete")
				}
			}
			if len(converted.Parts) == 0 {
				continue
			}
			payload.Contents = append(payload.Contents, converted)
		case providerapi.RoleTool:
			if strings.TrimSpace(message.ToolCallID) == "" || len(message.ToolCalls) > 0 {
				return nil, fmt.Errorf("tool message %d requires a tool call ID and cannot contain tool calls", index)
			}
			name := toolNamesByID[message.ToolCallID]
			if name == "" {
				return nil, fmt.Errorf("tool message %d references an unknown tool call", index)
			}
			response := json.RawMessage(nil)
			if json.Valid([]byte(message.Content)) && strings.HasPrefix(strings.TrimSpace(message.Content), "{") {
				response = json.RawMessage(message.Content)
			} else {
				encoded, _ := json.Marshal(map[string]string{"output": message.Content})
				response = encoded
			}
			result := rawPart(part{FunctionResponse: &functionResponse{ID: wireIDsByID[message.ToolCallID], Name: name, Response: response}})
			n := len(payload.Contents)
			if n > 0 && payload.Contents[n-1].Role == "user" {
				payload.Contents[n-1].Parts = append(payload.Contents[n-1].Parts, result)
			} else {
				payload.Contents = append(payload.Contents, content{Role: "user", Parts: []json.RawMessage{result}})
			}
		default:
			return nil, fmt.Errorf("message %d has invalid role", index)
		}
	}
	if len(payload.Contents) == 0 {
		return nil, errors.New("at least one non-system message is required")
	}
	if len(request.Tools) > 0 {
		declarations := make([]functionDeclaration, 0, len(request.Tools))
		for index, tool := range request.Tools {
			if strings.TrimSpace(tool.Name) == "" || !json.Valid(tool.InputSchema) {
				return nil, fmt.Errorf("tool %d requires a name and valid input schema", index)
			}
			declarations = append(declarations, functionDeclaration{Name: tool.Name, Description: tool.Description, Parameters: tool.InputSchema})
		}
		payload.Tools = []geminiTool{{FunctionDeclarations: declarations}}
	}
	if request.MaxOutputTokens > 0 || request.Temperature != nil || request.ResponseSchema != nil {
		payload.GenerationConfig = &generationConfig{MaxOutputTokens: request.MaxOutputTokens, Temperature: request.Temperature}
	}
	if request.ResponseSchema != nil {
		if strings.TrimSpace(request.ResponseSchema.Name) == "" || !json.Valid(request.ResponseSchema.Schema) {
			return nil, errors.New("response JSON schema name and valid schema are required")
		}
		payload.GenerationConfig.ResponseMIMEType = "application/json"
		payload.GenerationConfig.ResponseJSONSchema = request.ResponseSchema.Schema
	}
	return &payload, nil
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
		request.Header.Set("x-goog-api-key", p.apiKey)
	}
	providerhttp.ApplyHeaders(request, p.headers)
	return request, nil
}

type generateRequest struct {
	media             []mediaInput
	videos            [][]byte
	SystemInstruction *content          `json:"system_instruction,omitempty"`
	Contents          []content         `json:"contents"`
	Tools             []geminiTool      `json:"tools,omitempty"`
	GenerationConfig  *generationConfig `json:"generationConfig,omitempty"`
}

type content struct {
	Role  string            `json:"role,omitempty"`
	Parts []json.RawMessage `json:"parts"`
}

func (c content) empty() bool {
	if c.Role != "" && c.Role != "model" {
		return false
	}
	for _, raw := range c.Parts {
		// Even a part without visible text can carry a call, signature or replay data.
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || len(fields) != 1 || string(fields["text"]) != `""` {
			return false
		}
	}
	return true
}

type part struct {
	Thought          bool              `json:"thought,omitempty"`
	ThoughtSignature string            `json:"thoughtSignature,omitempty"`
	Text             string            `json:"text,omitempty"`
	FunctionCall     *functionCall     `json:"functionCall,omitempty"`
	FunctionResponse *functionResponse `json:"functionResponse,omitempty"`
}

type functionCall struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type functionResponse struct {
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response"`
}

type geminiTool struct {
	FunctionDeclarations []functionDeclaration `json:"functionDeclarations"`
}

type functionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type generationConfig struct {
	MaxOutputTokens    int64           `json:"maxOutputTokens,omitempty"`
	Temperature        *float64        `json:"temperature,omitempty"`
	ResponseMIMEType   string          `json:"responseMimeType,omitempty"`
	ResponseJSONSchema json.RawMessage `json:"responseJsonSchema,omitempty"`
}

type safetyRatings []struct {
	Blocked bool `json:"blocked"`
}

func (ratings safetyRatings) blocked() bool {
	for _, rating := range ratings {
		if rating.Blocked {
			return true
		}
	}
	return false
}

type generateCandidate struct {
	Index         int           `json:"index"`
	Content       content       `json:"content"`
	FinishReason  string        `json:"finishReason"`
	SafetyRatings safetyRatings `json:"safetyRatings"`
}

type generateResponse struct {
	Candidates     []generateCandidate `json:"candidates"`
	UsageMetadata  geminiUsage         `json:"usageMetadata"`
	Error          json.RawMessage     `json:"error,omitempty"`
	PromptFeedback struct {
		BlockReason   string        `json:"blockReason"`
		SafetyRatings safetyRatings `json:"safetyRatings"`
	} `json:"promptFeedback"`
}

func (r generateResponse) blockReason() string {
	if r.PromptFeedback.BlockReason != "" {
		return r.PromptFeedback.BlockReason
	}
	if r.PromptFeedback.SafetyRatings.blocked() {
		return "SAFETY"
	}
	for _, candidate := range r.Candidates {
		if candidate.SafetyRatings.blocked() {
			return "SAFETY"
		}
	}
	return ""
}

type geminiUsage struct {
	PromptTokenCount        *int64 `json:"promptTokenCount"`
	CandidatesTokenCount    *int64 `json:"candidatesTokenCount"`
	TotalTokenCount         *int64 `json:"totalTokenCount"`
	CachedContentTokenCount *int64 `json:"cachedContentTokenCount"`
	ThoughtsTokenCount      *int64 `json:"thoughtsTokenCount"`
}

func (u geminiUsage) counts() providerhttp.TokenCounts {
	return providerhttp.TokenCounts{
		Input: u.PromptTokenCount, Output: u.CandidatesTokenCount, Total: u.TotalTokenCount,
		CacheRead: u.CachedContentTokenCount, Reasoning: u.ThoughtsTokenCount,
	}
}

func errorUsage(_ *http.Response, raw []byte) providerapi.Usage {
	var frame struct {
		Usage geminiUsage `json:"usageMetadata"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return providerapi.Usage{}
	}
	return frame.Usage.counts().InclusivePromptUsage()
}

func rawPart(p part) json.RawMessage { raw, _ := json.Marshal(p); return raw }
