package native

import (
	"context"
	"errors"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type imageEngine struct{ Engine }

func (imageEngine) Run(ctx context.Context, _ string, input string, opts agent.RunOptions) (string, error) {
	if opts.WriteImage == nil {
		return "", errors.New("missing image callback")
	}
	_, err := opts.WriteImage(ctx, []byte(input))
	return "", err
}

func TestNativeImageCallback(t *testing.T) {
	engine := imageEngine{}
	var received string
	opts := driver.TurnOptions{WriteImage: func(_ context.Context, data []byte) (providerapi.MediaRef, error) {
		received += string(data)
		return providerapi.MediaRef{}, nil
	}}
	runner := turnRunner{run: engine.Run}
	if _, err := runner.RunTurn(t.Context(), driver.TurnRequest{Input: "A"}, opts); err != nil {
		t.Fatal(err)
	}
	handle := NewDriver(engine, Binding{}).handle("session", driver.TurnSpec{})
	if _, err := handle.RunTurn(t.Context(), "B", opts); err != nil || received != "AB" {
		t.Fatalf("callbacks=%q err=%v", received, err)
	}
}
