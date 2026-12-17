package codex

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Transport and probe failures already carry their own evidence, including
// the RPC code. Only unclassified discovery replies are protocol failures.
func discoveryError(err error) error {
	if providerapi.FailureOf(err) != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, providerconfig.ConfigError) {
		return providerapi.WithFailure(err, providerapi.NewFailure("config_invalid"))
	}
	return providerapi.WithFailure(err, providerapi.OfficialFailure(ID, "protocol_invalid"))
}

// DiscoverModels uses a prepared local discovery launch. No thread, turn,
// configuration write or login request is part of this exchange.
func DiscoverModels(ctx context.Context, launch agentenv.Launch) (models []agentenv.OfficialModel, login string, err error) {
	if !launch.LocalAuth || launch.CodexProvider.ID == "" {
		return nil, "unknown", providerapi.WithFailure(providerconfig.ConfigError, providerapi.NewFailure("config_invalid"))
	}
	launch.CodexDiscovery = true
	rpc, err := startAppServer(ctx, launch, nil)
	if err != nil {
		return nil, "unknown", discoveryError(err)
	}
	defer func() {
		cleanup, cancel := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer cancel()
		if problem := reclaimError(rpc.shutdown(cleanup)); problem != nil {
			models, err = nil, errors.Join(err, providerapi.WithFailure(problem, providerapi.OfficialFailure(ID, "process_exit")))
		}
		if ctx.Err() != nil {
			models, err = nil, errors.Join(err, ctx.Err())
		}
	}()
	login, err = rpc.loginType(ctx)
	if err != nil {
		return nil, login, err
	}
	models, err = rpc.listModels(ctx, launch.CodexProvider.ID)
	return models, login, err
}

func (t *transport) loginType(ctx context.Context) (string, error) {
	raw, err := t.call(ctx, "account/read", map[string]bool{"refreshToken": false}, nil, nil)
	var response struct {
		Account *struct {
			Type string `json:"type"`
		} `json:"account"`
		RequiresAuth bool `json:"requiresOpenaiAuth"`
	}
	if err != nil {
		return "unknown", discoveryError(err)
	}
	if json.Unmarshal(raw, &response) != nil || !response.RequiresAuth {
		return "unknown", providerapi.WithFailure(errors.New("could not verify the Codex login"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	if response.Account == nil {
		return "none", providerapi.WithFailure(errors.New("sign in to Codex to list models"), providerapi.OfficialFailure(ID, "not_authenticated"))
	}
	switch response.Account.Type {
	case "chatgpt":
		return "chatgpt", nil
	case "apiKey":
		return "api_key", nil
	default:
		return "unknown", discoveryError(errors.New("unsupported Codex login type"))
	}
}

type catalogModel struct {
	Model       string `json:"model"`
	DisplayName string `json:"displayName"`
	Hidden      bool   `json:"hidden"`
	Default     string `json:"defaultReasoningEffort"`
	Supported   []struct {
		Effort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
}

func (t *transport) listModels(ctx context.Context, provider string) ([]agentenv.OfficialModel, error) {
	const limit = 1024
	params := map[string]any{"modelProvider": provider, "includeHidden": true, "limit": 100}
	cursors := make(map[string]bool)
	index := make(map[string]int)
	models := []agentenv.OfficialModel{}
	rows := 0
	for {
		raw, err := t.call(ctx, "model/list", params, nil, nil)
		if err != nil {
			return nil, discoveryError(err)
		}
		var page struct {
			Data []catalogModel `json:"data"`
			Next string         `json:"nextCursor"`
		}
		if json.Unmarshal(raw, &page) != nil || page.Data == nil || len(page.Data) > limit-rows {
			return nil, discoveryError(errors.New("invalid or oversized Codex model list"))
		}
		rows += len(page.Data)
		for _, entry := range page.Data {
			// The wire model is the exact argument for thread/start. Never
			// rewrite it or substitute the catalog row ID or display name.
			if !catalogText(entry.Model) || strings.ContainsFunc(entry.Model, unicode.IsSpace) {
				return nil, discoveryError(errors.New("invalid Codex model identifier"))
			}
			if n, exists := index[entry.Model]; exists {
				if models[n].Hidden && !entry.Hidden {
					models[n] = entry.project()
				}
				continue
			}
			index[entry.Model] = len(models)
			models = append(models, entry.project())
		}
		if page.Next == "" {
			return models, nil
		}
		if len(page.Data) == 0 || rows == limit || cursors[page.Next] || !catalogText(page.Next) {
			return nil, discoveryError(errors.New("invalid Codex model pagination"))
		}
		cursors[page.Next] = true
		params["cursor"] = page.Next
	}
}

func catalogText(value string) bool {
	return value != "" && len(value) <= 256 && strings.TrimSpace(value) == value &&
		!strings.ContainsAny(value, "\\{}") && !strings.HasPrefix(value, "/") &&
		!strings.Contains(value, ":/") && !strings.Contains("/"+value+"/", "/../") &&
		!strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func (entry catalogModel) project() agentenv.OfficialModel {
	model := agentenv.OfficialModel{ID: entry.Model, Hidden: entry.Hidden}
	if catalogText(entry.DisplayName) {
		model.Name = entry.DisplayName
	}
	for _, option := range entry.Supported {
		switch option.Effort {
		case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent":
			if !slices.Contains(model.Efforts, option.Effort) {
				model.Efforts = append(model.Efforts, option.Effort)
			}
		}
	}
	if slices.Contains(model.Efforts, entry.Default) {
		model.DefaultEffort = entry.Default
	}
	return model
}
