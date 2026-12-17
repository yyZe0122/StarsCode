package codex

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// At most 16 verified 10 MiB files can exist in one turn's private directory.
const maxImagesPerTurn = 16

// Only a text-only turnStartParams can qualify for the handoff line allowance.
type imageTurnStartParams struct {
	ThreadID string      `json:"threadId"`
	Input    []turnInput `json:"input"`
	Effort   string      `json:"effort,omitempty"`
}

type turnInput struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	Path string `json:"path,omitempty"`
}

func turnImages(opts driver.TurnOptions) ([]providerapi.MediaRef, error) {
	refs := opts.Attachments
	if opts.Media != nil {
		if len(refs) == 0 {
			refs = []providerapi.MediaRef{*opts.Media}
		} else if len(refs) != 1 || refs[0] != *opts.Media {
			return nil, driver.ModalityUnsupported
		}
	}
	if len(refs) == 0 {
		return nil, nil
	}
	if opts.ReadMedia == nil || len(refs) > maxImagesPerTurn || providerapi.ValidateTurnMedia(refs) != nil {
		return nil, driver.ModalityUnsupported
	}
	for _, ref := range refs {
		if ref.IsVideo() || ref.Validate() != nil {
			return nil, driver.ModalityUnsupported
		}
	}
	return refs, nil
}

func imageInputs(ctx context.Context, dir, text string, refs []providerapi.MediaRef, read func(context.Context, providerapi.MediaRef) ([]byte, error)) ([]turnInput, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, errors.New("could not resolve temporary Codex image directory")
	}
	extensions := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp"}
	items := make([]turnInput, 0, len(refs)+1)
	if text != "" {
		items = append(items, turnInput{Type: "text", Text: text})
	}
	for i, ref := range refs {
		if err := workError(ctx); err != nil {
			return nil, err
		}
		data, err := read(ctx, ref)
		if err != nil {
			return nil, err
		}
		if len(data) != ref.Bytes || providerapi.ValidateInputImage(ref.MIME, data) != nil ||
			fmt.Sprintf("%x", sha256.Sum256(data)) != ref.SHA256 {
			return nil, errors.New("Codex input image does not match its reference")
		}
		path := filepath.Join(dir, strconv.Itoa(i)+extensions[ref.MIME])
		if err := os.WriteFile(path, data, 0600); err != nil {
			return nil, errors.New("could not write temporary Codex image")
		}
		items = append(items, turnInput{Type: "localImage", Path: path})
	}
	return items, nil
}
