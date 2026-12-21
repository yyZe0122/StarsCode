package codex

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/yyZe0122/starscode/v2/internal/driver"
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

func modelDiscoveryError(err error, check string) error {
	if check == "" || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrAccountChanged) {
		return err
	}
	f := providerapi.FailureOf(err)
	if f == nil || f.Source != ID || f.Code != "protocol_invalid" || f.Check != "" {
		return err
	}
	checked := *f
	checked.Check = check
	return providerapi.WithFailure(err, &checked)
}

// DiscoverModels uses a prepared local discovery launch. No thread, turn,
// configuration write or login request is part of this exchange.
func DiscoverModels(ctx context.Context, launch agentenv.Launch) (models []agentenv.OfficialModel, login string, err error) {
	if !launch.LocalAuth || launch.CodexProvider.ID == "" {
		return nil, "unknown", providerapi.WithFailure(providerconfig.ConfigError, providerapi.NewFailure("config_invalid"))
	}
	launch.CodexDiscovery = true
	rpc, check, err := startAppServerWithCheck(ctx, launch, nil)
	// Classify only after teardown, when cancellation is final.
	defer func() {
		if err != nil && ctx.Err() == nil {
			err = modelDiscoveryError(err, check)
		}
	}()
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
	login, err = rpc.loginType(ctx, launch.DiscoveryAccount)
	if err != nil {
		check = "account_read"
		return nil, login, err
	}
	models, err = rpc.listModels(ctx, launch.CodexProvider.ID)
	if err != nil {
		check = "model_list"
	}
	return models, login, err
}

func (t *transport) loginType(ctx context.Context, account *agentenv.Account) (string, error) {
	var observe func(rpcMessage) error
	if !t.routing {
		observe = checkAccountChange
	}
	raw, err := t.call(ctx, "account/read", map[string]bool{"refreshToken": false}, observe, nil)
	if err != nil {
		return "unknown", discoveryError(err)
	}
	var response providerconfig.Fields
	if response.UnmarshalJSON(raw) != nil || response["requiresOpenaiAuth"] != true {
		return "unknown", providerapi.WithFailure(errors.New("could not verify the Codex login"), providerapi.OfficialFailure(ID, "protocol_invalid"))
	}
	if response["account"] == nil {
		t.effortPermit.Current(agentenv.Account{State: "signed_out"})
		return "none", providerapi.WithFailure(errors.New("sign in to Codex to list models"), providerapi.OfficialFailure(ID, "not_authenticated"))
	}
	fields, _ := response["account"].(providerconfig.Fields)
	if account != nil {
		*account = accountSummary(fields)
	}
	switch fields["type"] {
	case "chatgpt":
		return "chatgpt", nil
	case "apiKey":
		return "api_key", nil
	default:
		return "unknown", discoveryError(errors.New("unsupported Codex login type"))
	}
}

var errModelList = errors.New("invalid or oversized Codex model list")

func (t *transport) listModels(ctx context.Context, provider string) ([]agentenv.OfficialModel, error) {
	const limit = 1024
	params := map[string]any{"modelProvider": provider, "includeHidden": true, "limit": 100}
	cursors := make(map[string]bool)
	index := make(map[string]int)
	models := []agentenv.OfficialModel{}
	rows := 0
	for {
		raw, err := t.call(ctx, "model/list", params, checkAccountChange, nil)
		if err != nil {
			return nil, discoveryError(err)
		}
		var page providerconfig.Fields
		if page.UnmarshalJSON(raw) != nil {
			return nil, discoveryError(errModelList)
		}
		data, ok := page["data"].([]any)
		next, cursor := page["nextCursor"].(string)
		if !ok || len(data) > limit-rows || page["nextCursor"] != nil && !cursor {
			return nil, discoveryError(errModelList)
		}
		rows += len(data)
		models, err = appendModels(models, index, data)
		if err != nil {
			return nil, discoveryError(err)
		}
		if next == "" {
			return models, nil
		}
		if len(data) == 0 || rows == limit || cursors[next] || !catalogText(next) {
			return nil, discoveryError(errors.New("invalid Codex model pagination"))
		}
		cursors[next] = true
		params["cursor"] = next
	}
}

func catalogText(value string) bool {
	return value != "" && len(value) <= 256 && strings.TrimSpace(value) == value &&
		!strings.ContainsAny(value, "\\{}") && !strings.HasPrefix(value, "/") &&
		!strings.Contains(value, ":/") && !strings.Contains("/"+value+"/", "/../") &&
		!strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func appendModels(models []agentenv.OfficialModel, index map[string]int, data []any) ([]agentenv.OfficialModel, error) {
	for _, raw := range data {
		row, _ := raw.(providerconfig.Fields)
		id, _ := row["model"].(string)
		hidden, flag := row["hidden"].(bool)
		if !catalogText(id) || strings.ContainsFunc(id, unicode.IsSpace) || row["hidden"] != nil && !flag {
			return nil, errModelList
		}
		m := agentenv.OfficialModel{ID: id, Hidden: hidden, Name: driver.OfficialDisplayName(row["displayName"])}
		levels, _ := row["supportedReasoningEfforts"].([]any)
		for _, level := range levels {
			option, _ := level.(providerconfig.Fields)
			effort, _ := option["reasoningEffort"].(string)
			if !m.AddEffort(effort) {
				return nil, errModelList
			}
		}
		if preferred, _ := row["defaultReasoningEffort"].(string); slices.Contains(m.Efforts, preferred) {
			m.DefaultEffort = preferred
		}
		// Prefer the visible row as a whole. Equally ranked duplicates
		// must agree on capabilities, even across pages.
		if n, exists := index[id]; exists {
			prev := models[n]
			if prev.Hidden && !hidden {
				models[n] = m
			} else if prev.Hidden == hidden && (prev.DefaultEffort != m.DefaultEffort || !slices.Equal(prev.Efforts, m.Efforts)) {
				return nil, errModelList
			}
			continue
		}
		index[id] = len(models)
		models = append(models, m)
	}
	return models, nil
}
