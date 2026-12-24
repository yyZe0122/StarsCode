package localipc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	maxConnectionIDs = 4096
)

const errInvalidWorkspace = CommandError("invalid_workspace")

var tokenPattern = regexp.MustCompile("^[a-z][a-z0-9_.-]*$")

func (e Error) Error() string {
	if e.Diagnostic != nil && e.Code == "workflow_invalid" && validWorkflowDiagnostic(e.Diagnostic) {
		return "localipc: " + e.Diagnostic.Error()
	}
	if e.Detail != "" {
		return "localipc: " + e.Code + ": " + e.Detail
	}
	return "localipc: " + e.Code
}

func (p StartTurnParams) hasSelection() bool {
	return p.Driver != nil || p.Provider != nil || p.Model != nil || p.Mode != nil || p.PermissionTier != nil || p.Effort != nil || p.Role != nil || p.ProfileRef != nil ||
		p.SystemPrompt != nil || p.SubagentModel != nil || p.SkipHistoryMedia != nil
}

func (turn gatedTurnFields) hasSelection() bool {
	o := turn.fields
	return o["driver"] != nil || o["provider"] != nil || o["model"] != nil || o["mode"] != nil || o["permission_tier"] != nil || o["effort"] != nil || o["role"] != nil || o["profile_ref"] != nil ||
		o["system_prompt"] != nil || o["subagent_model"] != nil || o["skip_history_media"] != nil
}

func checkTurnOverrides(prompt, model *string) error {
	if prompt != nil && (!utf8.ValidString(*prompt) || len(*prompt) > MaxSystemPromptBytes) {
		return driver.RulesError
	}
	if model != nil && !workflow.ValidModel(*model) {
		return driver.InvalidSelection
	}
	return nil
}

func (o object) takeTurnOverrides(prompt, model **string, skip **bool) error {
	for key, dst := range map[string]any{"system_prompt": prompt, "subagent_model": model, "skip_history_media": skip} {
		if raw := o[key]; raw != nil {
			if !pairedSurrogates(raw) {
				return errFrameUTF8
			}
			if err := o.take(key, dst); err != nil {
				return err
			}
		}
	}
	return checkTurnOverrides(*prompt, *model)
}

func (p StartTurnParams) ValidatePermissionTier() error {
	if p.PermissionTier != nil {
		tier := driver.PermissionTier(*p.PermissionTier)
		if !tier.Valid() || p.Mode != nil && tier.Mode() != driver.Mode(*p.Mode) {
			return driver.InvalidSelection
		}
	}
	return nil
}

func parseTurnFields(raw json.RawMessage) (object, error) {
	o, err := parseObject(raw)
	if err != nil {
		// Recover only the option names for gating, even after a duplicate
		// key. Keep the strict error so the request can never execute.
		_ = json.Unmarshal(raw, &o)
	}
	return o, err
}

func (p StartTurnParams) ValidateTimeout() error {
	if p.TimeoutMS != nil && (*p.TimeoutMS < 1 || *p.TimeoutMS > 86400000) {
		return errors.New("localipc: timeout_ms must be an integer in 1..86400000")
	}
	return nil
}

// Host executes Core commands. Calls may run concurrently across requests.
// The host owns their lifetime, including when clients disconnect.
type Host interface {
	Status(RunParams) (StatusResult, error)
	StartTurn(StartTurnParams) (StartTurnResult, error)
	CancelRun(RunParams) error
	AnswerApproval(ApprovalParams) error
	AnswerQuestion(QuestionParams) error
}

type latestRootHost interface {
	LatestRootID(context.Context, LatestRootParams) (LatestRootResult, error)
}

// CommandError lets the host expose a stable wire code instead of generic
// command_failed. It must consist of lowercase letters, digits, _, . or - and
// start with a letter.
type CommandError string

func (e CommandError) Error() string { return string(e) }

// DetailedError explicitly supplies a diagnostic safe to send to a peer.
type DetailedError interface {
	error
	CommandDetail() string
}

type requestParamsMode uint8

const (
	strictParams requestParamsMode = iota
	// Send validates the wire shape but leaves command errors such as
	// invalid_handoff to the server so they retain their request ID.
	sendParams
	deferGatedParams
	deferAllParams // Dedicated logs connections gate every method, including ping.
)

func decodeRequest(o object, mode requestParamsMode, frameBytes int) (Frame, error) {
	var req Request
	var raw json.RawMessage
	if err := o.take("method", &req.Method); err != nil {
		return nil, err
	}
	payloadBytes := frameBytes - frameHeaderSize
	if payloadBytes > MaxPayloadBytes && req.Method != methodStartTurn &&
		(req.Method != WorkflowStart || payloadBytes > MaxTurnPayloadBytes) &&
		(req.Method != PrepareHandoff || payloadBytes > MaxHandoffPreviewPayloadBytes) {
		return nil, ErrFrameSize
	}
	logs := logsMethod(req.Method)
	if logs && frameBytes > LogsFrameBytes {
		return nil, ErrFrameSize
	}
	envelope := map[string]any{"instance_id": &req.InstanceID, "request_id": &req.RequestID}
	deferParams := mode == deferAllParams || mode == deferGatedParams &&
		(sharedContextMethod(req.Method) || steeringMethod(req.Method) || req.Method == RootView || req.Method == GetCommandReceipt || req.Method == ListRoots || req.Method == RootHistory || rootTurnsMethod(req.Method) || taskHistoryMethod(req.Method) || req.Method == CancelTask ||
			sessionManageMethod(req.Method) || checkpointMethod(req.Method) || rootWorktreeMethod(req.Method) || workspaceIndexMethod(req.Method) || executionIndexMethod(req.Method) || workspaceGitMethod(req.Method) || configMethod(req.Method) ||
			profileMethod(req.Method) || req.Method == ProfilePreflight || workflowMethod(req.Method) ||
			req.Method == WorkflowStart || workflowViewMethod(req.Method) || workflowControlMethod(req.Method) ||
			mediaMethod(req.Method) || inspectionMethod(req.Method) || logs)
	if deferParams {
		// The server checks the instance and connection gates before the parameters.
		raw = o["params"]
		delete(o, "params")
	} else {
		envelope["params"] = &raw
	}
	if err := o.decode(envelope, nil); err != nil {
		return nil, err
	}
	if err := checkInstanceID(req.InstanceID); err != nil {
		return nil, err
	}
	if !validRequestID(req.RequestID) {
		return nil, errors.New("localipc: invalid request_id")
	}
	if interactionMethod(req.Method) && payloadBytes+maxRequestID-len(req.RequestID) > MaxPayloadBytes {
		return nil, ErrFrameSize
	}
	if req.Method == WorkflowStart && payloadBytes > MaxPayloadBytes {
		fields, err := parseObject(raw)
		if err != nil || payloadBytes-encodedTextBytes(fields["input"]) > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
	}
	if (req.Method == ProfilePreflight || workflowViewMethod(req.Method) || executionIndexMethod(req.Method)) && frameBytes > MaxPayloadBytes {
		return nil, ErrFrameSize
	}
	if chunkedUpload(req.Method) && frameBytes > MaxPayloadBytes ||
		(req.Method == ListWorkflowSessions || checkpointMethod(req.Method) || workspaceGitMethod(req.Method) || rootWorktreeMethod(req.Method) || rootTurnsMethod(req.Method)) && frameBytes+maxRequestID-len(req.RequestID) > MaxPayloadBytes {
		if !deferParams {
			return nil, ErrFrameSize
		}
		// Preserve instance and capability precedence for a valid envelope.
		req.Params = ErrFrameSize
		return req, nil
	}
	if deferParams || mode == deferGatedParams && req.Method == LatestRoot {
		req.Params = raw
		return req, nil
	}
	if mediaMethod(req.Method) {
		var err error
		req.Params, err = decodeMediaParams(req.Method, raw)
		return req, err
	}
	if workflowViewMethod(req.Method) {
		var err error
		req.Params, err = decodeWorkflowViewParams(req.Method, raw)
		return req, err
	}
	if workflowControlMethod(req.Method) {
		var err error
		req.Params, err = decodeWorkflowControlParams(req.Method, raw)
		return req, err
	}
	if workflowMethod(req.Method) {
		var err error
		req.Params, err = decodeWorkflowParams(req.Method, raw)
		return req, err
	}
	if profileMethod(req.Method) {
		var err error
		req.Params, err = decodeProfileParams(req.Method, raw)
		if err != nil {
			return nil, err
		}
		return req, nil
	}
	if req.Method == ProfilePreflight {
		p, err := decodeProfilePreflightParams(raw)
		if err != nil {
			return nil, err
		}
		req.Params = p
		return req, nil
	}
	if req.Method == CancelTask {
		params, err := decodeCancelTaskParams(raw)
		if err != nil {
			return nil, err
		}
		req.Params = params
		return req, nil
	}
	if sessionManageMethod(req.Method) {
		params, err := decodeSessionManageParams(req.Method, raw)
		if err != nil {
			return nil, err
		}
		req.Params = params
		return req, nil
	}
	if logs {
		params, err := decodeLogsParams(req.Method, raw)
		if err != nil {
			return nil, err
		}
		req.Params = params
		return req, nil
	}
	if inspectionMethod(req.Method) {
		params, err := decodeInspectionParams(req.Method, raw)
		if err != nil {
			return nil, err
		}
		req.Params = params
		return req, nil
	}
	if configMethod(req.Method) {
		var err error
		req.Params, err = decodeConfigParams(req.Method, raw)
		return req, err
	}
	var params object
	var err error
	if req.Method == methodStartTurn {
		params, err = parseTurnFields(raw)
		media := hasAttachments(params)
		// Only the escaped input (and a confirmed handoff body) gets extra
		// space. All keys, quotes, attachments and overrides share the envelope.
		if params["handoff"] == nil && (payloadBytes > MaxTurnPayloadBytes ||
			payloadBytes-encodedTextBytes(params["input"]) > MaxPayloadBytes) {
			return nil, ErrFrameSize
		}
		if params["profile_ref"] != nil || media || params["effort"] != nil || params["handoff"] != nil {
			if media && (err != nil || !pairedSurrogates(raw)) {
				err = errMediaParams
			} else if params["profile_ref"] != nil && !pairedSurrogates(raw) {
				err = errProfileParams
			}
			if mode == deferGatedParams {
				req.Params = gatedTurnFields{params, err, payloadBytes}
				return req, nil
			}
		}
		if err != nil {
			return nil, err
		}
		turn, err := decodeStartTurn(params, payloadBytes)
		if err != nil {
			return nil, err
		}
		if mode == strictParams && turn.Handoff != nil && payloadBytes > MaxPayloadBytes {
			if code := turn.handoffError(); code != "" {
				return nil, CommandError(code)
			}
		}
		req.Params = turn
		return req, nil
	}
	params, err = parseObject(raw)
	if err != nil {
		return nil, err
	}
	if req.Method == PrepareHandoff && payloadBytes-encodedTextBytes(params["body"]) > MaxPayloadBytes {
		return nil, ErrFrameSize
	}
	if mode == deferGatedParams && (interactionMethod(req.Method) || handoffQuery(req.Method) || req.Method == ToolCallCapabilities) {
		req.Params = params
		return req, nil
	}
	req.Params, err = decodeParams(req.Method, params, raw)
	if err != nil {
		return nil, err
	}
	if mode == strictParams && req.Method == PrepareHandoff && payloadBytes > MaxPayloadBytes {
		if !validHandoffBody(*req.Params.(PrepareHandoffParams).Body) {
			return nil, CommandError(driver.InvalidHandoff)
		}
	}
	return req, nil
}

func decodeParams(method string, o object, raw json.RawMessage) (any, error) {
	switch method {
	case methodPing:
		return Empty{}, o.decode(nil, nil)
	case GetCommandReceipt:
		return decodeReceiptParams(o)
	case HandoffCapabilities:
		var p HandoffCapabilitiesParams
		if err := o.decode(map[string]any{"version": &p.Version}, nil); err != nil {
			return nil, err
		}
		return p, checkContinuityVersion(p.Version)
	case ToolCallCapabilities:
		var p ToolCallCapabilitiesParams
		if err := o.decode(map[string]any{"version": &p.Version}, nil); err != nil {
			return nil, err
		}
		return p, checkToolCallVersion(p.Version)
	case LatestRoot:
		return decodeLatestRootParams(o)
	case RootView:
		return decodeRootViewParams(o)
	case ListRoots:
		return decodeListRootsParams(o)
	case ListWorkspaces:
		return decodeListWorkspacesParams(o)
	case ListSessions:
		return decodeListSessionsParams(o)
	case ModelUsage:
		return decodeModelUsageParams(o)
	case ProfileUsage:
		return decodeProfileUsageParams(o)
	case ListWorkflowRuns:
		return decodeListWorkflowRunsParams(o)
	case ListWorkflowSessions:
		return decodeListWorkflowSessionsParams(o)
	case TurnDiff, RewindPreview, RewindApply, WorkflowGatePreview, WorkflowGateAnswer:
		if !pairedSurrogates(raw) {
			return nil, errCheckpoint
		}
		return decodeCheckpointParams(method, o)
	case RootWorktreeBranches, RootWorktreeCreate, RootWorktreeDiff, RootWorktreeClean:
		return decodeRootWorktreeParams(method, o)
	case WorkspaceDiff:
		return decodeWorkspaceDiffParams(o)
	case WorkspaceGitSummary:
		return decodeWorkspaceGitSummaryParams(o)
	case SteerTurn, WithdrawSteer, GetTurnSteers:
		return decodeSteeringParams(method, o)
	case RootHistory:
		return decodeRootHistoryParams(o)
	case RootTurns:
		return decodeRootTurnsParams(o)
	case TurnUsage:
		return decodeTurnUsageParams(o)
	case RootTurnItems:
		return decodeRootTurnItemsParams(o)
	case ReadSharedContext:
		return decodeReadSharedContext(o)
	case ReadTaskNotebook:
		return decodeReadTaskNotebook(o)
	case UpdateSharedContext:
		return decodeUpdateSharedContext(o)
	case TaskHistory:
		return decodeTaskHistoryParams(o)
	case HistoryInputRead:
		return decodeHistoryInputReadParams(o)
	case methodStatus, methodCancelRun, GetTurnHandoff:
		var p RunParams
		err := o.decode(map[string]any{"tree_id": &p.TreeID, "run_id": &p.RunID}, nil)
		if err != nil {
			return nil, err
		}
		if method == GetTurnHandoff && !hexIDPattern.MatchString(p.RunID) {
			return nil, errors.New("localipc: invalid run_id")
		}
		return p, checkTreeID(p.TreeID)
	case TurnRules, GetInteraction:
		return o, nil
	case PrepareHandoff:
		return decodePrepareHandoff(o)
	case WorkflowStart:
		return decodeWorkflowStartParams(o)
	case methodApproval:
		var p ApprovalParams
		err := o.decode(map[string]any{
			"tree_id": &p.TreeID, "task_id": &p.TaskID, "approval_id": &p.ApprovalID, "decision": &p.Decision,
		}, nil)
		if err != nil {
			return nil, err
		}
		return p, checkTreeID(p.TreeID)
	case methodQuestion:
		return decodeQuestionParams(o)
	case methodSubscribe:
		var p SubscribeParams
		err := o.decode(map[string]any{"tree_id": &p.TreeID, "after_seq": (*wireSequence)(&p.AfterSeq)}, nil)
		if err != nil {
			return nil, err
		}
		return p, checkTreeID(p.TreeID)
	case methodUnsubscribe:
		var p UnsubscribeParams
		if err := o.decode(map[string]any{"subscription_id": &p.SubscriptionID}, nil); err != nil {
			return nil, err
		}
		if !validRequestID(p.SubscriptionID) {
			return nil, errors.New("localipc: invalid subscription_id")
		}
		return p, nil
	default:
		return raw, nil
	}
}

func decodeStartTurn(o object, payloadBytes int) (StartTurnParams, error) {
	var p StartTurnParams
	if err := o.takeTurnOverrides(&p.SystemPrompt, &p.SubagentModel, &p.SkipHistoryMedia); err != nil {
		return p, err
	}
	if raw := o["attachments"]; raw != nil {
		if o["handoff"] != nil {
			return p, errMediaParams
		}
		items, err := decodeAttachments(raw)
		if err != nil || p.SetAttachments(items) != nil {
			return p, errMediaParams
		}
		delete(o, "attachments")
	}
	if raw := o["handoff"]; raw != nil {
		if !validHandoffTargetText(o) {
			return p, errFrameUTF8
		}
		p.Handoff = new(HandoffConfirmation)
		if err := p.Handoff.decode(raw, payloadBytes-encodedTextBytes(o["input"])); err != nil {
			return p, err
		}
		delete(o, "handoff")
	}
	err := o.decode(map[string]any{"workspace": &p.Workspace, "input": (*unicodeText)(&p.Input)},
		map[string]any{
			"session_id": &p.SessionID, "driver": &p.Driver, "provider": &p.Provider,
			"model": &p.Model, "mode": &p.Mode, "permission_tier": &p.PermissionTier, "effort": &p.Effort, "role": &p.Role, "timeout_ms": &p.TimeoutMS,
			"profile_ref": &p.ProfileRef, "prompt_language": &p.PromptLanguage,
		})
	if err != nil {
		return p, err
	}
	if len(p.Input) > MaxInputBytes {
		return p, CommandError("invalid_input")
	}
	if p.Effort != nil && !pairedSurrogates(o["effort"]) || p.Role != nil && !pairedSurrogates(o["role"]) {
		return p, errFrameUTF8
	}
	if !validTurnEffort(p.Driver, p.Effort) {
		return p, CommandError(driver.InvalidSelection)
	}
	if err := p.ValidatePermissionTier(); err != nil {
		return p, err
	}
	return p, p.ValidateTimeout()
}

func decodeLatestRootParams(o object) (LatestRootParams, error) {
	var p LatestRootParams
	if err := o.decode(map[string]any{"workspace": (*unicodeText)(&p.Workspace)}, nil); err != nil {
		return p, err
	}
	if p.Workspace == "" {
		return p, errInvalidWorkspace
	}
	return p, nil
}

func decodeTurnRulesParams(o object) (TurnRulesParams, error) {
	var p TurnRulesParams
	if err := o.decode(map[string]any{
		"tree_id": &p.TreeID, "run_id": &p.RunID, "after_seq": (*wireSequence)(&p.AfterSeq),
	}, nil); err != nil {
		return TurnRulesParams{}, err
	}
	return p, checkTurnRulesParams(p)
}

func checkTurnRulesParams(p TurnRulesParams) error {
	if !hexIDPattern.MatchString(p.RunID) {
		return errors.New("localipc: invalid run_id")
	}
	if p.AfterSeq < 0 {
		return errors.New("localipc: expected unsigned decimal sequence")
	}
	return checkTreeID(p.TreeID)
}

func checkTreeID(id string) error {
	if !hexIDPattern.MatchString(id) {
		return errors.New("localipc: invalid tree_id")
	}
	return nil
}

func decodeResult(o object, frameBytes int) (Frame, error) {
	payloadBytes := frameBytes - frameHeaderSize
	if payloadBytes > MaxHandoffPreviewPayloadBytes {
		return nil, ErrFrameSize
	}
	var result Result
	var raw json.RawMessage
	if err := o.decode(map[string]any{"request_id": &result.RequestID, "value": &raw}, nil); err != nil {
		return nil, err
	}
	if !validRequestID(result.RequestID) {
		return nil, errors.New("localipc: invalid request_id")
	}
	if raw[0] == '[' {
		if payloadBytes > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		var rules TurnRulesResult
		if err := json.Unmarshal(raw, &rules); err != nil {
			return nil, err
		}
		if len(rules) > 1 {
			return nil, errors.New("localipc: expected at most one turn rules record")
		}
		result.Value = rules
		return result, nil
	}
	value, err := parseObject(raw)
	if err != nil {
		return nil, err
	}
	if payloadBytes > MaxPayloadBytes && (value["source"] == nil || payloadBytes-encodedTextBytes(value["body"]) > MaxPayloadBytes) {
		return nil, ErrFrameSize
	}

	switch {
	case value["version"] != nil:
		// Both v1 probes have the same result shape. Client.Read resolves
		// the result type using the outstanding request on this connection.
		var v HandoffCapabilitiesResult
		if err := value.decode(map[string]any{"version": &v.Version}, nil); err != nil {
			return nil, err
		}
		result.Value, err = v, checkContinuityVersion(v.Version)
	case value["shared_context"] != nil:
		var v ReadSharedContextResult
		err = value.decode(map[string]any{"shared_context": &v.SharedContext}, nil)
		result.Value = v
	case value["task_notebook"] != nil:
		var v ReadTaskNotebookResult
		err = value.decode(map[string]any{"task_notebook": &v.TaskNotebook}, nil)
		result.Value = v
	case value["source"] != nil:
		result.Value, err = decodePreparedHandoff(value)
	case value["queued_seq"] != nil:
		var v SteerTurnResult
		if value.decode(map[string]any{"steer_id": &v.SteerID, "queued_seq": (*wireSequence)(&v.QueuedSeq)}, nil) != nil || v.SteerID != result.RequestID || frameBytes > maxReceiptBytes {
			return nil, errSteering
		}
		result.Value, err = v, v.validate()
	case value["binding_seq"] != nil && value["items"] != nil:
		var v TurnSteersResult
		if value.decode(map[string]any{"run_id": &v.RunID, "start_seq": (*wireSequence)(&v.StartSeq), "binding_seq": (*wireSequence)(&v.BindingSeq),
			"head_seq": (*wireSequence)(&v.HeadSeq), "mode": &v.Mode, "items": &v.Items}, nil) != nil {
			return nil, errSteering
		}
		result.Value, err = v, v.validate()
	case len(value) == 0:
		result.Value = Empty{}
	case value["model_usage"] != nil || value["usage"] != nil || value["runs"] != nil || value["workflow_sessions"] != nil:
		if frameBytes > MaxPayloadBytes || value["workflow_sessions"] != nil && frameBytes+maxRequestID-len(result.RequestID) > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		result.Value, err = decodeExecutionIndexResult(value)
	case value["media_id"] != nil:
		result.Value, err = decodeMediaResult(value, frameBytes)
	case value["upload_id"] != nil || len(value) == 1 && value["next_offset"] != nil:
		result.Value, err = decodeUploadProgress(value, frameBytes)
	case value["logs_page"] != nil || value["logs_subscription"] != nil:
		if frameBytes > LogsFrameBytes {
			return nil, ErrFrameSize
		}
		result.Value, err = decodeLogsResult(value, result.RequestID)
	case value["model_rule"] != nil || value[ModelRulePreview] != nil || value["model_rule_saved"] != nil:
		result.Value, err = decodeModelRuleResult(value, frameBytes)
	case value["catalog"] != nil || value["config"] != nil || value["config_write"] != nil:
		result.Value, err = decodeConfigResult(value, frameBytes)
	case value["profiles"] != nil || value["profile"] != nil || value["profile_write"] != nil:
		result.Value, err = decodeProfileResult(value, frameBytes)
	case value["workflows"] != nil || value["workflow"] != nil || value["workflow_write"] != nil || value["workflow_ref"] != nil:
		result.Value, err = decodeWorkflowResult(value, frameBytes)
	case value[WorkflowView] != nil || value["workflow_subscription"] != nil:
		if frameBytes > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		result.Value, err = decodeWorkflowViewResult(value, result.RequestID)
	case value["ref"] != nil:
		result.Value, err = decodeProfilePreflightResult(value, frameBytes)
	case value[ProviderProbe] != nil:
		result.Value, err = decodeInspectionResult(value, ProviderProbe)
	case value[ProviderModelsDiscover] != nil:
		result.Value, err = decodeInspectionResult(value, ProviderModelsDiscover)
	case value[PresetModelsDiscover] != nil:
		result.Value, err = decodeInspectionResult(value, PresetModelsDiscover)
	case value[ModelMetadataRefresh] != nil:
		result.Value, err = decodeInspectionResult(value, ModelMetadataRefresh)
	case value[OfficialCLICheck] != nil:
		result.Value, err = decodeInspectionResult(value, OfficialCLICheck)
	case value[OfficialQuotaRead] != nil:
		result.Value, err = decodeInspectionResult(value, OfficialQuotaRead)
	case value[OfficialAccountRead] != nil:
		result.Value, err = decodeInspectionResult(value, OfficialAccountRead)
	case value[OfficialCLIUpdatePreview] != nil:
		result.Value, err = decodeInspectionResult(value, OfficialCLIUpdatePreview)
	case value[OfficialCLIUpdateApply] != nil:
		result.Value, err = decodeInspectionResult(value, OfficialCLIUpdateApply)
	case value[OfficialSetupCheck] != nil:
		result.Value, err = decodeInspectionResult(value, OfficialSetupCheck)
	case value[OfficialModelsDiscover] != nil:
		result.Value, err = decodeInspectionResult(value, OfficialModelsDiscover)
	case value[ACPInspect] != nil:
		result.Value, err = decodeInspectionResult(value, ACPInspect)
	case value["command_receipt"] != nil:
		var v GetCommandReceiptResult
		if err = value.decode(map[string]any{"command_receipt": &v.CommandReceipt}, nil); err == nil {
			err = v.CommandReceipt.validate()
		}
		result.Value = v
	case value["roots"] != nil:
		result.Value, err = decodeListRootsResult(value)
	case value["checkpoint"] != nil:
		var v CheckpointResult
		err = value.decode(map[string]any{"checkpoint": &v.Checkpoint}, nil)
		if frameBytes > MaxPayloadBytes || (v.Checkpoint.Method == RewindApply || v.Checkpoint.Method == WorkflowGateAnswer) && frameBytes > maxReceiptBytes {
			return nil, ErrFrameSize
		}
		result.Value = v
	case value[RootWorktreeBranches] != nil || value[RootWorktreeCreate] != nil || value[RootWorktreeDiff] != nil || value[RootWorktreeClean] != nil:
		result.Value, err = decodeRootWorktreeResult(value, frameBytes+maxRequestID-len(result.RequestID))
	case value[WorkspaceGitSummary] != nil:
		if frameBytes+maxRequestID-len(result.RequestID) > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		var summary WorkspaceGitSummaryResult
		err = value.decode(map[string]any{WorkspaceGitSummary: &summary.WorkspaceGitSummary}, nil)
		result.Value = summary
	case value[WorkspaceDiff] != nil:
		if frameBytes+maxRequestID-len(result.RequestID) > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		var diff WorkspaceDiffResult
		err = value.decode(map[string]any{WorkspaceDiff: &diff.WorkspaceDiff}, nil)
		result.Value = diff
	case value["workspaces"] != nil || value["sessions"] != nil:
		if frameBytes > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		result.Value, err = decodeWorkspaceIndexResult(value)
	case value[RootView] != nil:
		var root RootViewResult
		err = value.decode(map[string]any{RootView: &root.RootView}, nil)
		result.Value = root
	case value[TurnUsage] != nil:
		if frameBytes+maxRequestID-len(result.RequestID) > RootHistoryFrameBytes {
			return nil, ErrFrameSize
		}
		var usage TurnUsageResult
		err = value.decode(map[string]any{TurnUsage: &usage.TurnUsage}, nil)
		result.Value = usage
	case value[RootTurns] != nil || value[RootTurnItems] != nil:
		if frameBytes+maxRequestID-len(result.RequestID) > RootHistoryFrameBytes {
			return nil, ErrFrameSize
		}
		if value[RootTurns] != nil {
			var root RootTurnsResult
			err = value.decode(map[string]any{RootTurns: &root.RootTurns}, nil)
			result.Value = root
		} else {
			var root RootTurnItemsResult
			err = value.decode(map[string]any{RootTurnItems: &root.RootTurnItems}, nil)
			result.Value = root
		}
	case value[RootHistory] != nil:
		if frameBytes+maxRequestID-len(result.RequestID) > RootHistoryFrameBytes {
			return nil, ErrFrameSize
		}
		var root RootHistoryResult
		err = value.decode(map[string]any{RootHistory: &root.RootHistory}, nil)
		result.Value = root
	case value[TaskHistory] != nil:
		if frameBytes+maxRequestID-len(result.RequestID) > RootHistoryFrameBytes {
			return nil, ErrFrameSize
		}
		var task TaskHistoryResult
		err = value.decode(map[string]any{TaskHistory: &task.TaskHistory}, nil)
		result.Value = task
	case value["next_offset"] != nil:
		if frameBytes > RootHistoryFrameBytes {
			return nil, ErrFrameSize
		}
		result.Value, err = decodeHistoryInputReadResult(value)
	case value["interaction"] != nil:
		if payloadBytes+maxRequestID-len(result.RequestID) > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		var detail InteractionResult
		err = value.decode(map[string]any{"interaction": &detail.Interaction}, nil)
		if len(detail.Interaction.Media) != 0 && frameBytes > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		result.Value = detail
	case value["handoff"] != nil:
		var handoff TurnHandoffResult
		if string(value["handoff"]) == "null" {
			delete(value, "handoff")
			err = value.decode(nil, nil)
		} else {
			err = value.decode(map[string]any{"handoff": &handoff.Handoff}, nil)
		}
		result.Value = handoff
	case value["state"] != nil:
		var status StatusResult
		err = value.decode(map[string]any{"state": &status.State}, map[string]any{"head_seq": (*wireSequence)(&status.HeadSeq)})
		result.Value = status
	case value["root_id"] != nil:
		var latest LatestRootResult
		err = value.decode(map[string]any{"root_id": &latest.RootID}, map[string]any{"partial": &latest.Partial})
		if err == nil && (latest.RootID == "" && latest.Partial || latest.RootID != "" && !hexIDPattern.MatchString(latest.RootID)) {
			err = errors.New("localipc: invalid latest_root result")
		}
		result.Value = latest
	case value["tree_id"] != nil:
		var started StartTurnResult
		err = value.decode(map[string]any{"tree_id": &started.TreeID, "run_id": &started.RunID}, nil)
		if err == nil {
			err = checkTreeID(started.TreeID)
		}
		result.Value = started
	case value["mode"] != nil:
		var subscribed SubscribeResult
		err = value.decode(map[string]any{"mode": &subscribed.Mode, "head_seq": (*wireSequence)(&subscribed.HeadSeq)}, nil)
		if err == nil && subscribed.Mode != "replay" && subscribed.Mode != "snapshot" {
			err = errors.New("localipc: invalid subscribe mode")
		}
		result.Value = subscribed
	default:
		err = errors.New("localipc: unknown result value")
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (e Error) hasModelCheck() bool {
	return e.Failure != nil && e.Failure.Check != ""
}

func decodeError(o object, frameBytes int) (Frame, error) {
	var frame Error
	_, hasRequestID := o["request_id"]
	_, hasDetail := o["detail"]
	if !takeWorkflowDiagnostic(o, &frame.Diagnostic) {
		return nil, errWorkflowResult
	}
	if o["failure"] != nil && (o.take("failure", &frame.Failure) != nil || frame.Failure.RuntimeReason != "") {
		return nil, errors.New("invalid command failure")
	}
	err := o.decode(map[string]any{"code": &frame.Code}, map[string]any{
		"request_id": &frame.RequestID, "supported_major": &frame.SupportedMajor, "detail": &frame.Detail,
	})
	if err != nil {
		return nil, err
	}
	if frame.Failure != nil && (!hasRequestID || frame.Code == "cancelled" || frame.Code == "core_closing") ||
		frame.hasModelCheck() && (frame.Code == "deadline_exceeded" || frame.Code == "run_unresolved" || frame.Code == "instance_changed") {
		return nil, errors.New("invalid command failure")
	}
	if !tokenPattern.MatchString(frame.Code) || (hasRequestID && !validRequestID(frame.RequestID)) {
		return nil, errors.New("localipc: invalid error code or request_id")
	}
	if frame.Diagnostic != nil && frame.Code != "workflow_invalid" || frame.Code == "workflow_invalid" && hasDetail {
		return nil, errWorkflowResult
	}
	if frame.Code == "diagnostics_unavailable" || frame.Code == "diagnostics_connection_required" {
		if frameBytes > LogsFrameBytes {
			return nil, ErrFrameSize
		}
		if hasDetail {
			return nil, errors.New("localipc: unexpected diagnostic error detail")
		}
	}
	if hasDetail && (!hasRequestID || frame.Detail == "") {
		return nil, errors.New("localipc: nonempty detail is allowed only on command errors")
	}
	if frame.Code == "version_mismatch" {
		if hasRequestID || frame.SupportedMajor == nil {
			return nil, errors.New("localipc: version_mismatch requires supported_major only")
		}
	} else if frame.SupportedMajor != nil {
		return nil, errors.New("localipc: unexpected supported_major")
	} else if frame.Code != "protocol_error" && !hasRequestID {
		return nil, errors.New("localipc: command error requires request_id")
	}
	return frame, nil
}

type requestSignature struct {
	method string
	params [sha256.Size]byte
}

func signature(req Request) requestSignature {
	// All of the idempotent methods have already been decoded to concrete
	// structs, preserving the presence of optional turn fields.
	canonical, err := json.Marshal(req.Params)
	if err != nil {
		panic(err)
	}
	return requestSignature{method: req.Method, params: sha256.Sum256(canonical)}
}

type receipt struct {
	preview       bool // connection-local prepare_handoff read
	signature     requestSignature
	grants        int64
	done          chan struct{}
	bytes         []byte // both encodings are immutable once done closes
	detailedBytes []byte
	history       *historyReply // only for a connection-local history read
}

// WritesIdle is a non-blocking snapshot. Callers must exclude new connections
// and requests before relying on it. Registration in progress counts as busy.
func (s *Server) WritesIdle() bool {
	if !s.writeMu.TryLock() {
		return false
	}
	defer s.writeMu.Unlock()
	return len(s.writes) == 0
}

// WaitWrites waits for every write registered at the time of the call. A
// disconnected peer may have registered a write whose host call has yet to run.
func (s *Server) WaitWrites(ctx context.Context) error {
	s.writeMu.Lock()
	var pending []<-chan struct{}
	for _, r := range s.writes {
		select {
		case <-r.done:
		default:
			pending = append(pending, r.done)
		}
	}
	s.writeMu.Unlock()
	for _, done := range pending {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s *Server) registerWrite(req Request) (*receipt, string) {
	var handoffError string
	var videoInput, mediaOutput, allowRecall, antigravity, profileCandidates, continuity bool
	var config configGrants
	switch p := req.Params.(type) {
	case ConfigInitParams:
		config = configWriteGrants(p, configGrants{})
	case ConfigApplyParams:
		config = configWriteGrants(p, configGrants{local: !p.NoLocalCommand, official: !p.NoOfficialModels, efforts: !p.NoTurnEffort})
	case ModelRuleSaveParams:
		profileCandidates = p.Draft.ProfileRef != nil && !p.Draft.NoProfileCandidates
		antigravity = p.Draft.ProfileRef != nil && !p.Draft.NoAntigravity
	case SteerTurnParams:
		allowRecall = p.Grants.AllowRecall
		videoInput, mediaOutput, antigravity, profileCandidates = p.Grants.VideoInput, p.Grants.MediaOutput, !p.Grants.NoAntigravity, !p.Grants.NoProfileCandidates
	case StartTurnParams:
		allowRecall = p.AllowRecall
		continuity = p.Continuity && p.SessionID != nil
		if p.Handoff != nil {
			handoffError = p.handoffError()
		}
		videoInput = p.VideoInput && (p.MayUseVideo() || p.Handoff != nil)
		mediaOutput = p.MediaOutput
		profileCandidates = !p.NoProfileCandidates && (mediaOutput || p.MayUseProfileCandidates())
		antigravity = !p.NoAntigravity && (p.MayUseAntigravity() || profileCandidates)
	case WorkflowStartParams:
		videoInput = p.SeedAttachment != nil && p.VideoInput
		mediaOutput = p.MediaOutput
		profileCandidates = !p.NoProfileCandidates
	case WorkflowDecideParams:
		profileCandidates = p.Action != "terminate" && !p.NoProfileCandidates
	}
	grants := commandGrants(videoInput, mediaOutput, allowRecall, antigravity, profileCandidates, config, continuity)
	return s.admitWrite(req, grants, handoffError)
}

func scopedHost(ctx context.Context, host Host) Host {
	if scoped, ok := host.(interface{ CommandHost(context.Context) Host }); ok {
		return scoped.CommandHost(ctx)
	}
	return host
}

func executeWrite(ctx context.Context, host Host, req Request) (any, error) {
	host = scopedHost(ctx, host)
	switch p := req.Params.(type) {
	case CheckpointParams:
		return checkedCheckpoint(host, ctx, req.Method, p)
	case RootWorktreeCreateParams:
		v, err := host.(rootWorktreeHost).RootWorktreeCreate(p)
		return v, rootWorktreeError(err, p.matches(v))
	case RootWorktreeCleanParams:
		v, err := host.(rootWorktreeHost).RootWorktreeClean(p)
		return v, rootWorktreeError(err, p.matches(v))
	case ModelRuleSaveParams:
		return host.(modelRulesHost).ModelRuleSave(p)
	case MediaUploadBeginParams:
		return p.mediaReply().checked(host.(mediaVideoHost).MediaUploadBegin(p))
	case MediaUploadChunkParams:
		return p.mediaReply().checked(host.(mediaVideoHost).MediaUploadChunk(p))
	case MediaUploadCommitParams:
		return p.mediaReply().checked(host.(mediaVideoHost).MediaUploadCommit(p))
	case MediaExportParams:
		return p.mediaReply().checked(host.(mediaExportHost).MediaExport(p))
	case MediaUploadParams:
		return p.mediaReply().checked(host.(mediaHost).MediaUpload(p))
	case ConfigInitParams:
		return host.(configManageHost).ConfigInit(p)
	case ConfigApplyParams:
		return host.(configManageHost).ConfigApply(p)
	case CredentialSetParams:
		return host.(configManageHost).CredentialSet(p)
	case CredentialDeleteParams:
		return host.(configManageHost).CredentialDelete(p)
	case WorkflowStartParams:
		result, err := host.(workflowsRunHost).WorkflowStart(p)
		return result, startReceiptError(WorkflowStart, workflowStartError(err))
	case WorkflowDecideParams:
		return Empty{}, workflowControlError(host.(workflowsControlHost).WorkflowDecide(p))
	case WorkflowResolveRunParams:
		return Empty{}, workflowControlError(host.(workflowsControlHost).WorkflowResolveRun(p))
	case WorkflowSupplementParams:
		return Empty{}, workflowControlError(host.(workflowsControlHost).WorkflowSupplement(p))
	case StartTurnParams:
		result, err := host.StartTurn(p)
		if errors.Is(err, CommandError(CodeResumeUnavailable)) {
			if !p.Continuity || p.SessionID == nil || p.Handoff != nil || p.HasAttachments() || p.ProfileRef != nil ||
				err != CommandError(CodeResumeUnavailable) || result != (StartTurnResult{}) {
				return nil, CommandError(CodeRunUnresolved)
			}
			return nil, err
		}
		if p.Handoff != nil && p.Handoff.Context != nil {
			return result, startReceiptError(methodStartTurn, sharedContextError(err))
		}
		if p.ProfileRef != nil || p.NeedsMediaPrivacy(p.VideoInput, p.MediaOutput) {
			return result, startReceiptError(methodStartTurn, profileUseError(err))
		}
		return result, err
	case UpdateSharedContextParams:
		return Empty{}, sharedContextError(host.(sharedContextHost).UpdateSharedContext(ctx, p))
	case SteerTurnParams:
		v, err := host.(steeringHost).SteerTurn(req.RequestID, p)
		if err == nil && (v.SteerID != req.RequestID || v.QueuedSeq <= max(p.StartSeq, p.BindingSeq)) {
			return nil, CommandError("invalid_result")
		}
		return v, steeringError(err)
	case WithdrawSteerParams:
		return Empty{}, steeringError(host.(steeringHost).WithdrawSteer(p))
	case RunParams:
		return Empty{}, host.CancelRun(p)
	case CancelTaskParams:
		return Empty{}, cancelTaskError(host.(taskCancelHost).CancelTask(p))
	// The host owns accepted writes. Only the receipt waiter belongs to the connection.
	case RenameRootParams:
		return Empty{}, sessionManageError(host.(sessionManageHost).RenameRoot(ctx, p))
	case SetRootArchivedParams:
		return Empty{}, sessionManageError(host.(sessionArchiveHost).SetRootArchived(ctx, p))
	case SetRootPinnedParams:
		return Empty{}, sessionManageError(host.(sessionPinHost).SetRootPinned(ctx, p))
	case ResolveRootRunParams:
		return Empty{}, sessionManageError(host.(sessionResolveHost).ResolveRootRun(ctx, p))
	case DeleteRootParams:
		return Empty{}, sessionManageError(host.(sessionManageHost).DeleteRoot(ctx, p))
	case profileParams:
		return writeProfile(host.(profilesManageHost), p)
	case workflowParams:
		return writeWorkflow(host.(workflowsManageHost), p)
	case ApprovalParams:
		return Empty{}, host.AnswerApproval(p)
	case QuestionParams:
		err := host.AnswerQuestion(p)
		if p.Answers != nil {
			err = questionError(methodQuestion, err)
		}
		return Empty{}, err
	default:
		panic("localipc: write with unregistered parameter type")
	}
}

func encodeReply(id string, value any, err error, maxFrameBytes int) (legacy, detailed []byte) {
	var frame Frame = Result{RequestID: id, Value: value}
	var commandErr CommandError
	issue, workflowInvalid := err.(*workflow.ValidationError)
	switch {
	case err == CommandError(CodeResumeUnavailable):
		// Only the exact pre-prompt rejection can authorize a fresh preview.
		// Its live reply and retained receipt must be the same bare error.
		return errorReply(id, CodeResumeUnavailable), nil
	case workflowInvalid:
		// A validated graph diagnostic is part of the base workflow reply.
		frame = Error{RequestID: id, Code: "workflow_invalid", Diagnostic: issue}
	case errors.As(err, &commandErr) && tokenPattern.MatchString(string(commandErr)):
		frame = Error{RequestID: id, Code: string(commandErr), Failure: CommandFailure(commandErr, err)}
	case err != nil:
		frame = Error{RequestID: id, Code: "command_failed", Failure: CommandFailure("command_failed", err)}
	}
	encoded, encodeErr := EncodeFrame(frame)
	if errors.Is(encodeErr, ErrFrameSize) || len(encoded) > maxFrameBytes {
		return errorReply(id, "receipt_too_large"), nil
	}
	if encodeErr != nil {
		return errorReply(id, "invalid_result"), nil
	}
	if commandFrame, ok := frame.(Error); ok {
		var diagnostic DetailedError
		if errors.As(err, &diagnostic) {
			detailed = encodeDetailedReply(commandFrame, diagnostic.CommandDetail(), maxFrameBytes)
		}
	}
	return encoded, detailed
}

func encodeDetailedReply(frame Error, detail string, maxFrameBytes int) []byte {
	if detail == "" || !utf8.ValidString(detail) {
		return nil
	}
	// Try the whole detail first, then use encoded sizes to account for JSON escaping.
	size := min(len(detail), maxFrameBytes)
	var best []byte
	for low, high := 1, size; low <= high; size = low + (high-low)/2 {
		end := size
		for end < len(detail) && !utf8.RuneStart(detail[end]) {
			end--
		}
		frame.Detail = detail[:end]
		raw, err := EncodeFrame(frame)
		if err != nil || len(raw) > maxFrameBytes {
			high = size - 1
			continue
		}
		if end != 0 {
			best = raw
		}
		low = size + 1
	}
	return best
}

func errorReply(id, code string) []byte {
	return fixedFrame(Error{RequestID: id, Code: code})
}

func fixedFrame(f Frame) []byte {
	b, err := EncodeFrame(f)
	if err != nil {
		panic(err)
	}
	return b
}

// Keep a validated diagnostic across scopes that deliberately discard
// DetailedError and sanitize the command code.
func scopedError(code CommandError, err error) error {
	if f := providerapi.FailureOf(err); f != nil {
		return providerapi.WithFailure(code, f)
	}
	return code
}

func CommandFailure(code CommandError, err error) *providerapi.Failure {
	if code == "cancelled" || code == "core_closing" || errors.Is(err, context.Canceled) {
		return nil
	}
	if f := providerapi.FailureOf(err); f != nil {
		return f
	}
	switch code {
	case "config_error", "config_invalid", "config_io_error", "config_unsafe", "credential_unavailable", "credential_invalid":
		return providerapi.NewFailure("config_invalid")
	case "runtime_directory_error":
		return providerapi.NewFailure("runtime_directory_error")
	case "official_permission_unavailable", "permission_denied", "permission_unsupported", "permission_escalation":
		return providerapi.NewFailure("admission_denied")
	case "executable_missing", "executable_unsafe":
		return providerapi.NewFailure(string(code))
	}
	return providerapi.NewFailure("command_failed")
}
