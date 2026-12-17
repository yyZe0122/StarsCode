package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var (
	errVideoBudget     = providerhttp.ErrVideoBudget
	errUnexpectedMedia = errors.New("unexpected media in Gemini response")
)

type mediaInput struct {
	content, part int
	ref           providerapi.MediaRef
}

func (v mediaInput) rawPart(data string) json.RawMessage {
	item := map[string]any{"inlineData": map[string]string{"mimeType": v.ref.MIME, "data": data}}
	if v.ref.IsVideo() {
		ms := v.ref.DurationMS
		end := fmt.Sprintf("%ds", ms/1000)
		if ms%1000 != 0 {
			end = fmt.Sprintf("%d.%03ds", ms/1000, ms%1000)
		}
		item["videoMetadata"] = map[string]any{"fps": 1, "endOffset": end}
	}
	raw, _ := json.Marshal(item)
	return raw
}

// Blocks have already passed Message.Validate. Record the exact slots so
// history and tool results cannot change where the authorized bytes go.
func (r *generateRequest) addMedia(blocks []providerapi.MessageBlock) {
	item := content{Role: "user"}
	for _, block := range blocks {
		switch block.Type {
		case "text":
			item.Parts = append(item.Parts, rawPart(part{Text: block.Text}))
		case "image_ref", "video_ref":
			v := mediaInput{content: len(r.Contents), part: len(item.Parts), ref: block.Ref}
			r.media = append(r.media, v)
			item.Parts = append(item.Parts, v.rawPart(""))
		}
	}
	r.Contents = append(r.Contents, item)
}

func (r *generateRequest) marshal(ctx context.Context, req providerapi.CompletionRequest) ([]byte, error) {
	var media providerhttp.Media
	for _, v := range r.media {
		r.Contents[v.content].Parts[v.part] = v.rawPart(media.Add(v.ref))
	}
	body, err := media.Marshal(ctx, req, providerconfig.ProtocolGeminiGenerate, r)
	r.videos = media.Videos
	return body, err
}

func videoFailure(name string, err error) error {
	if err == nil {
		return nil
	}
	var remote *providerapi.ProviderError
	if errors.As(err, &remote) {
		failure := *remote
		failure.Retryable, failure.RetryAfter = false, 0
		if errors.Is(err, io.ErrUnexpectedEOF) || providerapi.IsContextOverflow(err) {
			failure.Err = errors.New("video request did not complete")
		}
		return &failure
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return &providerapi.ProviderError{Failure: providerapi.NewFailure("connection_interrupted"), Provider: name, Kind: providerapi.ErrorProtocol, Err: errors.New("incomplete video response")}
	}
	return err
}

// Inspect a whole frame before emitting its first delta. Scan decoded keys
// so nested, escaped or duplicate media fields cannot hide in opaque Replay.
func rejectMedia(raw []byte, videos [][]byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		s, ok := token.(string)
		if !ok {
			continue
		}
		switch strings.ToLower(s) {
		case "inlinedata", "inline_data", "filedata", "file_data", "videometadata", "video_metadata":
			if bytes.HasPrefix(bytes.TrimLeft(raw[dec.InputOffset():], " \t\r\n"), []byte(":")) {
				return errUnexpectedMedia
			}
		}
		if providerhttp.HasInlineMedia(s) {
			return errUnexpectedMedia
		}
		for _, v := range videos {
			if len(s) >= len(v) && bytes.Contains([]byte(s), v) {
				return errUnexpectedMedia
			}
		}
	}
}
