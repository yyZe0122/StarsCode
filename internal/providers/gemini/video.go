package gemini

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/providers/internal/providerhttp"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const maxVideoRequestBytes = 12 << 20

var (
	errVideoBudget     = errors.New("Gemini video request exceeds 12 MiB")
	errUnexpectedMedia = errors.New("unexpected media in Gemini response")
)

type videoInput struct {
	content, part int
	ref           providerapi.MediaRef
	encoded       string
}

func (v videoInput) rawPart() json.RawMessage {
	ms := v.ref.DurationMS
	end := fmt.Sprintf("%ds", ms/1000)
	if ms%1000 != 0 {
		end = fmt.Sprintf("%d.%03ds", ms/1000, ms%1000)
	}
	raw, _ := json.Marshal(map[string]any{
		"inlineData":    map[string]string{"mimeType": v.ref.MIME, "data": v.encoded},
		"videoMetadata": map[string]any{"fps": 1, "endOffset": end},
	})
	return raw
}

// Blocks have already passed Message.Validate. Record the exact slots so
// history and tool results cannot change where the authorized bytes go.
func (r *generateRequest) addVideo(blocks []providerapi.MessageBlock) error {
	item := content{Role: "user"}
	for _, block := range blocks {
		switch block.Type {
		case "text":
			item.Parts = append(item.Parts, rawPart(part{Text: block.Text}))
		case "video_ref":
			v := videoInput{content: len(r.Contents), part: len(item.Parts), ref: block.Ref}
			r.videos = append(r.videos, v)
			item.Parts = append(item.Parts, v.rawPart())
		default:
			return errors.New("unsupported Gemini input media")
		}
	}
	r.Contents = append(r.Contents, item)
	return nil
}

// The empty data strings include both quotes. Standard Base64 needs no
// JSON escaping, so its encoded length is the entire increase on the wire.
func (r *generateRequest) marshal(ctx context.Context, req providerapi.CompletionRequest) ([]byte, error) {
	body, err := json.Marshal(r)
	if err != nil || len(r.videos) == 0 {
		return body, err
	}
	size := len(body)
	for _, v := range r.videos {
		size += base64.StdEncoding.EncodedLen(v.ref.Bytes)
		if size > maxVideoRequestBytes {
			return nil, errVideoBudget
		}
	}
	if ctx == nil || req.ReadMedia == nil {
		return nil, videoStorageError{}
	}
	for i := range r.videos {
		v := &r.videos[i]
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := req.ReadMedia(ctx, v.ref)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil || len(data) != v.ref.Bytes || fmt.Sprintf("%x", sha256.Sum256(data)) != v.ref.SHA256 {
			return nil, videoStorageError{err}
		}
		v.encoded = base64.StdEncoding.EncodeToString(data)
		r.Contents[v.content].Parts[v.part] = v.rawPart()
	}
	body, err = json.Marshal(r)
	if len(body) > maxVideoRequestBytes {
		return nil, errVideoBudget
	}
	return body, err
}

// Preserve the host's storage sentinel without exposing its error details.
type videoStorageError struct{ cause error }

func (videoStorageError) Error() string          { return "storage_error" }
func (e videoStorageError) Is(target error) bool { return errors.Is(e.cause, target) }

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
		return &providerapi.ProviderError{Provider: name, Kind: providerapi.ErrorProtocol, Err: errors.New("incomplete video response")}
	}
	return err
}

// Inspect a whole frame before emitting its first delta. Scan decoded keys
// so nested, escaped or duplicate media fields cannot hide in opaque Replay.
func rejectMedia(raw []byte, videos []videoInput) error {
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
			if strings.Contains(s, v.encoded) {
				return errUnexpectedMedia
			}
		}
	}
}
