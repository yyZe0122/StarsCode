package localipc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"regexp"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	maxWriteIDs       = 4096
	maxReceiptBytes   = 1 << 10 // complete frame, including the length header
	methodPing        = "ping"
	methodStatus      = "status"
	methodStartTurn   = "start_turn"
	methodCancelRun   = "cancel_run"
	methodApproval    = "answer_approval"
	methodQuestion    = "answer_question"
	methodSubscribe   = "subscribe"
	methodUnsubscribe = "unsubscribe"
)

const errInvalidWorkspace = CommandError("invalid_workspace")

var tokenPattern = regexp.MustCompile("^[a-z][a-z0-9_.-]*$")

// When encoding a Request, implemented methods require their corresponding
// parameter struct or a non-nil pointer to it. Reserved and unknown methods
// require a JSON object as json.RawMessage or a non-nil *json.RawMessage.
// Decoding returns typed parameters, except for commands validated after
// capability negotiation and reserved or unknown methods (json.RawMessage).
type Request struct {
	InstanceID string `json:"instance_id"`
	RequestID  string `json:"request_id"`
	Method     string `json:"method"`
	Params     any    `json:"params"`
}

// For encoding, Result.Value accepts Empty, StatusResult, StartTurnResult,
// SubscribeResult, TurnRulesResult, InteractionResult, PrepareHandoffResult,
// TurnHandoffResult, SteerTurnResult, TurnSteersResult, LatestRootResult, RootViewResult, ListRootsResult,
// ListWorkspacesResult, ListSessionsResult, UsagePage, WorkflowRunsPage, WorkspaceDiffResult, WorkspaceGitSummaryResult, RootHistoryResult, TaskHistoryResult, HistoryInputReadResult,
// ConfigCatalogResult, ConfigGetResult, ConfigWriteResult, ProfilesListResult, ProfileGetResult, ProfileWriteResult,
// ProfilePreflightResult, WorkflowsListResult, WorkflowGetResult, WorkflowWriteResult, WorkflowPreflightResult,
// WorkflowViewResult, WorkflowSubscribeResult, MediaUploadResult, MediaUploadBeginResult,
// MediaUploadChunkResult, MediaUploadCommitResult, MediaStatResult, MediaReadResult, MediaExportResult,
// ProviderProbeResult, ProviderModelsDiscoverResult, PresetModelsDiscoverResult, ModelMetadataRefreshResult,
// OfficialCLICheckResult, OfficialSetupCheckResult, OfficialModelsDiscoverResult, ACPInspectResult,
// OfficialAccountReadResult, OfficialCLIUpdatePreviewResult, OfficialCLIUpdateApplyResult,
// LogsQueryResult, LogsSubscribeResult or non-nil
// pointers to these types.
type Result struct {
	RequestID string `json:"request_id"`
	Value     any    `json:"value"`
}

type Error struct {
	Failure        *providerapi.Failure      `json:"failure,omitempty"`
	RequestID      string                    `json:"request_id,omitempty"`
	Code           string                    `json:"code"`
	SupportedMajor *uint32                   `json:"supported_major,omitempty"`
	Detail         string                    `json:"detail,omitempty"`
	Diagnostic     *workflow.ValidationError `json:"diagnostic,omitempty"`
}

func (Request) frameKind() string { return "request" }
func (Result) frameKind() string  { return "result" }
func (Error) frameKind() string   { return "error" }
func (e Error) Error() string {
	if e.Diagnostic != nil && e.Code == "workflow_invalid" && validWorkflowDiagnostic(e.Diagnostic) {
		return "localipc: " + e.Diagnostic.Error()
	}
	if e.Detail != "" {
		return "localipc: " + e.Code + ": " + e.Detail
	}
	return "localipc: " + e.Code
}

// Empty is the parameter type for ping and the result of commands with no
// return fields.
type Empty struct{}

// RunParams identifies a run within its tree.
type RunParams struct {
	TreeID string `json:"tree_id"`
	RunID  string `json:"run_id"`
}

type LatestRootParams struct {
	Workspace string `json:"workspace"`
}

type LatestRootResult struct {
	RootID  string `json:"root_id"`
	Partial bool   `json:"partial,omitempty"`
}

type StartTurnParams struct {
	PromptLanguage promptlang.Language  `json:"prompt_language,omitempty"`
	Workspace      string               `json:"workspace"`
	Input          string               `json:"input"`
	SessionID      *string              `json:"session_id,omitempty"`
	Driver         *string              `json:"driver,omitempty"`
	Provider       *string              `json:"provider,omitempty"`
	Model          *string              `json:"model,omitempty"`
	Effort         *string              `json:"effort,omitempty"`
	Mode           *string              `json:"mode,omitempty"`
	Role           *string              `json:"role,omitempty"`
	TimeoutMS      *int                 `json:"timeout_ms,omitempty"`
	Handoff        *HandoffConfirmation `json:"handoff,omitempty"`
	ProfileRef     *driver.ProfileRef   `json:"profile_ref,omitempty"`
	// Use SetAttachments for ordered input. Keep the single-item Go entry
	// point for clients that freeze it by value on a receipt retry.
	Attachments *[1]MediaAttachment `json:"-"`
	attachments *[]MediaAttachment

	VideoInput          bool `json:"-"` // Negotiated by the server.
	MediaOutput         bool `json:"-"` // Negotiated by the server.
	AllowRecall         bool `json:"-"` // Negotiated by the server.
	NoAntigravity       bool `json:"-"` // Covers implicit selections via a profile or session.
	NoProfileCandidates bool `json:"-"` // Applies to resolved profiles, including delegated tasks.
}

func (p StartTurnParams) hasSelection() bool {
	return p.Driver != nil || p.Provider != nil || p.Model != nil || p.Mode != nil || p.Effort != nil || p.Role != nil || p.ProfileRef != nil
}

func (turn gatedTurnFields) hasSelection() bool {
	o := turn.fields
	return o["driver"] != nil || o["provider"] != nil || o["model"] != nil || o["mode"] != nil || o["effort"] != nil || o["role"] != nil || o["profile_ref"] != nil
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

type ApprovalParams struct {
	TreeID     string `json:"tree_id"`
	TaskID     string `json:"task_id"`
	ApprovalID string `json:"approval_id"`
	Decision   string `json:"decision"`
}

type QuestionParams struct {
	TreeID     string `json:"tree_id"`
	TaskID     string `json:"task_id"`
	QuestionID string `json:"question_id"`
	Answer     string `json:"answer"`
}

type SubscribeParams struct {
	TreeID   string `json:"tree_id"`
	AfterSeq int64  `json:"after_seq,string"`
}

type UnsubscribeParams struct {
	SubscriptionID string `json:"subscription_id"`
}

type StatusResult struct {
	State string `json:"state"`
}

type StartTurnResult struct {
	TreeID string `json:"tree_id"`
	RunID  string `json:"run_id"`
}

type SubscribeResult struct {
	Mode    string `json:"mode"`
	HeadSeq int64  `json:"head_seq,string"`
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
		(req.Method != PrepareHandoff || payloadBytes > MaxHandoffPreviewPayloadBytes) {
		return nil, ErrFrameSize
	}
	logs := logsMethod(req.Method)
	if logs && frameBytes > LogsFrameBytes {
		return nil, ErrFrameSize
	}
	envelope := map[string]any{"instance_id": &req.InstanceID, "request_id": &req.RequestID}
	deferParams := mode == deferAllParams || mode == deferGatedParams &&
		(sharedContextMethod(req.Method) || steeringMethod(req.Method) || req.Method == RootView || req.Method == ListRoots || req.Method == RootHistory || taskHistoryMethod(req.Method) || req.Method == CancelTask ||
			sessionManageMethod(req.Method) || workspaceIndexMethod(req.Method) || executionIndexMethod(req.Method) || workspaceGitMethod(req.Method) || configCapability(req.Method) != "" ||
			profileCapability(req.Method) != "" || req.Method == ProfilePreflight || workflowCapability(req.Method) != "" ||
			req.Method == WorkflowStart || workflowViewMethod(req.Method) || workflowControlMethod(req.Method) ||
			mediaCapability(req.Method) != "" || inspectionMethod(req.Method) || logs)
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
	if (req.Method == ProfilePreflight || workflowViewMethod(req.Method) || executionIndexMethod(req.Method)) && frameBytes > MaxPayloadBytes {
		return nil, ErrFrameSize
	}
	if chunkedUpload(req.Method) && frameBytes > MaxPayloadBytes ||
		workspaceGitMethod(req.Method) && frameBytes+maxRequestID-len(req.RequestID) > MaxPayloadBytes {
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
	if mediaCapability(req.Method) != "" {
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
	if workflowCapability(req.Method) != "" {
		var err error
		req.Params, err = decodeWorkflowParams(req.Method, raw)
		return req, err
	}
	if profileCapability(req.Method) != "" {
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
	if configCapability(req.Method) != "" {
		var err error
		req.Params, err = decodeConfigParams(req.Method, raw)
		return req, err
	}
	var params object
	var err error
	if req.Method == methodStartTurn {
		params, err = parseTurnFields(raw)
		media := hasAttachments(params)
		if payloadBytes > MaxPayloadBytes && (params["handoff"] == nil || media) {
			return nil, ErrFrameSize
		}
		if params["profile_ref"] != nil || media || params["effort"] != nil || params["handoff"] != nil {
			if params["profile_ref"] != nil && frameBytes > MaxPayloadBytes {
				err = ErrFrameSize
			} else if media && (err != nil || !pairedSurrogates(raw)) {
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
		if mode == strictParams && payloadBytes > MaxPayloadBytes {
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
	if mode == deferGatedParams && (interactionMethod(req.Method) || handoffQuery(req.Method)) {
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
		p, err := decodeListSessionsParams(o)
		return ListWorkflowRunsParams(p), err
	case WorkspaceDiff:
		return decodeWorkspaceDiffParams(o)
	case WorkspaceGitSummary:
		return decodeWorkspaceGitSummaryParams(o)
	case SteerTurn, WithdrawSteer, GetTurnSteers:
		return decodeSteeringParams(method, o)
	case RootHistory:
		return decodeRootHistoryParams(o)
	case ReadSharedContext:
		return decodeReadSharedContext(o)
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
		var p QuestionParams
		err := o.decode(map[string]any{
			"tree_id": &p.TreeID, "task_id": &p.TaskID, "question_id": &p.QuestionID, "answer": (*unicodeText)(&p.Answer),
		}, nil)
		if err != nil {
			return nil, err
		}
		return p, checkTreeID(p.TreeID)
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
	var input any = &p.Input
	if raw := o["handoff"]; raw != nil {
		if !validHandoffTargetText(o) {
			return p, errFrameUTF8
		}
		p.Handoff = new(HandoffConfirmation)
		if err := p.Handoff.decode(raw, payloadBytes-encodedTextBytes(o["input"])); err != nil {
			return p, err
		}
		delete(o, "handoff")
		input = (*unicodeText)(&p.Input)
	}
	err := o.decode(map[string]any{"workspace": &p.Workspace, "input": input},
		map[string]any{
			"session_id": &p.SessionID, "driver": &p.Driver, "provider": &p.Provider,
			"model": &p.Model, "mode": &p.Mode, "effort": &p.Effort, "role": &p.Role, "timeout_ms": &p.TimeoutMS,
			"profile_ref": &p.ProfileRef, "prompt_language": &p.PromptLanguage,
		})
	if err != nil {
		return p, err
	}
	if p.Effort != nil && !pairedSurrogates(o["effort"]) || p.Role != nil && !pairedSurrogates(o["role"]) {
		return p, errFrameUTF8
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
	case value[SharedContext] != nil:
		var v ReadSharedContextResult
		err = value.decode(map[string]any{SharedContext: &v.SharedContext}, nil)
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
	case value["model_usage"] != nil || value["usage"] != nil || value["runs"] != nil:
		if frameBytes > MaxPayloadBytes {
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
	case value["roots"] != nil:
		result.Value, err = decodeListRootsResult(value)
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
		err = value.decode(map[string]any{"state": &status.State}, nil)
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

func decodeError(o object, frameBytes int) (Frame, error) {
	var frame Error
	_, hasRequestID := o["request_id"]
	_, hasDetail := o["detail"]
	if !takeWorkflowDiagnostic(o, &frame.Diagnostic) {
		return nil, errWorkflowResult
	}
	err := o.decode(map[string]any{"code": &frame.Code}, map[string]any{
		"request_id": &frame.RequestID, "supported_major": &frame.SupportedMajor, "detail": &frame.Detail, "failure": &frame.Failure,
	})
	if err != nil {
		return nil, err
	}
	if frame.Failure != nil && (!hasRequestID || frame.Code == "cancelled" || frame.Code == "core_closing") {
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
	preview           bool // connection-local prepare_handoff read
	signature         requestSignature
	videoInput        bool // Keep the original permission for opaque attachment and session IDs.
	mediaOutput       bool // Not part of the wire parameters or their signature.
	allowRecall       bool
	antigravity       bool
	profileCandidates bool
	localCommand      bool
	officialModels    bool
	localEfforts      bool
	done              chan struct{}
	bytes             []byte // both encodings are immutable once done closes
	detailedBytes     []byte
	history           *historyReply // only for a connection-local history read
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
	var videoInput, mediaOutput, allowRecall, antigravity, profileCandidates bool
	var localCommand, officialModels, localEfforts bool
	switch p := req.Params.(type) {
	case ConfigApplyParams:
		// A sparse edit can depend on the saved declaration. Its receipt
		// cannot be recovered on a connection missing the original grant.
		localCommand = !p.NoLocalCommand
		for _, op := range p.Ops {
			if _, set := op.Fields["model_efforts"]; !set || localCommandFields(op.Fields) {
				continue // Explicit local settings are checked before registration.
			}
			officialModels = !p.NoOfficialModels
			if configStringField(op.Fields, "driver") == "" {
				localEfforts = localCommand && !p.NoTurnEffort
			}
		}
	case ModelRuleSaveParams:
		profileCandidates = p.Draft.ProfileRef != nil && !p.Draft.NoProfileCandidates
		antigravity = p.Draft.ProfileRef != nil && !p.Draft.NoAntigravity
	case SteerTurnParams:
		allowRecall = p.Grants.AllowRecall
		videoInput, mediaOutput, antigravity, profileCandidates = p.Grants.VideoInput, p.Grants.MediaOutput, !p.Grants.NoAntigravity, !p.Grants.NoProfileCandidates
	case StartTurnParams:
		allowRecall = p.AllowRecall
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
	// Never expand an over-limit input again for the canonical signature.
	// An invalid handoff cannot be identical to any registered write.
	var key requestSignature
	if handoffError == "" {
		key = signature(req)
	}
	s.writeMu.Lock()
	if existing, ok := s.writes[req.RequestID]; ok {
		s.writeMu.Unlock()
		if handoffError != "" || existing.signature != key {
			return nil, "request_id_conflict"
		}
		// Handoffs, drawing-capable starts and steers need identical grants. Other
		// writes retain the original rule that a retry must not lose access.
		turn, _ := req.Params.(StartTurnParams)
		changed := func(before, after bool) bool {
			return before != after && (turn.Handoff != nil || mediaOutput || before || req.Method == SteerTurn)
		}
		if existing.allowRecall != allowRecall || existing.localCommand && !localCommand || existing.officialModels && !officialModels ||
			existing.localEfforts && !localEfforts ||
			existing.mediaOutput != mediaOutput || changed(existing.videoInput, videoInput) ||
			changed(existing.antigravity, antigravity) || changed(existing.profileCandidates, profileCandidates) {
			return nil, "unsupported_command"
		}
		return existing, ""
	}
	if handoffError != "" {
		s.writeMu.Unlock()
		return nil, handoffError
	}
	if len(s.writes) == maxWriteIDs {
		s.writeMu.Unlock()
		return nil, "idempotency_full"
	}
	r := &receipt{signature: key, videoInput: videoInput, mediaOutput: mediaOutput, allowRecall: allowRecall,
		localCommand: localCommand, officialModels: officialModels, localEfforts: localEfforts,
		antigravity: antigravity, profileCandidates: profileCandidates, done: make(chan struct{})}
	s.writes[req.RequestID] = r
	s.writeMu.Unlock()

	go func() {
		value, err := executeWrite(s.host, req)
		r.bytes, r.detailedBytes = encodeReply(req.RequestID, value, err, maxReceiptBytes)
		close(r.done)
	}()
	return r, ""
}

func executeWrite(host Host, req Request) (any, error) {
	switch p := req.Params.(type) {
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
		return result, workflowStartError(err)
	case WorkflowDecideParams:
		return Empty{}, workflowControlError(host.(workflowsControlHost).WorkflowDecide(p))
	case WorkflowResolveRunParams:
		return Empty{}, workflowControlError(host.(workflowsControlHost).WorkflowResolveRun(p))
	case StartTurnParams:
		result, err := host.StartTurn(p)
		if p.Handoff != nil && p.Handoff.Context != nil {
			return result, sharedContextError(err)
		}
		if p.ProfileRef != nil || p.NeedsMediaPrivacy(p.VideoInput, p.MediaOutput) {
			return result, profileUseError(err)
		}
		return result, err
	case UpdateSharedContextParams:
		return Empty{}, sharedContextError(host.(sharedContextHost).UpdateSharedContext(context.Background(), p))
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
		return Empty{}, sessionManageError(host.(sessionManageHost).RenameRoot(context.Background(), p))
	case DeleteRootParams:
		return Empty{}, sessionManageError(host.(sessionManageHost).DeleteRoot(context.Background(), p))
	case profileParams:
		return writeProfile(host.(profilesManageHost), p)
	case workflowParams:
		return writeWorkflow(host.(workflowsManageHost), p)
	case ApprovalParams:
		return Empty{}, host.AnswerApproval(p)
	case QuestionParams:
		return Empty{}, host.AnswerQuestion(p)
	default:
		panic("localipc: write with unregistered parameter type")
	}
}

func encodeReply(id string, value any, err error, maxFrameBytes int) (legacy, detailed []byte) {
	var frame Frame = Result{RequestID: id, Value: value}
	var commandErr CommandError
	issue, workflowInvalid := err.(*workflow.ValidationError)
	switch {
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
