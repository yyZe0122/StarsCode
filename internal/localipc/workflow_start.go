package localipc

import (
	"encoding/json"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	WorkflowsRun  = "workflows_run"
	WorkflowStart = "workflow_start"
)

type workflowsRunHost interface {
	WorkflowStart(WorkflowStartParams) (StartTurnResult, error)
}

// WorkflowStartParams selects an exact workflow revision for a new tree.
type WorkflowStartParams struct {
	PromptLanguage promptlang.Language `json:"prompt_language,omitempty"`
	Workspace      string              `json:"workspace"`
	Ref            workflow.Ref        `json:"workflow_ref"`
	Input          string              `json:"input"`
	MainModel      string              `json:"main_model,omitempty"`
	SeedAttachment *SeedAttachment     `json:"seed_attachment,omitempty"`
	// The server supplies the negotiated permissions. The host resolves
	// the seed's modality and the frozen workflow's output ports.
	MediaOutput         bool `json:"-"`
	VideoInput          bool `json:"-"`
	NoProfileCandidates bool `json:"-"`
}

func decodeWorkflowStartParams(o object) (WorkflowStartParams, error) {
	var p WorkflowStartParams
	var seed json.RawMessage
	if !takeWorkflowMainModel(o, &p.MainModel) || o.decode(map[string]any{
		"workspace": (*unicodeText)(&p.Workspace), "workflow_ref": &p.Ref, "input": (*unicodeText)(&p.Input),
	}, map[string]any{"seed_attachment": &seed, "prompt_language": &p.PromptLanguage}) != nil ||
		strings.TrimSpace(p.Workspace) == "" || strings.ContainsRune(p.Workspace, 0) {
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
	if code := workflowCode(CommandError(e.Code)); code != "command_failed" {
		return Error{Failure: e.Failure, RequestID: e.RequestID, Code: string(code)}
	}
	return SafeProfileUseError(e)
}
