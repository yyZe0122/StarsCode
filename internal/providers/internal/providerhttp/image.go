package providerhttp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func HasMedia(messages []providerapi.Message) bool {
	return slices.ContainsFunc(messages, func(m providerapi.Message) bool { return m.Blocks != nil })
}

var inlineMedia = regexp.MustCompile(`(?i)data:(?:image|audio|video)/[^,\s]+,`)

func HasInlineMedia(value string) bool {
	return inlineMedia.MatchString(value)
}

// Preserve the host's storage sentinel for errors.Is without exposing the
// underlying read error (which can contain paths or media) through Unwrap.
type imageStorageError struct{ cause error }

func (imageStorageError) Error() string          { return "storage_error" }
func (e imageStorageError) Is(target error) bool { return errors.Is(e.cause, target) }

// Media records slots in the order of the validated user blocks on the wire.
// The marker is local to one request and never leaves this encoder.
type Media struct {
	marker string
	refs   []providerapi.MediaRef
	// Video payloads alias the final body for Gemini's response echo check.
	Videos [][]byte
}

func (m *Media) Add(ref providerapi.MediaRef) string {
	if m.marker == "" {
		m.marker = rand.Text()
	}
	m.refs = append(m.refs, ref)
	return m.marker
}

func (m *Media) ImageURL(ref providerapi.MediaRef) string {
	return "data:" + ref.MIME + ";base64," + m.Add(ref)
}

const maxVideoRequestBytes = 12 << 20

var ErrVideoBudget = errors.New("Gemini video request exceeds 12 MiB")

type imageReadyKey struct{}

func WithImageReady(ctx context.Context, ready func(context.Context, []providerapi.MediaRef) error) context.Context {
	return context.WithValue(ctx, imageReadyKey{}, ready)
}

// Marshal serializes the entire request, including tools, replay and stream
// flags, before the first read. Standard Base64 needs no JSON escaping.
func (m *Media) Marshal(ctx context.Context, req providerapi.CompletionRequest, protocol string, payload any) ([]byte, error) {
	skeleton, err := json.Marshal(payload)
	if err != nil || len(m.refs) == 0 {
		return skeleton, err
	}
	marker := []byte(m.marker)
	if bytes.Count(skeleton, marker) != len(m.refs) {
		return nil, errors.New("invalid media slots in request")
	}
	imageLimit, limit := providerconfig.ProtocolImageLimits(protocol)
	video := m.refs[0].IsVideo()
	if video {
		if protocol != providerconfig.ProtocolGeminiGenerate {
			return nil, errors.New("unsupported input video")
		}
		limit = min(limit, maxVideoRequestBytes)
	}
	overBudget := func() error {
		if video {
			return ErrVideoBudget
		}
		return fmt.Errorf("%s image request exceeds %d MiB", protocol, limit>>20)
	}
	size := len(skeleton) - len(marker)*len(m.refs)
	for _, ref := range m.refs {
		if ref.IsVideo() != video {
			return nil, errors.New("cannot combine images and video in one request")
		}
		if !video && ref.Bytes > imageLimit {
			return nil, fmt.Errorf("%s image exceeds %d MiB", protocol, imageLimit>>20)
		}
		size += base64.StdEncoding.EncodedLen(ref.Bytes)
		if size > limit {
			return nil, overBudget()
		}
	}
	if ctx == nil || req.ReadMedia == nil {
		return nil, imageStorageError{}
	}
	body := make([]byte, 0, size)
	for _, ref := range m.refs {
		before, after, _ := bytes.Cut(skeleton, marker)
		body = append(body, before...)
		start := len(body)
		body, err = appendMedia(ctx, req, ref, body)
		if err != nil {
			return nil, err
		}
		if video {
			m.Videos = append(m.Videos, body[start:len(body):len(body)])
		}
		skeleton = after
	}
	body = append(body, skeleton...)
	if len(body) != size || len(body) > limit {
		return nil, overBudget()
	}
	if ready, ok := ctx.Value(imageReadyKey{}).(func(context.Context, []providerapi.MediaRef) error); !video && ok {
		if err := ready(ctx, m.refs); err != nil {
			return nil, imageStorageError{cause: err}
		}
	}
	return body, ctx.Err()
}

// Keep at most one original live and append directly into the final allocation.
func appendMedia(ctx context.Context, req providerapi.CompletionRequest, ref providerapi.MediaRef, dst []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := req.ReadMedia(ctx, ref)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil || len(data) != ref.Bytes || !ref.IsVideo() && providerapi.ValidateInputImage(ref.MIME, data) != nil {
		return nil, imageStorageError{cause: err}
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != ref.SHA256 {
		return nil, imageStorageError{}
	}
	return base64.StdEncoding.AppendEncode(dst, data), nil
}
