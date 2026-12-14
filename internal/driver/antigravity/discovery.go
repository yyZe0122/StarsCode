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
)

var errModelList = errors.New("invalid Antigravity CLI model discovery response")

// DiscoverModels runs only the models command. Its result says nothing
// about the login type or the user's permission to run a particular model.
func DiscoverModels(ctx context.Context, launch agentenv.Launch) (models []agentenv.OfficialModel, login string, err error) {
	if !launch.LocalAuth {
		return nil, "unknown", errors.New("Antigravity discovery requires local authentication")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, "unknown", err
	}
	cmd := exec.Command(launch.Path, "--output-format", "json", "models")
	cmd.Dir, cmd.Env = launch.Dir, launch.Env
	p, err := proctree.StartInteractive(cmd)
	if err != nil {
		return nil, "unknown", errors.New("could not start managed Antigravity CLI")
	}
	p.ShutdownOnCancel(ctx)
	go io.Copy(io.Discard, p.Stderr)
	defer func() {
		_ = p.Stdout.Close()
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		if p.ShutdownContext(cleanup).Err != nil {
			models, err = nil, errors.New("could not reclaim Antigravity CLI model discovery")
		}
		if ctx.Err() != nil {
			models, err = nil, ctx.Err()
		}
	}()
	if p.Stdin.Close() != nil {
		return nil, "unknown", errors.New("could not close Antigravity CLI input")
	}
	raw, err := io.ReadAll(io.LimitReader(p.Stdout, maxFrame+1))
	if err != nil || len(raw) > maxFrame {
		return nil, "unknown", errModelList
	}
	if state, err := p.WaitContext(ctx); err != nil || !state.Success() {
		return nil, "unknown", errors.New("Antigravity CLI model discovery failed")
	}
	models, err = parseModelList(raw)
	return models, "unknown", err
}

func parseModelList(raw []byte) ([]agentenv.OfficialModel, error) {
	// Fields rejects duplicate keys, non-UTF-8 output and trailing JSON.
	var reply providerconfig.Fields
	if reply.UnmarshalJSON(raw) != nil || reply["status"] != "SUCCESS" || reply["num_turns"] != json.Number("0") {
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
