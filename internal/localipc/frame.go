// Package localipc implements the local Core wire protocol over an already
// connected stream. The host provides command execution and committed views.
package localipc

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const (
	frameHeaderSize = 4
	maxRequestID    = 64
)

var (
	ErrFrameSize = errors.New("localipc: payload size outside the allowed range for this frame")
	errFrameUTF8 = errors.New("localipc: outbound frame contains invalid UTF-8")

	hexIDPattern = regexp.MustCompile("^[0-9a-f]{32}$")
	timePattern  = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?Z$`)
)

// Frame is a wire frame declared in the IPC contract.
type Frame interface {
	frameKind() string
}

func ReadFrame(r io.Reader) (Frame, error) {
	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	return readBody(r, header, decodeFrame)
}

func readBody(r io.Reader, header [frameHeaderSize]byte, decode func([]byte) (Frame, error)) (Frame, error) {
	// An unbound stream can carry either direction. The decoder checks the
	// actual kind, method, and encoded handoff fields within this outer bound.
	return readBodyLimit(r, header, MaxHandoffStartPayloadBytes, decode)
}

func readBodyLimit(r io.Reader, header [frameHeaderSize]byte, limit int, decode func([]byte) (Frame, error)) (Frame, error) {
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > uint32(limit) {
		return nil, ErrFrameSize
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, partialFrameError(err)
	}
	return decode(body)
}

func WriteFrame(w io.Writer, frame Frame) error {
	raw, err := EncodeFrame(frame)
	if err != nil {
		return err
	}
	return writeBytes(w, raw)
}

func writeBytes(w io.Writer, raw []byte) error {
	n, err := w.Write(raw)
	if err == nil && n != len(raw) {
		return io.ErrShortWrite
	}
	return err
}

// EncodeFrame validates and returns a complete frame, including its header.
func EncodeFrame(frame Frame) ([]byte, error) {
	return encodeFrame(frame, strictParams)
}

func encodeFrame(frame Frame, mode requestParamsMode) ([]byte, error) {
	limit := MaxPayloadBytes
	switch m := frame.(type) {
	case EventsBatch:
		return encodeEventsBatch(m)
	case DesktopUpdateExitIfIdle:
		if err := checkInstanceID(m.InstanceID); err != nil {
			return nil, err
		}
	case SubscribeApplied:
		if !validRequestID(m.SubscriptionID) || m.Seq <= 0 {
			return nil, errors.New("localipc: invalid subscribe_applied")
		}
	case Event:
		if err := checkFrameStrings(m.SubscriptionID, m.Event.TreeID, m.Event.At, m.Event.Type); err != nil {
			return nil, err
		}
		if !utf8.Valid(m.Event.Payload) {
			return nil, errFrameUTF8
		}
		prepared, err := prepareEvent(m.Event)
		if err != nil {
			return nil, err
		}
		return prepared.checkedBytes(m.SubscriptionID)
	case Snapshot:
		if err := checkSnapshotText(m); err != nil {
			return nil, err
		}
		prepared, err := prepareSnapshot(m.View)
		if err != nil {
			return nil, err
		}
		return prepared.checkedBytes(m.SubscriptionID)
	case Hello:
		if err := checkFrameStrings(m.Capabilities...); err != nil {
			return nil, err
		}
		m.Capabilities = sortedCapabilities(m.Capabilities)
		frame = m
	case HelloAck:
		if !utf8.ValidString(m.InstanceID) {
			return nil, errFrameUTF8
		}
		if err := checkFrameStrings(m.Capabilities...); err != nil {
			return nil, err
		}
		if !validMode(m.Mode) || !validGroups(m.Capabilities) {
			return nil, errors.New("localipc: invalid mode or group")
		}
		if err := checkInstanceID(m.InstanceID); err != nil {
			return nil, err
		}
		m.Capabilities = sortedCapabilities(m.Capabilities)
		frame = m
	case Request:
		if err := checkFrameStrings(m.InstanceID, m.RequestID, m.Method); err != nil {
			return nil, err
		}
		if err := checkInstanceID(m.InstanceID); err != nil {
			return nil, err
		}
		if err := checkRequestParams(m.Method, m.Params); err != nil {
			return nil, err
		}
		switch m.Method {
		case PrepareHandoff:
			limit = MaxHandoffPreviewPayloadBytes
		case methodStartTurn:
			limit = MaxHandoffStartPayloadBytes
		case WorkflowStart:
			limit = MaxTurnPayloadBytes
		}
	case Result:
		if !utf8.ValidString(m.RequestID) {
			return nil, errFrameUTF8
		}
		if err := checkResultValue(m.Value); err != nil {
			return nil, err
		}
		switch m.Value.(type) {
		case PrepareHandoffResult, *PrepareHandoffResult:
			limit = MaxHandoffPreviewPayloadBytes
		}
	case Error:
		if err := checkFrameStrings(m.RequestID, m.Code, m.Detail); err != nil {
			return nil, err
		}
	case WorkflowDeltaFrame:
		if err := checkFrameStrings(m.SubscriptionID, m.TreeID); err != nil {
			return nil, err
		}
	case LogEntry:
		if err := checkFrameStrings(m.SubscriptionID); err != nil {
			return nil, err
		}
	case LogGap:
		if err := checkFrameStrings(m.SubscriptionID, m.Code); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("localipc: expected a frame value")
	}
	body, err := json.Marshal(frame)
	if err != nil {
		return nil, err
	}
	prefix := fmt.Sprintf(`{"kind":%q,`, frame.frameKind())
	if len(prefix)+len(body)-1 > limit {
		return nil, ErrFrameSize
	}
	payload := append([]byte(prefix), body[1:]...)
	if _, err := decodeWireFrame(payload, mode); err != nil {
		return nil, err
	}
	return framedPayload(payload), nil
}

// Check the original strings before json.Marshal can replace invalid bytes.
func checkFrameStrings(values ...string) error {
	for _, value := range values {
		if !utf8.ValidString(value) {
			return errFrameUTF8
		}
	}
	return nil
}

func checkSnapshotText(m Snapshot) error {
	if err := checkFrameStrings(m.SubscriptionID, m.View.TreeID); err != nil {
		return err
	}
	for _, node := range m.View.TreeState {
		if err := checkFrameStrings(node.TaskID, node.ParentTaskID, node.State); err != nil {
			return err
		}
	}
	for _, text := range m.View.PartialText {
		if err := checkFrameStrings(text.TaskID, text.Text); err != nil {
			return err
		}
	}
	for _, item := range m.View.Pending {
		if err := checkFrameStrings(item.Kind, item.ID, item.TaskID); err != nil {
			return err
		}
	}
	return nil
}

// Check outbound parameter types before JSON encoding can invoke a marshaler.
func checkRequestParams(method string, params any) error {
	if configMethod(method) {
		return checkConfigParams(method, params)
	}
	if profileMethod(method) {
		return checkProfileParams(method, params)
	}
	if workflowMethod(method) {
		return checkWorkflowParams(method, params)
	}
	switch method {
	case methodPing:
		return checkTypedRequestParams(params, func(Empty) error { return nil })
	case MediaUpload:
		return checkTypedRequestParams(params, checkMediaUpload)
	case MediaUploadBegin:
		return checkTypedRequestParams(params, func(p MediaUploadBeginParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.MIME, p.SHA256)
		})
	case MediaUploadChunk:
		return checkTypedRequestParams(params, func(p MediaUploadChunkParams) error {
			if len(p.Data) > MaxMediaUploadChunkBytes {
				return errMediaParams
			}
			return checkFrameStrings(p.Workspace, p.TreeID, p.UploadID, p.MIME)
		})
	case MediaUploadCommit:
		return checkTypedRequestParams(params, func(p MediaUploadCommitParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.UploadID, p.MIME)
		})
	case MediaStat:
		return checkTypedRequestParams(params, func(p MediaStatParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.MediaID)
		})
	case MediaRead:
		return checkTypedRequestParams(params, func(p MediaReadParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.MediaID)
		})
	case MediaExport:
		return checkTypedRequestParams(params, func(p MediaExportParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.MediaID, p.RelativePath)
		})
	case WorkflowView:
		return checkTypedRequestParams(params, func(p WorkflowViewParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.AfterKey)
		})
	case WorkflowSubscribe:
		return checkTypedRequestParams(params, func(p WorkflowSubscribeParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID)
		})
	case WorkflowStart:
		return checkTypedRequestParams(params, func(p WorkflowStartParams) error {
			if err := checkWorkflowIntentStrings(p.PermissionIntents); err != nil {
				return err
			}
			if a := p.SeedAttachment; a != nil {
				if err := checkFrameStrings(a.PortID, a.MediaID); err != nil {
					return err
				}
			}
			return checkFrameStrings(p.Workspace, string(p.Ref.Scope), p.Ref.WorkflowID, p.Ref.Revision, p.Input, p.MainModel, p.AcceptedPermissionDigest)
		})
	case WorkflowDecide:
		return checkTypedRequestParams(params, func(p WorkflowDecideParams) error {
			a := p.Args
			for _, limits := range []map[string]int{a.MaxRetries, a.MaxReworks} {
				for id := range limits {
					if !utf8.ValidString(id) {
						return errFrameUTF8
					}
				}
			}
			return checkFrameStrings(p.Workspace, p.TreeID, p.PendingID, p.Action, a.NodeID, a.EdgeID, a.Model, a.Input)
		})
	case WorkflowResolveRun:
		return checkTypedRequestParams(params, func(p WorkflowResolveRunParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.RunID, p.PendingID, p.State)
		})
	case WorkflowSupplement:
		return checkTypedRequestParams(params, func(p WorkflowSupplementParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.Input)
		})
	case ProfilePreflight:
		return checkTypedRequestParams(params, func(p ProfilePreflightParams) error {
			if p.Parent != nil {
				if err := checkFrameStrings(p.Parent.TreeID, p.Parent.RunID, p.Parent.TaskID); err != nil {
					return err
				}
			}
			return checkFrameStrings(p.Workspace, string(p.Ref.Scope), p.Ref.ProfileID, p.Ref.Revision)
		})
	case LogsQuery:
		return checkTypedRequestParams(params, func(p LogsQueryParams) error { return p.checkText() })
	case LogsSubscribe:
		return checkTypedRequestParams(params, func(p LogsSubscribeParams) error { return p.checkText() })
	case LogsUnsubscribe:
		return checkTypedRequestParams(params, func(p LogsUnsubscribeParams) error {
			return checkFrameStrings(p.SubscriptionID)
		})
	case ProviderProbe:
		return checkTypedRequestParams(params, func(p ProviderProbeParams) error {
			return checkFrameStrings(p.ProviderID, p.ExpectedRevision, p.Scope)
		})
	case ProviderModelsDiscover:
		return checkTypedRequestParams(params, func(p ProviderModelsDiscoverParams) error {
			return checkFrameStrings(p.ProviderID, p.ExpectedRevision)
		})
	case PresetModelsDiscover:
		return checkTypedRequestParams(params, func(p PresetModelsDiscoverParams) error {
			return checkFrameStrings(p.PresetID, p.APIKey)
		})
	case ModelMetadataRefresh:
		return checkTypedRequestParams(params, func(ModelMetadataRefreshParams) error { return nil })
	case OfficialCLICheck:
		return checkTypedRequestParams(params, func(p OfficialCLICheckParams) error {
			return checkFrameStrings(p.ProviderID, p.ExpectedRevision)
		})
	case OfficialQuotaRead:
		return checkTypedRequestParams(params, func(p OfficialQuotaReadParams) error { return checkFrameStrings(p.ProviderID, p.ExpectedRevision) })
	case OfficialAccountRead:
		return checkTypedRequestParams(params, func(p OfficialAccountReadParams) error { return checkFrameStrings(p.ProviderID, p.ExpectedRevision) })
	case OfficialCLIUpdatePreview:
		return checkTypedRequestParams(params, func(p OfficialCLIUpdatePreviewParams) error {
			return checkFrameStrings(p.ProviderID, p.ExpectedRevision)
		})
	case OfficialCLIUpdateApply:
		return checkTypedRequestParams(params, func(p OfficialCLIUpdateApplyParams) error { return checkFrameStrings(p.PlanID, p.ExpectedRevision) })
	case OfficialSetupCheck:
		return checkTypedRequestParams(params, func(p OfficialSetupCheckParams) error {
			return checkFrameStrings(p.Product)
		})
	case ACPInspect:
		return checkTypedRequestParams(params, func(p ACPInspectParams) error {
			return checkFrameStrings(p.ProviderID, p.ExpectedRevision, p.Workspace)
		})
	case OfficialModelsDiscover:
		return checkTypedRequestParams(params, func(p OfficialModelsDiscoverParams) error {
			return checkFrameStrings(p.Product, p.InstallationID, p.ProviderID, p.ExpectedRevision)
		})
	case GetCommandReceipt:
		return checkTypedRequestParams(params, func(p GetCommandReceiptParams) error { return p.validate() })
	case LatestRoot:
		return checkTypedRequestParams(params, func(p LatestRootParams) error { return checkFrameStrings(p.Workspace) })
	case RootView:
		return checkTypedRequestParams(params, func(p RootViewParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID)
		})
	case ListRoots:
		return checkTypedRequestParams(params, func(p ListRootsParams) error { return checkFrameStrings(p.Workspace) })
	case ListWorkspaces:
		return checkTypedRequestParams(params, func(p ListWorkspacesParams) error { return checkFrameStrings(p.AfterKey) })
	case ListSessions:
		return checkTypedRequestParams(params, func(p ListSessionsParams) error {
			return checkFrameStrings(p.Workspace, p.AfterID)
		})
	case ModelUsage:
		return checkTypedRequestParams(params, func(p ModelUsageParams) error {
			return checkFrameStrings(p.AfterID, p.Purpose, p.ProviderID, p.ModelID, p.WorkspaceID, p.DateFrom, p.DateTo)
		})
	case ProfileUsage:
		return checkTypedRequestParams(params, func(p ProfileUsageParams) error { return checkFrameStrings(p.AfterID) })
	case ListWorkflowRuns:
		return checkTypedRequestParams(params, func(p ListWorkflowRunsParams) error {
			return checkFrameStrings(p.Workspace, p.AfterID)
		})
	case ListWorkflowSessions:
		return checkTypedRequestParams(params, func(p ListWorkflowSessionsParams) error {
			return checkFrameStrings(p.View, p.AfterID)
		})
	case TurnDiff, RewindPreview, RewindApply, WorkflowGatePreview, WorkflowGateAnswer:
		return checkTypedRequestParams(params, func(p CheckpointParams) error { return checkCheckpointRequest(method, p) })
	case RootWorktreeBranches:
		return checkTypedRequestParams(params, func(p RootWorktreeBranchesParams) error { return checkFrameStrings(p.ProjectRoot) })
	case RootWorktreeCreate:
		return checkTypedRequestParams(params, func(p RootWorktreeCreateParams) error {
			return checkFrameStrings(p.ProjectRoot, p.ProjectToken, p.WorktreeID, p.BaseRef, p.BaseOID, p.Name)
		})
	case RootWorktreeDiff:
		return checkTypedRequestParams(params, func(p RootWorktreeDiffParams) error { return checkFrameStrings(p.WorktreeID, p.EntryID) })
	case RootWorktreeClean:
		return checkTypedRequestParams(params, func(p RootWorktreeCleanParams) error { return checkFrameStrings(p.WorktreeID) })
	case WorkspaceDiff:
		return checkTypedRequestParams(params, func(p WorkspaceDiffParams) error {
			return checkFrameStrings(p.Workspace, p.EntryID)
		})
	case WorkspaceGitSummary:
		return checkTypedRequestParams(params, func(p WorkspaceGitSummaryParams) error {
			return checkFrameStrings(p.Workspace)
		})
	case SteerTurn:
		return checkTypedRequestParams(params, func(p SteerTurnParams) error { return checkFrameStrings(p.Workspace, p.TreeID, p.RunID, p.Input) })
	case WithdrawSteer:
		return checkTypedRequestParams(params, func(p WithdrawSteerParams) error { return checkFrameStrings(p.Workspace, p.TreeID, p.RunID, p.SteerID) })
	case GetTurnSteers:
		return checkTypedRequestParams(params, func(p GetTurnSteersParams) error { return checkFrameStrings(p.Workspace, p.TreeID, p.RunID, p.SteerID) })
	case TurnUsage:
		return checkTypedRequestParams(params, func(p TurnUsageParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.RunID)
		})
	case RootTurns:
		return checkTypedRequestParams(params, func(p RootTurnsParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.RunID)
		})
	case RootTurnItems:
		return checkTypedRequestParams(params, func(p RootTurnItemsParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.RunID, p.Section)
		})
	case RootHistory:
		return checkTypedRequestParams(params, func(p RootHistoryParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.RunID)
		})
	case ReadSharedContext:
		return checkTypedRequestParams(params, func(p ReadSharedContextParams) error {
			if err := checkTurnOverrides(p.SystemPrompt, p.SubagentModel); err != nil {
				return err
			}
			if p.Target != nil {
				if err := checkFrameStrings(p.Target.Driver, p.Target.Model, p.Target.Action); err != nil {
					return err
				}
			}
			return checkFrameStrings(p.Workspace, p.TreeID, p.RunID, p.Path, p.Keyword, p.Cursor)
		})
	case UpdateSharedContext:
		return checkTypedRequestParams(params, func(p UpdateSharedContextParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.Ref, p.Op, p.Text)
		})
	case ReadTaskNotebook:
		return checkTypedRequestParams(params, func(p ReadTaskNotebookParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.Section)
		})
	case TaskHistory:
		return checkTypedRequestParams(params, func(p TaskHistoryParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.TaskID)
		})
	case HistoryInputRead:
		return checkTypedRequestParams(params, func(p HistoryInputReadParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.RunID, p.TaskID)
		})
	case methodStatus, methodCancelRun, GetTurnHandoff:
		return checkTypedRequestParams(params, func(p RunParams) error {
			return checkFrameStrings(p.TreeID, p.RunID)
		})
	case CancelTask:
		return checkTypedRequestParams(params, func(p CancelTaskParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.RunID, p.TaskID)
		})
	case RenameRoot:
		return checkTypedRequestParams(params, func(p RenameRootParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.Title)
		})
	case SetRootArchived:
		return checkTypedRequestParams(params, func(p SetRootArchivedParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID)
		})
	case SetRootPinned:
		return checkTypedRequestParams(params, func(p SetRootPinnedParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID)
		})
	case ResolveRootRun:
		return checkTypedRequestParams(params, func(p ResolveRootRunParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID, p.State)
		})
	case DeleteRoot:
		return checkTypedRequestParams(params, func(p DeleteRootParams) error {
			return checkFrameStrings(p.Workspace, p.TreeID)
		})
	case HandoffCapabilities:
		return checkTypedRequestParams(params, func(p HandoffCapabilitiesParams) error { return checkContinuityVersion(p.Version) })
	case ToolCallCapabilities:
		return checkTypedRequestParams(params, func(p ToolCallCapabilitiesParams) error { return checkToolCallVersion(p.Version) })
	case PrepareHandoff:
		return checkTypedRequestParams(params, func(p PrepareHandoffParams) error {
			if err := checkTurnOverrides(p.SystemPrompt, p.SubagentModel); err != nil {
				return err
			}
			for _, value := range []*string{p.Provider, p.Mode, p.Effort, p.Body} {
				if value != nil && !utf8.ValidString(*value) {
					return errFrameUTF8
				}
			}
			return checkFrameStrings(p.Workspace, p.TreeID, p.Driver, p.Model)
		})
	case TurnRules:
		return checkTypedRequestParams(params, func(p TurnRulesParams) error {
			if err := checkFrameStrings(p.TreeID, p.RunID); err != nil {
				return err
			}
			return checkTurnRulesParams(p)
		})
	case GetInteraction:
		return checkTypedRequestParams(params, func(p InteractionParams) error {
			if err := checkFrameStrings(p.TreeID, p.TaskID, p.Kind, p.ID); err != nil {
				return err
			}
			return checkTreeID(p.TreeID)
		})
	case methodStartTurn:
		return checkTypedRequestParams(params, func(p StartTurnParams) error {
			if err := checkTurnOverrides(p.SystemPrompt, p.SubagentModel); err != nil {
				return err
			}
			if err := p.ValidateTimeout(); err != nil {
				return err
			}
			for _, value := range []*string{p.SessionID, p.Driver, p.Provider, p.Model, p.Mode, p.Role, p.Effort} {
				if value != nil && !utf8.ValidString(*value) {
					return errFrameUTF8
				}
			}
			if p.Handoff != nil {
				if err := checkFrameStrings(p.Handoff.Body, p.Handoff.ConfirmationSHA256); err != nil {
					return err
				}
			}
			if r := p.ProfileRef; r != nil {
				if err := checkFrameStrings(string(r.Scope), r.ProfileID, r.Revision); err != nil {
					return err
				}
			}
			if p.Attachments != nil && !utf8.ValidString(p.Attachments[0].MediaID) {
				return errFrameUTF8
			}
			return checkFrameStrings(p.Workspace, p.Input)
		})
	case methodApproval:
		return checkTypedRequestParams(params, func(p ApprovalParams) error {
			return checkFrameStrings(p.TreeID, p.TaskID, p.ApprovalID, p.Decision)
		})
	case methodQuestion:
		return checkTypedRequestParams(params, func(p QuestionParams) error {
			if err := checkFrameStrings(p.TreeID, p.TaskID, p.QuestionID, p.Answer); err != nil {
				return err
			}
			for _, a := range p.Answers {
				if err := checkFrameStrings(a.Key, a.Answer); err != nil {
					return err
				}
			}
			if !p.valid() {
				return errQuestion
			}
			return nil
		})
	case methodSubscribe:
		return checkTypedRequestParams(params, func(p SubscribeParams) error {
			return checkFrameStrings(p.TreeID)
		})
	case methodUnsubscribe:
		return checkTypedRequestParams(params, func(p UnsubscribeParams) error {
			return checkFrameStrings(p.SubscriptionID)
		})
	default:
		return checkTypedRequestParams(params, func(p json.RawMessage) error {
			if !utf8.Valid(p) {
				return errFrameUTF8
			}
			return nil
		})
	}
}

func checkTypedRequestParams[T any](params any, check func(T) error) error {
	switch p := params.(type) {
	case T:
		return check(p)
	case *T:
		if p == nil {
			return fmt.Errorf("localipc: nil request params pointer of type %T", params)
		}
		return check(*p)
	default:
		return fmt.Errorf("localipc: unsupported request params type %T", params)
	}
}

func checkResultValue(value any) error {
	switch v := value.(type) {
	case MediaUploadBeginResult:
		return checkFrameStrings(v.UploadID)
	case *MediaUploadBeginResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case MediaUploadChunkResult:
		return nil
	case *MediaUploadChunkResult:
		if v != nil {
			return nil
		}
	case MediaUploadCommitResult:
		return checkFrameStrings(v.MediaID, v.MIME, v.SHA256, v.UploadID)
	case *MediaUploadCommitResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case MediaUploadResult:
		return checkFrameStrings(v.MediaID, v.MIME, v.SHA256)
	case *MediaUploadResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case MediaStatResult:
		return checkFrameStrings(v.WorkspaceKey, v.TreeID, v.State, v.MediaID, v.MIME, v.SHA256)
	case *MediaStatResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case MediaReadResult:
		if len(v.Data) > MaxMediaReadBytes {
			return errMediaResult
		}
		return checkFrameStrings(v.MediaID, v.MIME, v.SHA256)
	case *MediaReadResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case MediaExportResult:
		return checkFrameStrings(v.MediaID, v.SHA256)
	case *MediaExportResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case LogsQueryResult:
		if gap := v.LogsPage.Gap; gap != nil {
			return checkFrameStrings(gap.Code)
		}
		return nil
	case *LogsQueryResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case LogsSubscribeResult:
		return checkFrameStrings(v.LogsSubscription.SubscriptionID)
	case *LogsSubscribeResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ProviderProbeResult:
		r := v.ProviderProbe
		return checkFrameStrings(r.ProviderID, r.SavedRevision, r.CheckedAt)
	case *ProviderProbeResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ProviderModelsDiscoverResult:
		r := v.ProviderModelsDiscover
		if err := checkFrameStrings(r.IDs...); err != nil {
			return err
		}
		return checkFrameStrings(r.ProviderID, r.SavedRevision, r.CheckedAt, r.State, r.Reason)
	case *ProviderModelsDiscoverResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case PresetModelsDiscoverResult:
		r := v.PresetModelsDiscover
		if err := checkFrameStrings(r.IDs...); err != nil {
			return err
		}
		return checkFrameStrings(r.PresetID, r.CheckedAt, r.State, r.Reason)
	case *PresetModelsDiscoverResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ModelMetadataRefreshResult:
		r := v.ModelMetadataRefresh
		return checkFrameStrings(r.CheckedAt, r.Cache, r.EffectiveFor, r.Reason)
	case *ModelMetadataRefreshResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case OfficialCLICheckResult:
		r := v.OfficialCLICheck
		return checkFrameStrings(r.ProviderID, r.SavedRevision, r.CheckedAt, r.Product, r.VerifiedVersion,
			r.Compatibility, r.Local.State, r.Local.Version, r.Local.SHA256, r.Local.Verification, r.Upstream.State, r.Upstream.Version, r.Upstream.Reason)
	case *OfficialCLICheckResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case OfficialQuotaReadResult:
		if !v.OfficialQuotaRead.Valid() {
			return errInspectionResult
		}
		return nil
	case OfficialAccountReadResult:
		if !v.OfficialAccountRead.Valid() {
			return errInspectionResult
		}
		return nil
	case OfficialCLIUpdatePreviewResult:
		if !v.OfficialCLIUpdatePreview.Valid(false) {
			return errInspectionResult
		}
		return nil
	case OfficialCLIUpdateApplyResult:
		if !v.OfficialCLIUpdateApply.Valid(true) {
			return errInspectionResult
		}
		return nil
	case *OfficialQuotaReadResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *OfficialAccountReadResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *OfficialCLIUpdatePreviewResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *OfficialCLIUpdateApplyResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case OfficialSetupCheckResult:
		r := v.OfficialSetupCheck
		return checkFrameStrings(r.Product, r.CheckedAt, r.Local.State, r.Local.Version, r.Local.SHA256, r.Local.Verification, r.VerifiedVersion, r.Policy)
	case *OfficialSetupCheckResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ACPInspectResult:
		if !v.ACPInspect.Valid() {
			return errInspectionResult
		}
		return nil
	case *ACPInspectResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case OfficialModelsDiscoverResult:
		if !v.OfficialModelsDiscover.Valid() {
			return errInspectionResult
		}
		return nil
	case *OfficialModelsDiscoverResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ModelRuleGetResult:
		return checkFrameStrings(v.Rule.Model, v.Rule.Driver, v.Rule.Text)
	case ModelRulePreviewResult, ModelRuleSaveResult:
		return nil
	case ConfigGetResult:
		return checkFrameStrings(v.Config.Roles...)
	case ConfigCatalogResult, ConfigWriteResult:
		return nil // The complete typed payload is checked by decodeConfigResult.
	case *ConfigCatalogResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *ConfigGetResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *ConfigWriteResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ProfilesListResult:
		return v.validate()
	case *ProfilesListResult:
		if v != nil {
			return v.validate()
		}
	case ProfileGetResult, ProfileWriteResult:
		return nil // ProfileV1 checks its own text. The wire decoder verifies the revision and receipt.
	case *ProfileGetResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *ProfileWriteResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ProfilePreflightResult:
		return v.validate()
	case *ProfilePreflightResult:
		if v != nil {
			return v.validate()
		}
	case WorkflowsListResult:
		return v.validate()
	case *WorkflowsListResult:
		if v != nil {
			return v.validate()
		}
	case WorkflowGetResult, WorkflowWriteResult, WorkflowPreflightResult, WorkflowViewResult, WorkflowSubscribeResult:
		return nil // The strict workflow codec validates the complete result.
	case *WorkflowViewResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *WorkflowSubscribeResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *WorkflowGetResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *WorkflowWriteResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case *WorkflowPreflightResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case Empty:
		return nil
	case *Empty:
		if v != nil {
			return nil
		}
	case StatusResult:
		return checkFrameStrings(v.State)
	case *StatusResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case StartTurnResult:
		return checkFrameStrings(v.TreeID, v.RunID)
	case *StartTurnResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case GetCommandReceiptResult:
		return v.CommandReceipt.validate()
	case *GetCommandReceiptResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case LatestRootResult:
		return checkFrameStrings(v.RootID)
	case *LatestRootResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case RootViewResult:
		return v.RootView.validate()
	case *RootViewResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ListRootsResult:
		return v.validate()
	case *ListRootsResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ListWorkspacesResult:
		return v.validate()
	case *ListWorkspacesResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ListSessionsResult:
		return v.validate()
	case *ListSessionsResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ModelUsagePage, UsagePage, WorkflowRunsPage:
		return nil // The strict execution index codec validates the complete result.
	case *ModelUsagePage:
		if v != nil {
			return checkResultValue(*v)
		}
	case *UsagePage:
		if v != nil {
			return checkResultValue(*v)
		}
	case *WorkflowRunsPage:
		if v != nil {
			return checkResultValue(*v)
		}
	case WorkflowSessionsPage:
		return v.validate()
	case *WorkflowSessionsPage:
		if v != nil {
			return checkResultValue(*v)
		}
	case CheckpointResult:
		if v.Checkpoint.Text != nil {
			return checkFrameStrings(*v.Checkpoint.Text)
		}
		return nil
	case RootWorktreeBranchesResult:
		p := v.Listing
		for _, b := range p.Branches {
			if err := checkFrameStrings(b.Ref, b.OID); err != nil {
				return err
			}
		}
		return checkFrameStrings(p.ProjectRoot, p.ProjectID, p.ProjectToken, p.HeadRef, p.HeadOID, p.DefaultRef)
	case RootWorktreeCreateResult:
		return checkFrameStrings(v.Created.WorktreeID, v.Created.Workspace, v.Created.Branch)
	case RootWorktreeDiffResult:
		return (WorkspaceDiffPage{Staged: v.Diff.Entries, Unstaged: []DiffEntry{}, Untracked: []string{}, Preview: v.Diff.Preview}).validate()
	case RootWorktreeCleanResult:
		return checkFrameStrings(v.Cleaned.WorktreeID, v.Cleaned.WorktreeState)
	case WorkspaceDiffResult:
		return v.WorkspaceDiff.validate()
	case *WorkspaceDiffResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case WorkspaceGitSummaryResult:
		return v.WorkspaceGitSummary.validate()
	case *WorkspaceGitSummaryResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case SteerTurnResult:
		return v.validate()
	case *SteerTurnResult:
		if v != nil {
			return v.validate()
		}
	case TurnSteersResult:
		return v.validate()
	case *TurnSteersResult:
		if v != nil {
			return v.validate()
		}
	case TurnUsageResult:
		return v.TurnUsage.validate()
	case *TurnUsageResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case RootTurnsResult:
		return v.RootTurns.validate()
	case *RootTurnsResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case RootTurnItemsResult:
		return v.RootTurnItems.validate()
	case *RootTurnItemsResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case RootHistoryResult:
		return v.RootHistory.validate()
	case *RootHistoryResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ReadTaskNotebookResult:
		return v.TaskNotebook.validate()
	case *ReadTaskNotebookResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case TaskHistoryResult:
		return v.TaskHistory.validate()
	case *TaskHistoryResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case HistoryInputReadResult:
		return v.validate()
	case *HistoryInputReadResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case SubscribeResult:
		return checkFrameStrings(v.Mode)
	case *SubscribeResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case TurnRulesResult:
		for _, record := range v {
			if !utf8.Valid(record.Rules) {
				return errFrameUTF8
			}
			if err := checkFrameStrings(record.TaskID, record.State); err != nil {
				return err
			}
		}
		return nil
	case *TurnRulesResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case InteractionResult:
		return checkInteractionDetail(v.Interaction)
	case *InteractionResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ReadSharedContextResult:
		for _, item := range v.SharedContext.Items {
			if err := checkFrameStrings(item.Path, item.Excerpt); err != nil {
				return err
			}
		}
		return checkFrameStrings(v.SharedContext.NextCursor)
	case *ReadSharedContextResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case HandoffCapabilitiesResult:
		return checkContinuityVersion(v.Version)
	case *HandoffCapabilitiesResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case ToolCallCapabilitiesResult:
		return checkToolCallVersion(v.Version)
	case *ToolCallCapabilitiesResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case PrepareHandoffResult:
		if err := v.checkContinuity(); err != nil {
			return err
		}
		if v.Plan != nil && v.Plan.Import != nil {
			if err := checkFrameStrings(v.Plan.Import.Model); err != nil {
				return err
			}
		}
		if err := checkHandoffMetadata(v.HandoffMetadata); err != nil {
			return err
		}
		return checkFrameStrings(v.Body)
	case *PrepareHandoffResult:
		if v != nil {
			return checkResultValue(*v)
		}
	case TurnHandoffResult:
		if v.Handoff == nil {
			return nil
		}
		if v.Handoff.Import != nil {
			if err := checkFrameStrings(v.Handoff.Import.Model); err != nil {
				return err
			}
		}
		if err := checkHandoffMetadata(v.Handoff.HandoffMetadata); err != nil {
			return err
		}
		return checkHandoffSelection(v.Handoff.Effective.Selection)
	case *TurnHandoffResult:
		if v != nil {
			return checkResultValue(*v)
		}
	default:
		return fmt.Errorf("localipc: unsupported result value type %T", value)
	}
	return fmt.Errorf("localipc: nil result value pointer of type %T", value)
}

func framedPayload(payload []byte) []byte {
	frame := make([]byte, frameHeaderSize, frameHeaderSize+len(payload))
	binary.BigEndian.PutUint32(frame, uint32(len(payload)))
	return append(frame, payload...)
}

func partialFrameError(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) {
		return io.ErrUnexpectedEOF
	}
	return err
}

func validatePayload(payload []byte) error {
	if len(payload) == 0 || len(payload) > MaxPayloadBytes {
		return ErrFrameSize
	}
	return validateJSON(payload)
}

func validateJSON(payload []byte) error {
	// Validate the entire JSON value at once, including the nesting of any
	// opaque payload within its enclosing event and frame.
	if !utf8.Valid(payload) || !json.Valid(payload) {
		return errors.New("localipc: expected a single UTF-8 JSON value")
	}
	return nil
}

func decodeFrame(payload []byte) (Frame, error) {
	return decodeWireFrame(payload, strictParams)
}

func decodeServerFrame(payload []byte) (Frame, error) {
	return decodeWireFrame(payload, deferGatedParams)
}

func decodeLogsServerFrame(payload []byte) (Frame, error) {
	return decodeWireFrame(payload, deferAllParams)
}

func decodeWireFrame(payload []byte, mode requestParamsMode) (Frame, error) {
	if len(payload) == 0 || len(payload) > MaxHandoffStartPayloadBytes {
		return nil, ErrFrameSize
	}
	if err := validateJSON(payload); err != nil {
		return nil, err
	}
	fields, err := parseObject(payload)
	if err != nil {
		return nil, err
	}
	var kind string
	if err := fields.take("kind", &kind); err != nil {
		return nil, err
	}
	if len(payload) > MaxPayloadBytes && kind != "request" && kind != "result" {
		return nil, ErrFrameSize
	}
	frameBytes := len(payload) + frameHeaderSize
	switch kind {
	case FrameHello:
		return decodeHello(fields)
	case FrameHelloAck:
		return decodeHelloAck(fields)
	case FrameRequest:
		return decodeRequest(fields, mode, frameBytes)
	case FrameResult:
		return decodeResult(fields, frameBytes)
	case FrameError:
		return decodeError(fields, frameBytes)
	case "log_entry", "log_gap":
		if frameBytes > LogsFrameBytes {
			return nil, ErrFrameSize
		}
		return decodeLogFrame(kind, fields)
	case FrameSnapshot:
		return decodeSnapshot(fields)
	case FrameWorkflowDelta:
		if frameBytes > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		return decodeWorkflowDelta(fields)
	case FrameEventsBatch:
		return decodeEventsBatch(fields, frameBytes)
	case FrameDesktopUpdateExitIfIdle:
		var exit DesktopUpdateExitIfIdle
		if err := fields.decode(map[string]any{"instance_id": &exit.InstanceID}, nil); err != nil {
			return nil, err
		}
		if err := checkInstanceID(exit.InstanceID); err != nil {
			return nil, err
		}
		return exit, nil
	case FrameSubscribeApplied:
		var ack SubscribeApplied
		err := fields.decode(map[string]any{"subscription_id": &ack.SubscriptionID, "seq": (*wireSequence)(&ack.Seq)}, nil)
		if err != nil || !validRequestID(ack.SubscriptionID) || ack.Seq <= 0 {
			// Invalid one-way acknowledgements cannot affect another stream.
			if mode == deferGatedParams {
				return SubscribeApplied{}, nil
			}
			return nil, errors.New("localipc: invalid subscribe_applied")
		}
		return ack, nil
	case FrameEvent:
		frame, err := decodeEvent(fields)
		if event, ok := frame.(Event); ok && event.Event.Candidate != nil && frameBytes+maxRequestID-len(event.SubscriptionID) > MaxPayloadBytes {
			return nil, ErrFrameSize
		}
		return frame, err
	default:
		return nil, fmt.Errorf("localipc: unknown frame kind %q", kind)
	}
}

type object map[string]json.RawMessage

func parseObject(raw []byte) (object, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('{') {
		return nil, errors.New("localipc: expected JSON object")
	}
	fields := make(object)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key := token.(string)
		if _, exists := fields[key]; exists {
			return nil, fmt.Errorf("localipc: duplicate field %q", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("localipc: field %q: %w", key, err)
		}
		fields[key] = value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("localipc: trailing data after JSON object")
	}
	return fields, nil
}

func (o object) take(key string, target any) error {
	raw, ok := o[key]
	if !ok {
		return fmt.Errorf("localipc: missing field %q", key)
	}
	delete(o, key)
	return decodeField(key, raw, target)
}

// Only terminal history and events accept a runtime reason. Task startup
// failures are decoded like other ordinary diagnostics.
func (o object) takeTurnFailure(dst **providerapi.Failure, root bool) error {
	if o["failure"] == nil {
		return nil
	}
	if o.take("failure", dst) != nil || (*dst).Check != "" || !root && (*dst).RuntimeReason == "workflow_supervision" {
		return errors.New("localipc: invalid turn failure")
	}
	return nil
}

func (o object) decode(required, optional map[string]any) error {
	for key, target := range required {
		if err := o.take(key, target); err != nil {
			return err
		}
	}
	for key, raw := range o {
		target, ok := optional[key]
		if !ok {
			return fmt.Errorf("localipc: unknown field %q", key)
		}
		if err := decodeField(key, raw, target); err != nil {
			return err
		}
		// Specialized envelopes consume their own failure first.
		if f, ok := target.(**providerapi.Failure); ok && ((*f).Check != "" || (*f).RuntimeReason != "") {
			return errors.New("localipc: unexpected failure detail")
		}
	}
	return nil
}

func decodeField(key string, raw json.RawMessage, target any) error {
	if bytes.Equal(raw, []byte("null")) {
		return fmt.Errorf("localipc: null field %q", key)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("localipc: field %q: %w", key, err)
	}
	return nil
}

// wireSequence uses int64 in Go and accepts only canonical unsigned decimal
// strings on the wire. Outbound fields use the json ",string" option.
type wireSequence int64

func (s *wireSequence) UnmarshalJSON(raw []byte) error {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	if len(value) == 0 || (len(value) > 1 && value[0] == '0') {
		return errors.New("expected canonical decimal sequence")
	}
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return errors.New("expected unsigned decimal sequence")
		}
	}
	seq, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return err
	}
	*s = wireSequence(seq)
	return nil
}

// IDs use 1–64 ASCII bytes from [A-Za-z0-9_.:-]. They fit unescaped on the wire.
func validRequestID(id string) bool {
	if len(id) == 0 || len(id) > maxRequestID {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			c >= '0' && c <= '9' || c == '_' || c == '.' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

func validTimestamp(at string) bool {
	if !timePattern.MatchString(at) {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, at)
	return err == nil
}
