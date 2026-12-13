package providerhttp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"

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

// ImageURL is used only while encoding a completion. Assistant images belong
// to history: the adapter can keep their text but must never read the bytes.
func ImageURL(ctx context.Context, req providerapi.CompletionRequest, m providerapi.Message) (string, error) {
	if err := m.Validate(); err != nil {
		return "", err
	}
	if m.Blocks == nil || m.Role == providerapi.RoleAssistant {
		return "", nil
	}
	block := m.Blocks[len(m.Blocks)-1]
	if block.Type != "image_ref" {
		return "", errors.New("unsupported input media")
	}
	if ctx == nil || req.ReadMedia == nil {
		return "", imageStorageError{}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	ref := block.Ref
	data, err := req.ReadMedia(ctx, ref)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err != nil || len(data) != ref.Bytes || providerapi.ValidateImage(ref.MIME, data) != nil {
		return "", imageStorageError{cause: err}
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != ref.SHA256 {
		return "", imageStorageError{}
	}
	return "data:" + ref.MIME + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}
