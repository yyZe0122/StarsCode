package agentenv

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// CheckOfficialSetup inspects only a product's default native installation and
// local policy documents. Known workspaces are exclusions, never project inputs.
// Login, project admission and effective server policy still require a launch.
func CheckOfficialSetup(ctx context.Context, product, configDir string, workspaces []string) (LocalCLI, string, error) {
	instance, err := providerconfig.OfficialSetupInstance(product)
	if err != nil {
		return LocalCLI{}, "unchecked", err
	}
	local, err := CheckLocalCLI(ctx, instance, configDir, workspaces)
	if err != nil || local.SHA256 != "match" {
		return local, "unchecked", err
	}
	err = checkSetupPolicy(ctx, instance, configDir, workspaces)
	if ctx.Err() != nil {
		return LocalCLI{}, "unchecked", ctx.Err()
	}
	switch {
	case err == nil:
		return local, "compatible", nil
	case errors.Is(err, errProfileMissing):
		return local, "profile_missing", nil
	case errors.Is(err, errProviderConflict):
		return local, "provider_conflict", nil
	case errors.Is(err, errIntegrationsConflict):
		return local, "integrations_conflict", nil
	case errors.Is(err, errAntigravityMode):
		return local, "default_mode_required", nil
	default:
		return local, "policy_conflict", nil
	}
}

func checkSetupPolicy(ctx context.Context, instance providerconfig.OfficialInstance, configDir string, workspaces []string) error {
	dirs, err := inspectionDirectories(ctx, configDir, workspaces)
	if err != nil {
		return err
	}
	login, err := localProfile(instance)
	if err != nil {
		return err
	}
	policy, err := currentUserDirectories()
	if err != nil {
		return err
	}
	if err := policy.checkLocalLogin(&login, dirs.config, dirs.workspaces, dirs.system); err != nil {
		return err
	}
	if _, err := login.environment(); err != nil {
		return err
	}
	if login.product == providerconfig.CodexDriver {
		// The macOS managed-preference bridge starts a process. Leave that
		// check to startup and keep inspection limited to local files.
		launch := Launch{LocalAuth: true, CodexAuthStore: login.codexStore, CodexProvider: login.codexProvider,
			CodexFullAccess: instance.PermissionMode() == "full"}
		return readCodexPolicyFiles(ctx, codexPolicyFiles, launch.verifyCodexPolicy)
	}
	return nil
}
