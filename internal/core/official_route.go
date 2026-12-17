package core

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/driver/claude"
	"github.com/yyZe0122/starscode/v2/internal/driver/codex"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// routeOfficial makes a single private selection request outside the task
// tree. No execution binding, user history, host tools or callbacks are shared.
func (c *Core) routeOfficial(ctx context.Context, snapshot *providerconfig.Snapshot, workspace, prompt string, lang promptlang.Language, meter *driver.RouteUsage) (string, error) {
	if ctx.Err() != nil || c.ephemeral || !c.log.Persistent() {
		return "", errStarRoute
	}
	id, err := snapshot.ModelDriver(snapshot.Main)
	if err != nil {
		return "", publicFailure(errStarRoute, err)
	}
	route := codex.Route
	switch id {
	case codex.ID:
	case claude.ID:
		route = claude.Route
	case providerconfig.ACPDriver:
		return "", errors.New("ACP lacks verified tool-free, non-persistent model selection")
	case providerconfig.AntigravityDriver:
		return "", errors.New("Antigravity CLI lacks verified tool-free, non-persistent model selection")
	default:
		return "", errStarRoute
	}
	binding, instance, err := resolveOfficial(c, snapshot, driver.Selection{Driver: id, Model: snapshot.Main})
	if err != nil {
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
	return route(ctx, launch, binding.modelID, binding.effort, prompt, lang, meter)
}
