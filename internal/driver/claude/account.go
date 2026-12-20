package claude

import (
	"context"
	"crypto/sha256"
	"io"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Accept only a structured status. Never fall back to parsing console text.
func ReadAccount(ctx context.Context, launch agentenv.Launch) (account agentenv.Account, err error) {
	if err := ctx.Err(); err != nil {
		return account, err
	}
	launch.Env = append(launch.Env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	p, _, err := startManaged(launchCommand(launch, "auth", "status", "--json"))
	if err != nil {
		return account, err
	}
	p.ShutdownOnCancel(ctx)
	defer func() {
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		if result := p.ShutdownContext(cleanup); result.Err != nil {
			account, err = agentenv.Account{}, result.Err
		}
	}()
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(p.Stdout, limit+1))
	if err != nil || len(raw) > limit {
		go func() { _, _ = io.Copy(io.Discard, p.Stdout) }()
		return agentenv.Account{State: "unknown"}, nil
	}
	_, exitErr := p.WaitContext(ctx)
	var fields providerconfig.Fields
	if fields.UnmarshalJSON(raw) != nil {
		return agentenv.Account{State: "unsupported"}, nil
	}
	if fields["loggedIn"] == false {
		return agentenv.Account{State: "signed_out"}, nil
	}
	if exitErr != nil || fields["loggedIn"] != true {
		return agentenv.Account{State: "unknown"}, nil
	}
	return accountSummary(fields), nil
}

// Account is scoped to this initialization. Never publish it as a turn event.
func (h *Handle) Account() agentenv.Account { return h.account }

func accountSummary(fields providerconfig.Fields) agentenv.Account {
	if len(fields) == 0 {
		return agentenv.Account{State: "unknown"}
	}
	if fields["loggedIn"] == false {
		return agentenv.Account{State: "signed_out"}
	}
	email, _ := fields["email"].(string)
	account := agentenv.Account{State: "ok", MaskedEmail: agentenv.MaskEmail(email), AuthType: "unknown", Plan: "unknown"}
	if account.MaskedEmail != "" {
		account.Owner = sha256.Sum256([]byte(strings.ToLower(email)))
	}
	method, _ := fields["authMethod"].(string)
	if method == "" {
		method, _ = fields["auth_type"].(string)
	}
	if method == "" {
		method, _ = fields["authType"].(string)
	}
	switch method {
	case "claude.ai", "api_key", "oauth_token", "bedrock", "vertex", "foundry", "console":
		account.AuthType = method
	case "apiKey":
		account.AuthType = "api_key"
	case "":
		switch fields["apiProvider"] {
		case "bedrock", "vertex", "foundry":
			account.AuthType = fields["apiProvider"].(string)
		default:
			switch fields["tokenSource"] {
			case "claude.ai", "claude.ai-login":
				account.AuthType = "claude.ai"
			case "CLAUDE_CODE_OAUTH_TOKEN", "oauth_token":
				account.AuthType = "oauth_token"
			default:
				switch fields["apiKeySource"] {
				case "ANTHROPIC_API_KEY", "apiKeyHelper":
					account.AuthType = "api_key"
				}
			}
		}
	}
	plan, _ := fields["subscriptionType"].(string)
	plan = strings.ToLower(plan)
	switch plan {
	case "free", "pro", "max", "team", "enterprise":
		account.Plan = plan
	}
	if fields["loggedIn"] != true && account.MaskedEmail == "" && account.AuthType == "unknown" && account.Plan == "unknown" {
		account.State = "unknown"
	}
	return account
}
