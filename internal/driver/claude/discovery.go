package claude

import (
	"bufio"
	"context"
	"errors"
	"io"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

var errModelList = errors.New("invalid Claude Code model discovery response")

// DiscoverModels reads the SDK initialize reply without binding a session,
// registering callbacks or sending a user message.
func DiscoverModels(ctx context.Context, launch agentenv.Launch) (models []agentenv.OfficialModel, login string, err error) {
	if !launch.LocalAuth {
		return nil, "unknown", errors.New("Claude Code discovery requires local authentication")
	}
	ctx, cancel := context.WithTimeout(ctx, startupWait)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, "unknown", err
	}
	p, _, err := startManaged(launchCommand(launch,
		"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--setting-sources=", "--strict-mcp-config", "--no-session-persistence", "--tools", ""))
	if err != nil {
		return nil, "unknown", err
	}
	p.ShutdownOnCancel(ctx)
	// Notices, the reply and any output during shutdown share one budget.
	output := io.LimitReader(p.Stdout, maxProtocolLine)
	defer func() {
		go func() {
			defer p.Stdout.Close()
			_, _ = io.Copy(io.Discard, output)
		}()
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		if p.ShutdownContext(cleanup).Err != nil {
			models, err = nil, errors.New("could not reclaim Claude Code model discovery")
		}
		if ctx.Err() != nil {
			models, err = nil, ctx.Err()
		}
	}()
	const request = `{"type":"control_request","request_id":"models-1","request":{"subtype":"initialize"}}` + "\n"
	if n, err := io.WriteString(p.Stdin, request); err != nil || n != len(request) {
		return nil, "unknown", errors.New("could not initialize Claude Code model discovery")
	}
	models, err = readModelList(output)
	return models, "unknown", err
}

func readModelList(stdout io.Reader) ([]agentenv.OfficialModel, error) {
	reader := bufio.NewReaderSize(stdout, maxProtocolLine)
	for {
		line, err := reader.ReadSlice('\n')
		var frame providerconfig.Fields
		if err != nil || frame.UnmarshalJSON(line) != nil {
			return nil, errModelList
		}
		switch frame["type"] {
		case "system", "keep_alive":
			continue
		case "control_response":
			reply, _ := frame["response"].(providerconfig.Fields)
			data, _ := reply["response"].(providerconfig.Fields)
			rows, ok := data["models"].([]any)
			if reply["request_id"] != "models-1" || reply["subtype"] != "success" ||
				data["claude_code_version"] != PinnedVersion || !ok || len(rows) > 1024 {
				return nil, errModelList
			}
			return projectModels(rows)
		default:
			return nil, errModelList
		}
	}
}

func projectModels(rows []any) ([]agentenv.OfficialModel, error) {
	models := make([]agentenv.OfficialModel, 0, len(rows))
	for _, row := range rows {
		fields, _ := row.(providerconfig.Fields)
		value, _ := fields["value"].(string)
		name, _ := fields["displayName"].(string)
		if !ValidModelID(value) || !driver.SelectionValue(name) {
			return nil, errModelList
		}
		models = append(models, agentenv.OfficialModel{ID: value, Name: name, Efforts: supportedEfforts(fields)})
	}
	return models, nil
}

func supportedEfforts(fields providerconfig.Fields) []string {
	if enabled, present := fields["supportsEffort"]; present && enabled != true {
		return nil
	}
	var efforts []string
	levels, _ := fields["supportedEffortLevels"].([]any)
	for _, raw := range levels {
		level, _ := raw.(string)
		switch level {
		case "low", "medium", "high", "xhigh", "max":
			if !slices.Contains(efforts, level) {
				efforts = append(efforts, level)
			}
		}
	}
	return efforts
}
