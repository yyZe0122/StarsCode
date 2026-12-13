package providerhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestBodyErrorsKeepOnlySafeCauses(t *testing.T) {
	other := errors.New("unrecognized")
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, io.ErrUnexpectedEOF, other} {
		source := fmt.Errorf("malformed trailer synthetic-sentinel: %w", cause)
		_, readErr := ReadLimited(iotest.ErrReader(source), 64)
		streamErr := SSE(iotest.ErrReader(source), 64, nil)
		for _, err := range []error{readErr, streamErr} {
			if err == nil || strings.Contains(err.Error(), "synthetic-sentinel") || errors.Is(err, source) {
				t.Fatal("provider body error exposed the raw cause")
			}
			if cause != other && !errors.Is(err, cause) {
				t.Fatalf("lost %v", cause)
			}
		}
	}
	var tokens int64
	const number = "123456789123456789123456789"
	err := json.Unmarshal([]byte(number), &tokens)
	if err == nil || strings.Contains(Protocol("test", err).Error(), number) {
		t.Fatal("decoder error exposed the remote number")
	}
}
