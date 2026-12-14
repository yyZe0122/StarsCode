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
)

// DiscoverModels uses a prepared local discovery launch. No thread, turn,
// configuration write or login request is part of this exchange.
func DiscoverModels(ctx context.Context, launch agentenv.Launch) (models []agentenv.OfficialModel, login string, err error) {
	if !launch.LocalAuth || launch.CodexProvider.ID == "" {
		return nil, "unknown", errors.New("Codex discovery requires a local provider")
	}
	launch.CodexDiscovery = true
	rpc, err := startAppServer(ctx, launch, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "unknown", ctx.Err()
		}
		return nil, "unknown", errors.New("could not initialize Codex model discovery")
	}
	defer func() {
		cleanup, cancel := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer cancel()
		if rpc.shutdown(cleanup).Err != nil {
			models, login, err = nil, "unknown", errors.New("could not reclaim Codex model discovery")
		}
		if ctx.Err() != nil {
			models, err = nil, ctx.Err()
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
	if err != nil || json.Unmarshal(raw, &response) != nil || !response.RequiresAuth {
		return "unknown", errors.New("could not verify the Codex login")
	}
	if response.Account == nil {
		return "none", errors.New("sign in to Codex to list models")
	}
	switch response.Account.Type {
	case "chatgpt":
		return "chatgpt", nil
	case "apiKey":
		return "api_key", nil
	default:
		return "unknown", errors.New("unsupported Codex login type")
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
		var page struct {
			Data []catalogModel `json:"data"`
			Next string         `json:"nextCursor"`
		}
		if err != nil || json.Unmarshal(raw, &page) != nil || page.Data == nil || len(page.Data) > limit-rows {
			return nil, errors.New("invalid or oversized Codex model list")
		}
		rows += len(page.Data)
		for _, entry := range page.Data {
			// The wire model is the exact argument for thread/start. Never
			// rewrite it or substitute the catalog row ID or display name.
			if !catalogText(entry.Model) || strings.ContainsFunc(entry.Model, unicode.IsSpace) {
				return nil, errors.New("invalid Codex model identifier")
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
			return nil, errors.New("invalid Codex model pagination")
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
