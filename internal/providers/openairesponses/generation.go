package openairesponses

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// A paid generation must never be replayed, even if the connection fails
// before we receive its result. Keep the shared client's policy unchanged.
func (p *Provider) generate(ctx context.Context, body []byte, writeImage func(context.Context, []byte) error) (providerapi.CompletionResponse, error) {
	var empty providerapi.CompletionResponse
	req, err := p.newRequest(ctx, http.MethodPost, p.responsesPath, body)
	if err != nil {
		return empty, err
	}
	req.GetBody = nil
	req.Header.Set("Accept", "application/json")
	client := *p.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if err := providerhttp.Dispatch(ctx); err != nil {
		return empty, err
	}
	response, err := client.Do(req)
	if err != nil {
		return empty, generationFailure(providerhttp.NetworkError(p.name, ctx, err))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return empty, generationFailure(providerhttp.StatusError(p.name, response, errorUsage))
	}
	raw, err := providerhttp.ReadLimited(response.Body, min(p.maxBodyBytes, providerhttp.DefaultMaxResponseBytes))
	if err != nil {
		return empty, generationFailure(providerhttp.Protocol(p.name, err))
	}
	result, data, err := decodeGeneration(ctx, response, raw)
	if err != nil {
		return empty, generationFailure(providerhttp.Protocol(p.name, err))
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	err = writeImage(ctx, data)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err != nil {
		return empty, imageWriteError{err}
	}
	return result, nil
}

func generationFailure(err error) error {
	var remote *providerapi.ProviderError
	if errors.As(err, &remote) {
		remote.Retryable = false
		remote.RetryAfter = 0
		// Neither a broken response nor an overflow hint may request a
		// second attempt through the text completion recovery paths.
		if errors.Is(remote.Err, io.ErrUnexpectedEOF) || providerapi.IsContextOverflow(remote.Err) {
			remote.Err = errors.New("image generation did not complete")
		}
	}
	return err
}

// Keep storage sentinels available to errors.Is without exposing the cause.
type imageWriteError struct{ cause error }

func (imageWriteError) Error() string          { return "storage_error" }
func (e imageWriteError) Is(target error) bool { return errors.Is(e.cause, target) }

var errGeneration = errors.New("expected one completed WebP image generation")

// Only text and usage can cross the normal completion boundary. No raw
// output item from a generation, even a reasoning item, enters Replay.
func decodeGeneration(ctx context.Context, response *http.Response, raw []byte) (providerapi.CompletionResponse, []byte, error) {
	var empty providerapi.CompletionResponse
	var frame struct {
		Status string         `json:"status"`
		Usage  responsesUsage `json:"usage"`
		Output []struct {
			Type    string                `json:"type"`
			Status  string                `json:"status"`
			Result  string                `json:"result"`
			Content []responseContentPart `json:"content"`
		} `json:"output"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &frame) != nil {
		return empty, nil, errGeneration
	}
	usage := frame.Usage.counts(response).InclusivePromptUsage()
	providerhttp.ReportUsage(ctx, usage)
	if frame.Status != "completed" || !validOutputFields(raw, true) {
		return empty, nil, errGeneration
	}
	var encoded string
	var text strings.Builder
	for _, item := range frame.Output {
		if item.Type != "image_generation_call" && item.Result != "" || item.Type != "message" && len(item.Content) != 0 {
			return empty, nil, errGeneration
		}
		switch item.Type {
		case "image_generation_call":
			if item.Status != "completed" || item.Result == "" ||
				len(item.Result) > base64.StdEncoding.EncodedLen(providerapi.MaxImageBytes) ||
				strings.ContainsAny(item.Result, "\r\n") {
				return empty, nil, errGeneration
			}
			encoded = item.Result
		case "message":
			for _, part := range item.Content {
				if part.Type != "output_text" || part.isRefusal() {
					return empty, nil, errGeneration
				}
				text.WriteString(part.Text)
			}
		case "reasoning":
			// No opaque reasoning or summary is retained.
		default:
			return empty, nil, errGeneration
		}
	}
	content := text.String()
	if encoded == "" || providerhttp.HasInlineMedia(content) || strings.Contains(content, encoded) {
		return empty, nil, errGeneration
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || providerapi.ValidateImage("image/webp", data) != nil || strings.Contains(content, string(data)) {
		return empty, nil, errGeneration
	}
	return providerapi.CompletionResponse{
		Content: content, Usage: usage, Outcome: providerapi.CompletionComplete, FinishReason: "completed",
	}, data, nil
}
