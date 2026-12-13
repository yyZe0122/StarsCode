package agent

import (
	"context"
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// The adapter delivers validated WebP bytes synchronously. Consume the host
// callback once and keep only its receipt until the stream has completed.
type imageOutput struct {
	write func(context.Context, []byte) (providerapi.MediaRef, error)
	ref   providerapi.MediaRef
	err   error
}

func (o *imageOutput) receive(ctx context.Context, data []byte) error {
	if o.write == nil {
		o.err = errors.New("provider returned multiple generated images")
		return o.err
	}
	write := o.write
	o.write = nil
	o.ref, o.err = write(ctx, data)
	if o.err == nil && o.ref.MIME != "image/webp" {
		o.err = errors.New("invalid generated image reference")
	}
	if o.err == nil {
		o.err = o.ref.Validate()
	}
	return o.err
}

func (o *imageOutput) message(ctx context.Context, response providerapi.CompletionResponse) (providerapi.Message, error) {
	text := providerapi.Message{Role: providerapi.RoleAssistant, Content: response.Content}
	if o.err != nil {
		return text, o.err
	}
	if o.write != nil || len(response.ToolCalls) != 0 {
		return text, errors.New("expected one generated image without tool calls")
	}
	if err := runExpiry(ctx); err != nil {
		return text, err
	}
	if strings.TrimSpace(text.Content) == "" {
		text.Content = ""
	}
	message, err := providerapi.NewMediaMessage(providerapi.RoleAssistant, text.Content, o.ref)
	if err != nil {
		return providerapi.Message{Role: providerapi.RoleAssistant}, err
	}
	return message, nil
}
