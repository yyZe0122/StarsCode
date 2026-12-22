package claude

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	maxImagesPerTurn     = 16
	maxImageBytes        = 5 << 20
	maxImageRequestBytes = 20 << 20 // complete JSONL message, including LF
)

type inputBlock struct {
	Type   string       `json:"type"`
	Text   string       `json:"text,omitempty"`
	Source *imageSource `json:"source,omitempty"`
}

type imageSource struct {
	Type string     `json:"type"`
	MIME string     `json:"media_type"`
	Data imageBytes `json:"data"`
}

var errInputSize = errors.New("Claude Code image request exceeds the input frame limit")

func (u *userFrame) inputLine(ctx context.Context, opts driver.TurnOptions) ([]byte, error) {
	refs := opts.Attachments
	if opts.Media != nil {
		if len(refs) == 0 {
			refs = []providerapi.MediaRef{*opts.Media}
		} else if len(refs) != 1 || refs[0] != *opts.Media {
			return nil, driver.ModalityUnsupported
		}
	}
	if len(refs) == 0 {
		if opts.NotebookContext != nil && !u.ClientComposed {
			raw, err := encodeFrame(u)
			if err != nil {
				return nil, err
			}
			text, err := opts.NotebookInput(ctx, u.Message.Content.(string), maxProtocolLine-len(raw)-1)
			if err != nil {
				return nil, err
			}
			u.Message.Content = text
		}
		return encodeFrame(u)
	}
	if opts.ReadMedia == nil || opts.WorkflowPlanet || opts.Tasks.WorkflowStar ||
		len(refs) > maxImagesPerTurn || providerapi.ValidateTurnMedia(refs) != nil {
		return nil, driver.ModalityUnsupported
	}
	blocks := make([]inputBlock, 0, len(refs)+1)
	if text := u.Message.Content.(string); text != "" {
		if len(text) > maxProtocolLine && !u.ClientComposed {
			return nil, errInputSize
		}
		blocks = append(blocks, inputBlock{Type: "text", Text: text})
	}
	size := 1
	for i, ref := range refs {
		if ref.Validate() != nil || ref.IsVideo() || ref.Bytes > maxImageBytes {
			return nil, fmt.Errorf("Claude Code image %d must be PNG, JPEG or WebP up to 5 MiB: %w", i+1, driver.ModalityUnsupported)
		}
		size += base64.StdEncoding.EncodedLen(ref.Bytes)
		blocks = append(blocks, inputBlock{Type: "image", Source: &imageSource{Type: "base64", MIME: ref.MIME, Data: imageBytes{}}})
	}
	// Marshal the exact envelope and escaped text with empty data strings.
	// Only the base64 bytes are exempt from the ordinary line limit.
	wire := *u
	wire.Message.Content = blocks
	envelope, err := encodeFrame(&wire)
	if err != nil {
		return nil, err
	}
	if size+len(envelope) > maxImageRequestBytes {
		return nil, errInputSize
	}
	if opts.NotebookContext != nil && !u.ClientComposed {
		room := min(maxProtocolLine-1, maxImageRequestBytes-size) - len(envelope)
		if u.Message.Content == "" {
			room -= len(`{"type":"text","text":""},`)
		}
		text, err := opts.NotebookInput(ctx, u.Message.Content.(string), room)
		if err != nil {
			return nil, err
		}
		if text != u.Message.Content {
			if u.Message.Content == "" {
				blocks = append([]inputBlock{{Type: "text", Text: text}}, blocks...)
			} else {
				blocks[0].Text = text
			}
			u.Message.Content, wire.Message.Content = text, blocks
			envelope, err = encodeFrame(&wire)
			if err != nil || size+len(envelope) > maxImageRequestBytes {
				return nil, errInputSize
			}
		}
	}
	size += len(envelope)
	// Quotes in user text are escaped, so this delimiter occurs only at
	// source.data. Fill a single final buffer, one authorized image at a time.
	parts := bytes.SplitAfter(envelope, []byte(`"data":"`))
	if len(parts) != len(refs)+1 {
		return nil, errors.New("invalid Claude Code image envelope")
	}
	line := make([]byte, 0, size)
	for i, ref := range refs {
		if err := workError(ctx); err != nil {
			return nil, err
		}
		data, err := opts.ReadMedia(ctx, ref)
		if err != nil {
			return nil, err
		}
		if len(data) != ref.Bytes || providerapi.ValidateInputImage(ref.MIME, data) != nil ||
			fmt.Sprintf("%x", sha256.Sum256(data)) != ref.SHA256 {
			return nil, fmt.Errorf("Claude Code image %d does not match its reference", i+1)
		}
		line = append(line, parts[i]...)
		line = base64.StdEncoding.AppendEncode(line, data)
	}
	line = append(line, parts[len(refs)]...)
	if len(line)+1 != size {
		return nil, errInputSize
	}
	u.images = refs
	return line, nil
}
