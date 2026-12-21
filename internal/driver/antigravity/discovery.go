package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errModelList = providerapi.WithFailure(errors.New("invalid Antigravity CLI model discovery response"), providerapi.OfficialFailure(ID, "protocol_invalid"))

// DiscoverModels runs only the models command. Its result says nothing
// about the login type or the user's permission to run a particular model.
func DiscoverModels(ctx context.Context, launch agentenv.Launch) (models []agentenv.OfficialModel, login string, err error) {
	raw, err := runQuery(ctx, launch, "--output-format", "json", "models")
	if err != nil {
		return nil, "unknown", err
	}
	models, err = parseModelList(raw)
	return models, "unknown", err
}

// Both commands borrow the instance's verified query launch until teardown.
func runQuery(ctx context.Context, launch agentenv.Launch, args ...string) (raw []byte, err error) {
	if !launch.VerifiedAntigravityQuery() {
		return nil, providerapi.WithFailure(providerconfig.ConfigError, providerapi.NewFailure("config_invalid"))
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd := exec.Command(launch.Path, args...)
	cmd.Dir, cmd.Env = launch.Dir, launch.Env
	p, err := proctree.StartInteractive(cmd)
	if err != nil {
		return nil, providerapi.WithFailure(errExit, providerapi.OfficialFailure(ID, "process_start"))
	}
	p.ShutdownOnCancel(ctx)
	signedOut := make(chan bool, 1)
	go func() { signedOut <- drainQueryStderr(p.Stderr, args) }()
	defer func() {
		_ = p.Stdout.Close()
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		result := p.ShutdownContext(cleanup)
		if err != nil {
			raw, err = nil, queryFailure(ctx, cleanup, raw, err, signedOut)
		}
		if result.Err != nil {
			raw, err = nil, errors.Join(err, providerapi.WithFailure(errExit, providerapi.OfficialFailure(ID, "process_exit")))
		}
		if ctx.Err() != nil {
			raw, err = nil, errors.Join(err, ctx.Err())
		}
	}()
	if err := p.Stdin.Close(); err != nil {
		return nil, providerapi.WithFailure(errExit, providerapi.OfficialFailure(ID, "process_exit"))
	}
	raw, err = io.ReadAll(io.LimitReader(p.Stdout, maxFrame+1))
	if err != nil {
		return nil, providerapi.WithFailure(errExit, providerapi.OfficialFailure(ID, "process_exit"))
	}
	if len(raw) > maxFrame {
		return nil, errStream
	}
	return raw, waitForExit(ctx, p)
}

// Only a match bit leaves the reader. Read one byte past the longest accepted
// message so a longer diagnostic can never match by its prefix.
func drainQueryStderr(r io.Reader, args []string) bool {
	defer io.Copy(io.Discard, r)
	var want string
	switch {
	case slices.Equal(args, []string{"--output-format", "json", "models"}):
		want = "Fetching available models...\nError: Please sign in to view available models. Launch the CLI without arguments to sign in.\n"
	case slices.Equal(args, []string{"usage", "--json"}):
		want = "Error: Please sign in to view account usage. Launch the CLI without arguments to sign in.\n"
	default:
		return false
	}
	crlf := strings.ReplaceAll(want, "\n", "\r\n")
	data, err := io.ReadAll(io.LimitReader(r, int64(len(crlf)+1)))
	return err == nil && (string(data) == want || string(data) == crlf)
}

func queryFailure(ctx, cleanup context.Context, raw []byte, exitErr error, signedOut <-chan bool) error {
	if ctx.Err() != nil {
		return exitErr
	}
	// A refused command can return a structured diagnosis and exit nonzero.
	// Any stdout, including malformed JSON, excludes the stderr-only case.
	if len(raw) != 0 {
		var reply providerconfig.Fields
		if reply.UnmarshalJSON(raw) == nil {
			diagnosis := resultFailure(reply)
			if f := providerapi.FailureOf(diagnosis); f != nil && (f.Code == "not_authenticated" || f.Code == "permission_denied") {
				return diagnosis
			}
		}
		return exitErr
	}
	f := providerapi.FailureOf(exitErr)
	if f == nil || f.Code != "process_exit" || f.ExitCode == nil || *f.ExitCode != 1 {
		return exitErr
	}
	select {
	case matched := <-signedOut:
		if matched && ctx.Err() == nil && cleanup.Err() == nil {
			return providerapi.WithFailure(errExit, providerapi.OfficialFailure(ID, "not_authenticated"))
		}
	case <-ctx.Done():
	case <-cleanup.Done():
	}
	return exitErr
}

func parseModelList(raw []byte) ([]agentenv.OfficialModel, error) {
	// Fields rejects duplicate keys, non-UTF-8 output and trailing JSON.
	var reply providerconfig.Fields
	if reply.UnmarshalJSON(raw) != nil {
		return nil, errModelList
	}
	if err := resultFailure(reply); err != nil {
		return nil, err
	}
	if reply["num_turns"] != json.Number("0") {
		return nil, errModelList
	}
	command, _ := reply["command"].(providerconfig.Fields)
	data, _ := command["data"].(providerconfig.Fields)
	rows, ok := data["models"].([]any)
	if command["name"] != "models" || !ok || len(rows) > 1024 {
		return nil, errModelList
	}
	models := make([]agentenv.OfficialModel, 0, len(rows))
	for _, row := range rows {
		fields, _ := row.(providerconfig.Fields)
		id, _ := fields["id"].(string)
		if !ValidModelID(id) {
			return nil, errModelList
		}
		// Effort variants are distinct CLI slugs. Only the UI groups them.
		models = append(models, agentenv.OfficialModel{ID: id, Name: driver.OfficialDisplayName(fields["label"])})
	}
	return models, nil
}
