package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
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
	go io.Copy(io.Discard, p.Stderr)
	defer func() {
		_ = p.Stdout.Close()
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		if result := p.ShutdownContext(cleanup); result.Err != nil {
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
	if err := waitForExit(ctx, p); err != nil {
		// A refused command can return a structured diagnosis and exit nonzero.
		// Preserve the exit code when the envelope offers no specific cause.
		var reply providerconfig.Fields
		if ctx.Err() == nil && reply.UnmarshalJSON(raw) == nil {
			diagnosis := resultFailure(reply)
			if f := providerapi.FailureOf(diagnosis); f != nil && (f.Code == "not_authenticated" || f.Code == "permission_denied") {
				return nil, diagnosis
			}
		}
		return nil, err
	}
	return raw, nil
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
		label, _ := fields["label"].(string)
		if !ValidModelID(id) || !driver.SelectionValue(label) {
			return nil, errModelList
		}
		// Effort variants are distinct CLI slugs. Only the UI groups them.
		models = append(models, agentenv.OfficialModel{ID: id, Name: label})
	}
	return models, nil
}
