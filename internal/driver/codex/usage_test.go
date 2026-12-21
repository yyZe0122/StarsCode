package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Reuse the test binary as an offline stdio peer for read-only queries.
func TestMain(m *testing.M) {
	home := os.Getenv("STARSCODE_TEST_CODEX_QUOTA_HOME")
	if home == "" {
		os.Exit(m.Run())
	}
	if os.Args[1] == "--version" {
		fmt.Println("codex-cli", agentenv.CodexVersion)
		return
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	accountType, nextType, _ := strings.Cut(os.Getenv("STARSCODE_TEST_QUOTA_TYPES"), ",")
	for {
		var req rpcMessage
		if in.Decode(&req) != nil {
			return
		}
		var result string
		switch req.Method {
		case "initialize":
			raw, _ := json.Marshal(initResponse{UserAgent: "codex/" + agentenv.CodexVersion, CodexHome: home})
			result = string(raw)
		case "initialized":
			continue
		case "config/read":
			result = `{"config":{"sandbox_mode":"read-only","check_for_update_on_startup":false,"analytics":{"enabled":false},
				"cli_auth_credentials_store":"file","mcp_oauth_credentials_store":"file","project_doc_max_bytes":0,"agents":{"enabled":false},
				"features":{"hooks":false,"plugins":false,"apps":false,"skip_host_skill_discovery":true,"multi_agent_v2":false,
				"tool_call_mcp_elicitation":true,"default_mode_request_user_input":true}}}`
		case "configRequirements/read":
			result = `{"requirements":null}`
		case "modelProvider/list":
			result = `{"defaultProviderId":"openai","data":[{"id":"openai"}]}`
		case "account/read":
			if string(req.Params) != `{"refreshToken":false}` {
				os.Exit(2)
			}
			result = `{"account":{"type":"chatgpt","userId":"fixture"},"requiresOpenaiAuth":true}`
			if accountType != "" {
				result = fmt.Sprintf(`{"account":{"type":%q},"requiresOpenaiAuth":true}`, accountType)
			}
			if nextType != "" {
				accountType = nextType
			}
		case "model/list":
			var params struct {
				ModelProvider, Cursor string
				IncludeHidden         bool
				Limit                 int
			}
			if json.Unmarshal(req.Params, &params) != nil || !params.IncludeHidden || params.ModelProvider != "openai" || params.Limit != 100 {
				os.Exit(2)
			}
			switch params.Cursor {
			case "":
				result = `{"data":[{"model":"alpha","hidden":true,"supportedReasoningEfforts":[{"reasoningEffort":"low"}]},{"model":"beta","hidden":true}],"nextCursor":"second"}`
			case "second":
				result = `{"data":[{"model":"alpha","supportedReasoningEfforts":[{"reasoningEffort":"Future.A_2-3"}],"defaultReasoningEffort":"low"}],"nextCursor":null}`
			default:
				os.Exit(2)
			}
		case "account/rateLimits/read":
			if os.Getenv("STARSCODE_TEST_QUOTA_REJECT") == "1" {
				_ = out.Encode(rpcMessage{ID: req.ID, Error: json.RawMessage(`{"code":-32001,"message":"fixture"}`)})
				continue
			}
			if os.Getenv("STARSCODE_TEST_ACCOUNT_SWITCH") == "1" {
				fmt.Println(`{"method":"account/updated","params":{}}`)
			}
			fmt.Println(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":7,"windowDurationMins":300}}}}`)
			result = `{"rateLimits":{"primary":{"usedPercent":100,"resetsAt":1800000000}},
				"rateLimitsByLimitId":{"codex":{"secondary":{"usedPercent":0}},"review":{"primary":{}}}}`
		default:
			os.Exit(2)
		}
		if out.Encode(rpcMessage{ID: req.ID, Result: json.RawMessage(result)}) != nil {
			os.Exit(2)
		}
	}
}

func TestReadRateLimitsAccountType(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	for _, tc := range []struct {
		types, want   string
		owner, reject bool
	}{
		{"", "chatgpt", true, true},
		{"chatgpt", "chatgpt", false, true}, // No userId.
		{"apiKey", "apiKey", false, true},
		{"amazonBedrock", "amazonBedrock", false, true},
		{"gcp", "gcp", false, true},
		{"unrecognized", "", false, true},
		{"apiKey,apiKey", "apiKey", false, false},
		{"apiKey,amazonBedrock", "apiKey", false, false},
		{"gcp,chatgpt", "gcp", false, false},
	} {
		t.Run(tc.types, func(t *testing.T) {
			var account agentenv.Account
			launch := agentenv.Launch{Path: path, Dir: home, AuthDir: home, DiscoveryAccount: &account,
				CodexAuthStore: "file", CodexVersion: agentenv.CodexVersion, CodexProvider: agentenv.CodexProvider{ID: "openai"},
				Env: []string{"STARSCODE_TEST_CODEX_QUOTA_HOME=" + home, "STARSCODE_TEST_QUOTA_TYPES=" + tc.types}}
			if tc.reject {
				launch.Env = append(launch.Env, "STARSCODE_TEST_QUOTA_REJECT=1")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var offered bool
			limits, err := ReadRateLimits(ctx, launch, func(owner [32]byte) bool {
				offered = true
				return owner == account.Owner
			})
			if account.AuthType != tc.want || (account.Owner != [32]byte{}) != tc.owner || offered != tc.owner {
				t.Fatal("wrong first account observation or cache eligibility")
			}
			switch {
			case tc.owner:
				if err != nil || limits.RateLimits != nil {
					t.Fatal("verified owner did not reuse its reading", err)
				}
			case tc.reject:
				f := providerapi.FailureOf(err)
				if limits.RateLimits != nil || f == nil || f.Code != "rpc_rejected" || f.RPCCode == nil || *f.RPCCode != -32001 {
					t.Fatal("lost rate limit failure", err)
				}
			case tc.types == "apiKey,apiKey":
				if err != nil || limits.RateLimits == nil {
					t.Fatal("unchanged ownerless login lost its fresh result", err)
				}
			case limits.RateLimits != nil || !errors.Is(err, ErrAccountChanged):
				t.Fatal("missed a change between two ownerless account reads", err)
			}
		})
	}
}

func TestReadRateLimitsMergesDefaultAndCategorizedWindows(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	launch := agentenv.Launch{Path: path, Dir: home, AuthDir: home, Env: []string{"STARSCODE_TEST_CODEX_QUOTA_HOME=" + home},
		CodexAuthStore: "file", CodexVersion: agentenv.CodexVersion, CodexProvider: agentenv.CodexProvider{ID: "openai"}}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	got, err := ReadRateLimits(ctx, launch, func([32]byte) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	want := RateLimitSnapshot{LimitID: "codex",
		Primary:   &RateLimitWindow{UsedPercent: new(100.0), RemainingPercent: new(0.0), WindowDurationMins: new(int64(300)), ResetsAt: new(int64(1800000000))},
		Secondary: &RateLimitWindow{UsedPercent: new(0.0), RemainingPercent: new(100.0)}}
	if !reflect.DeepEqual(got.RateLimits, &want) || !reflect.DeepEqual(got.RateLimitsByLimitID, map[string]RateLimitSnapshot{
		"codex": want, "review": {LimitID: "review", Primary: &RateLimitWindow{}},
	}) {
		t.Fatalf("merged default and classified limits: %+v, %+v", got.RateLimits, got.RateLimitsByLimitID)
	}
}

func TestContextRequiresAdvancedTotalAndValidWindow(t *testing.T) {
	var events []driver.Event
	p := turnProjection{total: tokenCounts{Total: 50}, emit: func(e driver.Event) { events = append(events, e) }}
	for _, n := range []struct{ total, last, window providerapi.TokenCount }{
		{50, 40, 100}, {60, 10, 100}, {60, 50, 100}, {65, 5, 0}, {70, 5, 0},
	} {
		if err := p.usage(&tokenUsage{Total: &tokenBreakdown{Total: &n.total}, Last: &tokenBreakdown{Total: &n.last}, ModelContextWindow: n.window}); err != nil {
			t.Fatal(err)
		}
	}
	want := []driver.Event{
		{Type: "usage", Usage: &providerapi.Usage{Reported: providerapi.UsageTotal, TotalTokens: 10}},
		{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{UsedTokens: 10, WindowTokens: 100}},
		{Type: "usage", Usage: &providerapi.Usage{Reported: providerapi.UsageTotal, TotalTokens: 5}},
		{Type: driver.EventContextUsage, ContextUsage: &driver.ContextUsage{Cleared: true}},
		{Type: "usage", Usage: &providerapi.Usage{Reported: providerapi.UsageTotal, TotalTokens: 5}},
	}
	if !reflect.DeepEqual(events, want) {
		raw, _ := json.Marshal(events)
		t.Fatalf("unexpected usage projection: %s", raw)
	}
}
