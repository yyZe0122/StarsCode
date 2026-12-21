package antigravity

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func TestQuerySignInDiagnosis(t *testing.T) {
	models := []string{"--output-format", "json", "models"}
	usage := []string{"usage", "--json"}
	const modelPrompt = "Fetching available models...\nError: Please sign in to view available models. Launch the CLI without arguments to sign in.\n"
	const usagePrompt = "Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.\n"
	modelCRLF := strings.ReplaceAll(modelPrompt, "\n", "\r\n")
	for _, tc := range []struct {
		name           string
		args           []string
		stderr, stdout string
		exit           int32
		code           string
	}{
		{"models", models, modelPrompt, "", 1, "not_authenticated"},
		{"usage", usage, usagePrompt, "", 1, "not_authenticated"},
		{"models CRLF", models, modelCRLF, "", 1, "not_authenticated"},
		{"usage CRLF", usage, strings.ReplaceAll(usagePrompt, "\n", "\r\n"), "", 1, "not_authenticated"},
		{"swapped models", models, usagePrompt, "", 1, "process_exit"},
		{"swapped usage", usage, modelPrompt, "", 1, "process_exit"},
		{"extra argument", []string{"usage", "--json", "--other"}, usagePrompt, "", 1, "process_exit"},
		{"exit alone", usage, "", "", 1, "process_exit"},
		{"other exit", models, modelPrompt, "", 17, "process_exit"},
		{"missing progress", models, strings.TrimPrefix(modelPrompt, "Fetching available models...\n"), "", 1, "process_exit"},
		{"truncated", usage, strings.TrimSuffix(usagePrompt, "\n"), "", 1, "process_exit"},
		{"mixed line endings", models, strings.Replace(modelPrompt, "\n", "\r\n", 1), "", 1, "process_exit"},
		{"one byte extra", models, modelCRLF + "x", "", 1, "process_exit"},
		{"prefixed", usage, "private-marker\n" + usagePrompt, "", 1, "process_exit"},
		{"oversized", models, modelPrompt + strings.Repeat("private-marker", 1<<15), "", 1, "process_exit"},
		{"translated", usage, "Error: 请先登录以查看账户用量。\n", "", 1, "process_exit"},
		{"stdout whitespace", usage, usagePrompt, "\n", 1, "process_exit"},
		{"invalid stdout", models, modelPrompt, "private-marker", 1, "process_exit"},
		{"other status", usage, usagePrompt, `{"status":"FAILED","error":"private-marker"}`, 1, "process_exit"},
		{"structured permission", usage, usagePrompt, `{"status":"PERMISSION_DENIED"}`, 1, "permission_denied"},
		{"structured login", models, "private-marker", `{"status":"UNAUTHENTICATED"}`, 17, "not_authenticated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.NewReader(tc.stderr)
			signedOut := make(chan bool, 1)
			signedOut <- drainQueryStderr(iotest.HalfReader(input), tc.args)
			if input.Len() != 0 {
				t.Fatal("stderr was not drained")
			}
			exit := providerapi.OfficialFailure(ID, "process_exit")
			exit.ExitCode = new(tc.exit)
			err := queryFailure(t.Context(), t.Context(), []byte(tc.stdout), providerapi.WithFailure(errExit, exit), signedOut)
			f := providerapi.FailureOf(err)
			if f == nil || f.Source != ID || f.Code != tc.code || err.Error() != tc.code {
				t.Fatalf("failure = %+v, want only %s", f, tc.code)
			}
			if tc.code == "process_exit" && (f.ExitCode == nil || *f.ExitCode != tc.exit) {
				t.Fatalf("lost exit code %d", tc.exit)
			}
			if tc.code == "not_authenticated" && (!errors.Is(err, errExit) || f.ExitCode != nil) {
				t.Fatal("authentication failure differs from structured command failure")
			}
		})
	}
	partial := io.MultiReader(strings.NewReader(usagePrompt), iotest.ErrReader(io.ErrUnexpectedEOF))
	if drainQueryStderr(partial, usage) {
		t.Fatal("matched without a clean stderr EOF")
	}
}

func TestQuerySignInRespectsCancellationAndTeardown(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	exit := providerapi.OfficialFailure(ID, "process_exit")
	exit.ExitCode = new(int32(1))
	exitErr := providerapi.WithFailure(errExit, exit)
	signedOut := make(chan bool, 1)
	signedOut <- true
	if queryFailure(cancelled, t.Context(), nil, exitErr, signedOut) != exitErr {
		t.Fatal("cancelled query reported a login failure")
	}
	if queryFailure(t.Context(), cancelled, nil, exitErr, signedOut) != exitErr {
		t.Fatal("cancelled teardown reported a login failure")
	}
	if queryFailure(t.Context(), cancelled, nil, exitErr, make(chan bool)) != exitErr {
		t.Fatal("incomplete stderr replaced the exit status")
	}
}
