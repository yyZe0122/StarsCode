package codex

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func readAccountRPC(ctx context.Context, launch agentenv.Launch, method string, params any) (raw json.RawMessage, err error) {
	launch.CodexDiscovery = true
	rpc, err := startAppServer(ctx, launch, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		cleanup, stop := proctree.TeardownContext(ctx, proctree.TeardownDeadline(ctx))
		defer stop()
		if problem := reclaimError(rpc.shutdown(cleanup)); problem != nil {
			raw, err = nil, errors.Join(err, providerapi.WithFailure(problem, providerapi.OfficialFailure(ID, "process_exit")))
		}
	}()
	return rpc.call(ctx, method, params, checkAccountChange, nil)
}

// ReadAccount has no model, thread, login, refresh or usage request.
func ReadAccount(ctx context.Context, launch agentenv.Launch) (account agentenv.Account, err error) {
	raw, err := readAccountRPC(ctx, launch, "account/read", map[string]bool{"refreshToken": false})
	if err != nil {
		if errors.Is(err, ErrAccountChanged) {
			account.State = "changed"
		}
		return account, err
	}
	var response providerconfig.Fields
	if response.UnmarshalJSON(raw) != nil {
		return agentenv.Account{State: "unknown"}, nil
	}
	value, present := response["account"]
	if present && value == nil {
		return agentenv.Account{State: "signed_out"}, nil
	}
	fields, _ := value.(providerconfig.Fields)
	return accountSummary(fields), nil
}

func accountSummary(fields providerconfig.Fields) agentenv.Account {
	kind, _ := fields["type"].(string)
	account := agentenv.Account{State: "ok", AuthType: kind, Plan: "unknown", Owner: accountOwner(fields)}
	switch kind {
	case "chatgpt":
		// Never project workspaceName, account identifiers or the raw email.
		email, _ := fields["email"].(string)
		account.MaskedEmail = agentenv.MaskEmail(email)
		plan, _ := fields["planType"].(string)
		switch plan {
		case "free", "go", "plus", "pro", "prolite", "promax", "team", "business", "enterprise", "edu", "k12", "plus_student", "enterprise_cbp", "business_cbp":
			account.Plan = plan
		}
	case "apiKey", "amazonBedrock", "gcp":
	default:
		return agentenv.Account{State: "unknown"}
	}
	return account
}
