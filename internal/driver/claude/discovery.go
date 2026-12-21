package claude

import (
	"bufio"
	"context"
	"errors"
	"io"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var errModelList = providerapi.WithFailure(errors.New("invalid Claude Code model discovery response"), providerapi.OfficialFailure(ID, "protocol_invalid"))

// DiscoverModels reads the SDK initialize reply without binding a session,
// registering callbacks or sending a user message.
func DiscoverModels(ctx context.Context, launch agentenv.Launch) (models []agentenv.OfficialModel, login string, err error) {
	if !launch.LocalAuth {
		return nil, "unknown", providerapi.WithFailure(providerconfig.ConfigError, providerapi.NewFailure("config_invalid"))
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
		if result := p.ShutdownContext(cleanup); result.Err != nil {
			models, err = nil, errors.Join(err, providerapi.WithFailure(result.Err, providerapi.OfficialFailure(ID, "process_exit")))
		}
		if ctx.Err() != nil {
			models, err = nil, errors.Join(err, ctx.Err())
		}
	}()
	const request = `{"type":"control_request","request_id":"models-1","request":{"subtype":"initialize"}}` + "\n"
	if n, err := io.WriteString(p.Stdin, request); err != nil || n != len(request) {
		return nil, "unknown", errProcessExit
	}
	models, err = readModelList(output, launch.ClaudeVersion, launch.DiscoveryAccount)
	return models, "unknown", err
}

func readModelList(stdout io.Reader, expected string, account *agentenv.Account) ([]agentenv.OfficialModel, error) {
	reader := bufio.NewReaderSize(stdout, maxProtocolLine)
	for {
		line, err := reader.ReadSlice('\n')
		var frame providerconfig.Fields
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) && len(line) == 0 {
			return nil, errors.Join(errProcessExit, err)
		}
		if err != nil || frame.UnmarshalJSON(line) != nil {
			return nil, errModelList
		}
		switch frame["type"] {
		case "control_response":
			reply, _ := frame["response"].(providerconfig.Fields)
			data, _ := reply["response"].(providerconfig.Fields)
			rows, ok := data["models"].([]any)
			version, reported := data["claude_code_version"].(string)
			if frame["isReplay"] != nil && frame["isReplay"] != false || frame["agent_id"] != nil || frame["parent_tool_use_id"] != nil ||
				frame["error"] != nil || reply["error"] != nil || reply["request_id"] != "models-1" || reply["subtype"] != "success" ||
				!reported || version == "" || !ok || len(rows) > 1024 {
				return nil, errModelList
			}
			if !matchesVersion(expected, version) {
				return nil, providerapi.WithFailure(errModelList, providerapi.OfficialFailure(ID, "version_mismatch"))
			}
			if account != nil {
				info, _ := data["account"].(providerconfig.Fields)
				*account = accountSummary(info)
			}
			return projectModels(rows)
		default:
			if err := checkNotice(frame, "", ""); err != nil {
				return nil, err
			}
		}
	}
}

func projectModels(rows []any) ([]agentenv.OfficialModel, error) {
	models := make([]agentenv.OfficialModel, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		fields, _ := row.(providerconfig.Fields)
		value, _ := fields["value"].(string)
		if !ValidModelID(value) || len(value) > 256 || seen[value] {
			return nil, errModelList
		}
		seen[value] = true
		m := agentenv.OfficialModel{ID: value, Name: driver.OfficialDisplayName(fields["displayName"])}
		if enabled, present := fields["supportsEffort"]; !present || enabled == true {
			levels, _ := fields["supportedEffortLevels"].([]any)
			for _, raw := range levels {
				level, _ := raw.(string)
				if !m.AddEffort(level) {
					return nil, errModelList
				}
			}
		}
		models = append(models, m)
	}
	return models, nil
}
