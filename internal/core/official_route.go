package core

import (
	"context"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type officialRoute func(context.Context, agentenv.Launch, string, string, string, promptlang.Language, ...*driver.RouteUsage) (string, error)

// routeOfficial makes a single private selection request outside the task
// tree. No execution binding, user history, host tools or callbacks are shared.
func (c *Core) routeOfficial(ctx context.Context, adapter driverAdapter, snapshot *providerconfig.Snapshot, workspace, prompt string, lang promptlang.Language, meter *driver.RouteUsage) (string, error) {
	binding, instance, err := resolveOfficial(c, snapshot, driver.Selection{Driver: adapter.id, Model: snapshot.Main})
	if err != nil {
		return "", publicFailure(errStarRoute, err)
	}
	if err := c.bindOfficialEffort(snapshot, &binding, nil, false); err != nil {
		return "", publicFailure(errStarRoute, err)
	}
	launch, cleanup, err := agentenv.PrepareRoute(ctx, instance, c.configDir, workspace, c.inspectionWorkspaces())
	if err != nil {
		return "", publicFailure(errStarRoute, err)
	}
	defer cleanup()
	if launch.OfficialScope != string(binding.scope) || ctx.Err() != nil {
		return "", errStarRoute
	}
	launch.EffortPermit = binding.effortPermit
	return adapter.route(ctx, launch, binding.modelID, binding.effort, prompt, lang, meter)
}
