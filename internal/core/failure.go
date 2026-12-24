package core

import (
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// The scheduler decides the terminal state. An error joined to cancellation
// cannot change that decision or publish a failure for a cancelled call.
func terminalFailure(state string, adapter driverAdapter, err error) *providerapi.Failure {
	if state != failed {
		return nil
	}
	if f := knownFailure(err); f != nil {
		return f
	}
	if errors.Is(err, workflow.ErrInvalid) || errors.Is(err, driver.OutputTruncated) {
		return providerapi.NewFailure("response_invalid")
	}
	issue, _ := errors.AsType[driver.RuntimeIssue](err)
	if issue.Reason == "workflow_supervision" {
		f := providerapi.NewFailure("turn_unknown")
		f.RuntimeReason = issue.Reason
		return f
	}
	if adapter.kind == officialDriver {
		f := providerapi.OfficialFailure(adapter.id, "driver_unknown")
		f.RuntimeReason = issue.Reason
		if f.Valid() {
			return f
		}
	}
	return providerapi.NewFailure("turn_unknown")
}

// Both publication and replay have the committed driver of this invocation.
// A workflow page is produced by Core for the supervisor only.
func (s *treeState) validTurnFailure(task string, f *providerapi.Failure) bool {
	if !f.Valid() || f.Check != "" {
		return false
	}
	if f.RuntimeReason == "workflow_supervision" {
		return s.workflow != nil && task == s.view.TreeID
	}
	return f.RuntimeReason == "" || f.Source == s.calls[task].selection.Driver
}

func knownFailure(err error) *providerapi.Failure {
	if f := providerapi.FailureOf(err); f != nil {
		return f
	}
	switch {
	case errors.Is(err, agentenv.ErrRuntimeDirectory):
		return providerapi.NewFailure("runtime_directory_error")
	case officialPermissionUnavailable(err), errors.Is(err, driver.PermissionUnsupported), errors.Is(err, driver.PermissionEscalation):
		return providerapi.NewFailure("admission_denied")
	case errors.Is(err, providerconfig.ConfigError), errors.Is(err, providerconfig.ErrInvalid), errors.Is(err, localipc.CommandError("config_error")):
		return providerapi.NewFailure("config_invalid")
	}
	return nil
}

func publicFailure(code localipc.CommandError, err error) error {
	if f := knownFailure(err); f != nil {
		return providerapi.WithFailure(code, f)
	}
	return code
}
