package localipc

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type workflowsRunHost interface {
	WorkflowStart(WorkflowStartParams) (StartTurnResult, error)
}

func decodeWorkflowStartParams(o object) (WorkflowStartParams, error) {
	var p WorkflowStartParams
	var seed json.RawMessage
	if !takeWorkflowMainModel(o, &p.MainModel) || !takeWorkflowPermissions(o, &p.PermissionIntents, &p.ShareTaskReports, &p.ReviewSharing) ||
		o["accepted_permission_digest"] != nil && (o.take("accepted_permission_digest", &p.AcceptedPermissionDigest) != nil ||
			!driver.ValidProfileRevision(p.AcceptedPermissionDigest)) || o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "workflow_ref": &p.Ref, "input": (*unicodeText)(&p.Input),
	}, map[string]any{"seed_attachment": &seed, "prompt_language": &p.PromptLanguage, "strict_acceptance": &p.StrictAcceptance}) != nil ||
		strings.TrimSpace(p.Workspace) == "" || strings.ContainsRune(p.Workspace, 0) || len(p.Input) > MaxInputBytes {
		return WorkflowStartParams{}, errWorkflowParams
	}
	if seed != nil {
		var a SeedAttachment
		fields, err := parseObject(seed)
		if err != nil || fields.decode(map[string]any{"port_id": (*unicodeText)(&a.PortID), "media_id": &a.MediaID}, nil) != nil ||
			!driver.ValidProfileID(a.PortID) || !hexIDPattern.MatchString(a.MediaID) {
			return WorkflowStartParams{}, errMediaParams
		}
		p.SeedAttachment = &a
	}
	return p, nil
}

// Start receipts keep only stable codes, even when turn_rules is enabled.
func workflowStartError(err error) error {
	if err == nil {
		return nil
	}
	switch e := workflowError(err).(type) {
	case *workflow.ValidationError:
		return CommandError("workflow_invalid")
	case CommandError:
		if e != "command_failed" {
			return scopedError(e, err)
		}
	}
	return profileUseError(err)
}

// SafeWorkflowStartError strips peer diagnostics from workflow and admission errors.
func SafeWorkflowStartError(e Error) Error {
	if !slices.Contains(Methods[WorkflowStart].Errors, e.Code) {
		e.Code = CodeCommandFailed
	}
	return Error{Failure: e.Failure, RequestID: e.RequestID, Code: e.Code}
}
