package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// Account observations are connection-only. Never pass them to diagnostics,
// a tree, the model catalog or a replayable receipt.
func (c *Core) OfficialAccountRead(ctx context.Context, p localipc.OfficialAccountReadParams) (result localipc.OfficialAccountReadResult, err error) {
	if p.ExpectedRevision == "" || p.ProviderID == "" {
		return result, localipc.CommandError("protocol_error")
	}
	i, err := c.beginInspection(ctx, p.ProviderID, p.TimeoutMS)
	if err != nil {
		return result, err
	}
	defer i.end()
	target, revision, err := i.readTarget(p.ExpectedRevision, providerconfig.Inputs.OfficialInspectionTarget)
	if err != nil {
		return result, i.updateFailure(err)
	}
	if target.Official == nil {
		return result, localipc.CommandError("unsupported")
	}
	instance := *target.Official
	r := localipc.OfficialAccountReport{InspectionSource: localipc.InspectionSource{ProviderID: p.ProviderID, SavedRevision: revision},
		Product: instance.Driver(), State: "unsupported", AuthType: "unknown", Plan: "unknown"}
	if instance.ACPProfile() == providerconfig.KimiCodeACPProfile {
		r.Product = instance.ACPProfile()
	}
	if r.Product == codex.ID || r.Product == claude.ID {
		account, probeErr := i.readAccount(instance)
		switch {
		case probeErr != nil:
			r.State = "unknown"
			r.Failure = knownFailure(probeErr)
			if r.Failure == nil {
				r.Failure = providerapi.OfficialFailure(r.Product, "protocol_invalid")
			}
		case account.State == "ok":
			r.State, r.AuthType, r.Plan, r.MaskedEmail = account.State, account.AuthType, account.Plan, account.MaskedEmail
		case account.State == "signed_out":
			r.State, r.Failure = account.State, providerapi.OfficialFailure(r.Product, "not_authenticated")
		default:
			r.State = account.State
		}
	}
	if _, _, err := i.readTarget(revision, providerconfig.Inputs.OfficialInspectionTarget); err != nil {
		return result, i.updateFailure(err)
	}
	r.CheckedAt = providerCheckedAt()
	if !r.Valid() {
		return result, localipc.CommandError("response_invalid")
	}
	return localipc.OfficialAccountReadResult{OfficialAccountRead: r}, nil
}

func (i *inspection) readAccount(instance providerconfig.OfficialInstance) (agentenv.Account, error) {
	launch, cleanup, err := agentenv.PrepareAccount(i.ctx, instance, i.core.configDir, i.core.inspectionWorkspaces())
	if err != nil {
		return agentenv.Account{}, err
	}
	defer cleanup()
	if instance.Driver() == codex.ID {
		return codex.ReadAccount(i.ctx, launch)
	}
	return claude.ReadAccount(i.ctx, launch)
}
