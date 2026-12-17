pub(crate) mod logs;
#[cfg(test)]
mod tests;
pub(crate) mod types;

use std::collections::{HashMap, HashSet};
use std::fmt;
use std::time::Duration;

use serde::de::{self, DeserializeOwned, MapAccess, SeqAccess, Visitor};
use serde::{Deserialize, Deserializer, Serialize};
use serde_json::value::RawValue;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::time::timeout;

use types::*;

pub(crate) const MAX_PAYLOAD: usize = 1 << 20;
pub(crate) const MAX_HANDOFF_BODY: usize = 5 << 20;
const MAX_PREVIEW_PAYLOAD: usize = MAX_PAYLOAD + 6 * MAX_HANDOFF_BODY;
pub(crate) const MAX_RECEIPT: usize = 1 << 10; // Includes the four-byte length header.
pub(crate) const FRAME_TIMEOUT: Duration = Duration::from_secs(5);
const MAJOR: u32 = 1;
const MINOR: u32 = 7;

// Reserve space for the longest request ID, including on received errors.
pub(crate) fn fits_longest_id(frame_size: usize, id: &RequestId) -> bool {
    frame_size + 64 - id.as_str().len() <= MAX_PAYLOAD
}

pub(crate) enum Frame {
    Hello,
    HelloAck(Ack),
    Request,
    Result(RequestId, Box<Reply>),
    Error(BridgeError),
    Event(RequestId, CoreId, TreeEvent),
    Snapshot(RequestId, TreeSnapshot),
    WorkflowDelta(RequestId, WorkflowDelta),
    WorkflowGap(RequestId),
}

impl Frame {
    pub(crate) fn check_session_status(&self, ack: &Negotiated) -> BridgeResult<()> {
        if let Self::Result(_, reply) = self
            && let Reply::ListSessions(page) = reply.as_ref()
        {
            let granted = ack.supports(Capability::SessionAgentStatus);
            if !ack.supports(Capability::WorkspaceIndex)
                || page
                    .sessions
                    .iter()
                    .any(|row| row.agent.is_some() != granted)
            {
                return Err(BridgeError::protocol("session status capability mismatch"));
            }
        }
        Ok(())
    }

    pub(crate) fn check_shared_context(&self, ack: &Negotiated) -> BridgeResult<()> {
        if let Self::Result(_, reply) = self {
            let shared = match reply.as_ref() {
                Reply::SharedContext(_) => true,
                Reply::PrepareHandoff(v) => v.plan.is_some(),
                Reply::TurnHandoff(Some(v)) => v.reason.is_some() || v.import.is_some(),
                _ => false,
            };
            if shared && !ack.supports_shared_context() {
                return Err(BridgeError::protocol("shared context capability mismatch"));
            }
        }
        Ok(())
    }

    pub(crate) fn check_steering(&self, ack: &Negotiated) -> BridgeResult<()> {
        if ack.supports(Capability::TurnSteering) {
            return Ok(());
        }
        let restricted = match self {
            Self::Result(_, reply) => match reply.as_ref() {
                Reply::SteerTurn(_) | Reply::TurnSteers(_) => true,
                Reply::RootHistory(page) => page
                    .records
                    .iter()
                    .any(|row| row.steer_id.is_some() || row.steered.is_some()),
                Reply::TaskHistory(page) => page
                    .records
                    .iter()
                    .any(|row| row.steer_id.is_some() || row.steered.is_some()),
                _ => false,
            },
            _ => false,
        };
        if restricted {
            return Err(BridgeError::protocol("steering capability mismatch"));
        }
        Ok(())
    }

    // Validate against this pipe's ACK before routing, including late frames
    // whose request or subscription has already been retired.
    pub(crate) fn check_candidates(&self, ack: &Negotiated) -> BridgeResult<()> {
        use Capability::*;
        let allowed = ack.supports(ProfileModelCandidates);
        let valid = match self {
            Self::Event(_, _, event) => {
                let stream = allowed && ack.supports(Tree);
                (stream || event.candidate.is_none())
                    && (!stream || event.event_type != "candidate.switched" || event.candidate.is_some())
            }
            Self::Result(_, reply) => match reply.as_ref() {
                Reply::RootHistory(page) => allowed && ack.supports(RootHistory)
                    || page.records.iter().all(|r| r.candidate.is_none()),
                Reply::TaskHistory(page) => allowed && ack.supports(TaskHistory)
                    || page.records.iter().all(|r| r.candidate.is_none()),
                _ => true,
            },
            _ => true,
        };
        if !valid {
            return Err(BridgeError::protocol("candidate capability mismatch"));
        }
        Ok(())
    }
}

pub(crate) struct Ack {
    major: u32,
    minor: u32,
    instance_id: CoreId,
    capabilities: Vec<String>,
}

#[derive(Debug)]
pub(crate) enum Reply {
    Empty,
    ListRoots(ListRootsResult),
    ListWorkspaces(ListWorkspacesResult),
    ListSessions(ListSessionsResult),
    ProfileUsage(UsagePage),
    ModelUsage(ModelUsagePage),
    ListWorkflowRuns(WorkflowRunsPage),
    WorkspaceDiff(WorkspaceDiffPage),
    WorkspaceGitSummary(WorkspaceGitSummaryPage),
    RootView(RootView),
    RootHistory(RootHistoryPage),
    TaskHistory(TaskHistoryPage),
    HistoryInputRead(HistoryInputReadResult),
    ConfigCatalog(CatalogPage),
    ConfigGet(Box<ConfigView>),
    ModelRuleGet(ModelRuleView),
    ModelRulePreview(ModelRuleSummary),
    ModelRuleSave(ModelRuleReceipt),
    ConfigWrite(ConfigWriteReceipt),
    ProviderProbe(ProviderProbeReport),
    ProviderModelsDiscover(ProviderModelsDiscoverReport),
    PresetModelsDiscover(PresetModelsDiscoverReport),
    ModelMetadataRefresh(ModelMetadataRefreshReport),
    OfficialCliCheck(OfficialCliCheckReport),
    OfficialAccountRead(OfficialAccountReport),
    OfficialQuotaRead(OfficialQuotaReport),
    OfficialCliUpdatePreview(OfficialCliUpdateReport),
    OfficialCliUpdateApply(OfficialCliUpdateReport),
    OfficialSetupCheck(OfficialSetupCheckReport),
    AcpInspect(AcpInspectReport),
    OfficialModelsDiscover(OfficialModelsDiscoverReport),
    ProfilesList(ProfilesListResult),
    ProfileGet(Box<ProfileGetResult>),
    ProfileWrite(ProfileWriteReceipt),
    ProfilePreflight(ProfilePreflightResult),
    WorkflowsList(WorkflowsListResult),
    WorkflowGet(Box<WorkflowGetResult>),
    WorkflowWrite(WorkflowWriteReceipt),
    WorkflowPreflight(WorkflowPreflightResult),
    WorkflowView(WorkflowPage),
    WorkflowSubscribe(WorkflowSubscription),
    MediaUpload(MediaUploadResult),
    MediaUploadBegin(MediaUploadBeginResult),
    MediaUploadChunk(MediaUploadChunkResult),
    MediaUploadCommit(MediaUploadCommitResult),
    MediaStat(MediaStatResult),
    MediaRead(MediaReadResult),
    MediaExport(MediaExportResult),
    StartTurn(StartTurnResult),
    SteerTurn(SteerTurnResult),
    TurnSteers(TurnSteersResult),
    Subscribe(SubscriptionBoundary),
    Interaction(InteractionDetail),
    SharedContext(SharedContextPage),
    PrepareHandoff(PreparedHandoff),
    TurnHandoff(Option<TurnHandoff>),
}

impl Reply {
    pub(crate) fn contains_local_command(&self) -> bool {
        matches!(self, Self::ConfigGet(view) if view.provider.as_ref().is_some_and(ProviderView::local_command))
    }

    pub(crate) fn contains_turn_effort(&self) -> bool {
        match self {
            Self::RootView(view) => view.effort.is_some() || view.effort_locked.is_some(),
            Self::ConfigCatalog(page) => page.items.iter().any(|item| item.efforts.is_some()),
            Self::ConfigGet(view) => view.provider.as_ref().is_some_and(|p| {
                p.supported_efforts.is_some() || p.local_command() && p.model_efforts.is_some()
            }),
            _ => false,
        }
    }

    pub(crate) fn contains_model_fallback(&self) -> bool {
        match self {
            Self::RootHistory(page) => page
                .records
                .iter()
                .any(|r| matches!(r.record_type, HistoryRecordType::ModelFallback)),
            Self::TaskHistory(page) => page
                .records
                .iter()
                .any(|r| r.record_type == TaskHistoryRecordType::ModelFallback),
            _ => false,
        }
    }

    pub(crate) fn contains_video(&self) -> bool {
        match self {
            Self::MediaStat(stat) => stat.mime.video(),
            Self::MediaRead(part) => part.mime.video(),
            Self::Interaction(detail) => detail
                .media
                .as_ref()
                .is_some_and(|refs| refs.iter().any(|r| r.mime.video())),
            _ => false,
        }
    }
}

#[derive(Debug, Serialize)]
#[serde(tag = "method", content = "params", rename_all = "snake_case")]
pub(crate) enum Command {
    ListRoots(ListRootsParams),
    ListWorkspaces(ListWorkspacesParams),
    ListSessions(ListSessionsParams),
    ProfileUsage(ProfileUsageParams),
    ModelUsage(ModelUsageParams),
    ListWorkflowRuns(ListWorkflowRunsParams),
    WorkspaceDiff(WorkspaceDiffParams),
    WorkspaceGitSummary(WorkspaceGitSummaryParams),
    RenameRoot(RenameRootParams),
    DeleteRoot(DeleteRootParams),
    RootView(RootViewParams),
    RootHistory(RootHistoryParams),
    TaskHistory(TaskHistoryParams),
    HistoryInputRead(HistoryInputReadParams),
    ConfigCatalog(ConfigCatalogParams),
    ConfigGet(ConfigGetParams),
    ModelRuleGet(ModelRuleTarget),
    ModelRulePreview(ModelRuleDraft),
    ModelRuleSave(ModelRuleSaveParams),
    ConfigInit(Box<ConfigInitParams>),
    ConfigApply(ConfigApplyParams),
    CredentialSet(CredentialSetParams),
    CredentialDelete(CredentialDeleteParams),
    ProviderProbe(ProviderProbeParams),
    ProviderModelsDiscover(ProviderModelsDiscoverParams),
    PresetModelsDiscover(PresetModelsDiscoverParams),
    ModelMetadataRefresh(ModelMetadataRefreshParams),
    OfficialCliCheck(OfficialCliCheckParams),
    OfficialAccountRead(OfficialAccountReadParams),
    OfficialQuotaRead(OfficialQuotaReadParams),
    OfficialCliUpdatePreview(OfficialCliUpdatePreviewParams),
    OfficialCliUpdateApply(OfficialCliUpdateApplyParams),
    OfficialSetupCheck(OfficialSetupCheckParams),
    AcpInspect(AcpInspectParams),
    OfficialModelsDiscover(OfficialModelsDiscoverParams),
    ProfilesList(ProfilesListParams),
    ProfileGet(ProfileGetParams),
    ProfileSave(Box<ProfileSaveParams>),
    ProfileArchive(ProfileArchiveParams),
    ProfileDelete(ProfileDeleteParams),
    ProfilePreflight(ProfilePreflightParams),
    WorkflowsList(WorkflowsListParams),
    WorkflowGet(WorkflowGetParams),
    WorkflowSave(Box<WorkflowSaveParams>),
    WorkflowArchive(WorkflowArchiveParams),
    WorkflowDelete(WorkflowDeleteParams),
    WorkflowPreflight(WorkflowPreflightParams),
    WorkflowStart(WorkflowStartParams),
    WorkflowView(WorkflowViewParams),
    WorkflowSubscribe(WorkflowSubscribeParams),
    WorkflowDecide(WorkflowDecideParams),
    WorkflowResolveRun(WorkflowResolveRunParams),
    MediaUpload(MediaUploadParams),
    MediaUploadBegin(MediaUploadBeginParams),
    MediaUploadChunk(MediaUploadChunkParams),
    MediaUploadCommit(MediaUploadCommitParams),
    MediaStat(MediaStatParams),
    MediaRead(MediaReadParams),
    MediaExport(MediaExportParams),
    StartTurn(StartTurnParams),
    SteerTurn(SteerTurnParams),
    WithdrawSteer(WithdrawSteerParams),
    GetTurnSteers(GetTurnSteersParams),
    CancelRun(RunParams),
    CancelTask(CancelTaskParams),
    Subscribe(SubscribeParams),
    Unsubscribe(UnsubscribeParams),
    GetInteraction(InteractionParams),
    AnswerApproval(ApprovalParams),
    AnswerQuestion(QuestionParams),
    ReadSharedContext(ReadSharedContextParams),
    UpdateSharedContext(UpdateSharedContextParams),
    PrepareHandoff(PrepareHandoffParams),
    GetTurnHandoff(RunParams),
}

impl Command {
    pub(crate) fn method(&self) -> &'static str {
        match self {
            Self::ListRoots(_) => "list_roots",
            Self::ListWorkspaces(_) => "list_workspaces",
            Self::ListSessions(_) => "list_sessions",
            Self::ProfileUsage(_) => Capability::ProfileUsage.name(),
            Self::ModelUsage(_) => Capability::ModelUsage.name(),
            Self::ListWorkflowRuns(_) => Capability::ListWorkflowRuns.name(),
            Self::WorkspaceDiff(_) => Capability::WorkspaceDiff.name(),
            Self::WorkspaceGitSummary(_) => Capability::WorkspaceGitSummary.name(),
            Self::RenameRoot(_) => "rename_root",
            Self::DeleteRoot(_) => "delete_root",
            Self::RootView(_) => "root_view",
            Self::RootHistory(_) => "root_history",
            Self::TaskHistory(_) => "task_history",
            Self::HistoryInputRead(_) => "history_input_read",
            Self::ConfigCatalog(_) => "config_catalog",
            Self::ConfigGet(_) => "config_get",
            Self::ModelRuleGet(_) => "model_rule_get",
            Self::ModelRulePreview(_) => "model_rule_preview",
            Self::ModelRuleSave(_) => "model_rule_save",
            Self::ConfigInit(_) => "config_init",
            Self::ConfigApply(_) => "config_apply",
            Self::CredentialSet(_) => "credential_set",
            Self::CredentialDelete(_) => "credential_delete",
            Self::ProviderProbe(_) => Capability::ProviderProbe.name(),
            Self::ProviderModelsDiscover(_) => Capability::ProviderModelsDiscover.name(),
            Self::PresetModelsDiscover(_) => Capability::PresetModelsDiscover.name(),
            Self::ModelMetadataRefresh(_) => Capability::ModelMetadataRefresh.name(),
            Self::OfficialCliCheck(_) => Capability::OfficialCliCheck.name(),
            Self::OfficialAccountRead(_) => Capability::OfficialAccountRead.name(),
            Self::OfficialQuotaRead(_) => Capability::OfficialQuotaRead.name(),
            Self::OfficialCliUpdatePreview(_) => Capability::OfficialCliUpdatePreview.name(),
            Self::OfficialCliUpdateApply(_) => Capability::OfficialCliUpdateApply.name(),
            Self::OfficialSetupCheck(_) => Capability::OfficialSetupCheck.name(),
            Self::AcpInspect(_) => Capability::AcpInspect.name(),
            Self::OfficialModelsDiscover(_) => Capability::OfficialModelsDiscover.name(),
            Self::ProfilesList(_) => "profiles_list",
            Self::ProfileGet(_) => "profile_get",
            Self::ProfileSave(_) => "profile_save",
            Self::ProfileArchive(_) => "profile_archive",
            Self::ProfileDelete(_) => "profile_delete",
            Self::ProfilePreflight(_) => "profile_preflight",
            Self::WorkflowsList(_) => "workflows_list",
            Self::WorkflowGet(_) => "workflow_get",
            Self::WorkflowSave(_) => "workflow_save",
            Self::WorkflowArchive(_) => "workflow_archive",
            Self::WorkflowDelete(_) => "workflow_delete",
            Self::WorkflowPreflight(_) => "workflow_preflight",
            Self::WorkflowStart(_) => "workflow_start",
            Self::WorkflowView(_) => "workflow_view",
            Self::WorkflowSubscribe(_) => "workflow_subscribe",
            Self::WorkflowDecide(_) => "workflow_decide",
            Self::WorkflowResolveRun(_) => "workflow_resolve_run",
            Self::MediaUpload(_) => "media_upload",
            Self::MediaUploadBegin(_) => "media_upload_begin",
            Self::MediaUploadChunk(_) => "media_upload_chunk",
            Self::MediaUploadCommit(_) => "media_upload_commit",
            Self::MediaStat(_) => "media_stat",
            Self::MediaRead(_) => "media_read",
            Self::MediaExport(_) => "media_export",
            Self::StartTurn(_) => "start_turn",
            Self::SteerTurn(_) => "steer_turn",
            Self::WithdrawSteer(_) => "withdraw_steer",
            Self::GetTurnSteers(_) => "get_turn_steers",
            Self::CancelRun(_) => "cancel_run",
            Self::CancelTask(_) => "cancel_task",
            Self::Subscribe(_) => "subscribe",
            Self::Unsubscribe(_) => "unsubscribe",
            Self::GetInteraction(_) => "get_interaction",
            Self::AnswerApproval(_) => "answer_approval",
            Self::AnswerQuestion(_) => "answer_question",
            Self::ReadSharedContext(_) => "read_shared_context",
            Self::UpdateSharedContext(_) => "update_shared_context",
            Self::PrepareHandoff(_) => "prepare_handoff",
            Self::GetTurnHandoff(_) => "get_turn_handoff",
        }
    }

    pub(crate) fn is_profile_start(&self) -> bool {
        matches!(self, Self::StartTurn(params) if params.profile_ref.is_some())
    }

    pub(crate) fn may_use_video(&self) -> bool {
        match self {
            Self::StartTurn(p) => {
                p.attachments.is_some() || p.session_id.is_some() && p.handoff.is_none()
            }
            Self::WorkflowStart(p) => p.seed_attachment.is_some(),
            _ => false,
        }
    }

    pub(crate) fn is_reserved_start(&self, ack: &Negotiated) -> bool {
        matches!(self, Self::StartTurn(p) if p.profile_ref.is_some() || p.attachments.is_some()
            || ack.supports_shared_context() || p.handoff.as_ref().is_some_and(|h| h.context.is_some())
            || ack.supports(Capability::MediaOutput) || ack.supports_video_input() && self.may_use_video())
    }

    pub(crate) fn chunked_upload(&self) -> Option<Capability> {
        let image = match self {
            Self::MediaUploadBegin(p) => !p.mime.video(),
            Self::MediaUploadChunk(p) => p.mime.is_some(),
            Self::MediaUploadCommit(p) => p.mime.is_some(),
            _ => return None,
        };
        Some(if image { Capability::MediaImageChunked } else { Capability::MediaVideoInput })
    }

    pub(crate) fn is_workflow(&self) -> bool {
        matches!(
            self,
            Self::WorkflowsList(_) | Self::WorkflowGet(_) | Self::WorkflowPreflight(_)
        ) || self.is_workflow_write()
    }

    pub(crate) fn is_workflow_write(&self) -> bool {
        matches!(
            self,
            Self::WorkflowSave(_) | Self::WorkflowArchive(_) | Self::WorkflowDelete(_)
        )
    }

    pub(crate) fn is_workflow_control(&self) -> bool {
        matches!(self, Self::WorkflowDecide(_) | Self::WorkflowResolveRun(_))
    }

    pub(crate) fn require_capabilities(&self, ack: &Negotiated) -> BridgeResult<()> {
        use Capability::*;
        let local_command = match self {
            Self::ConfigInit(p) => p.provider.fields.uses_local_command(),
            Self::ConfigApply(p) => p.ops.iter().any(|op| {
                matches!(op, ConfigOperation::PutProvider { fields, .. } if fields.uses_local_command())
            }),
            _ => false,
        };
        if local_command && !ack.supports_local_command() {
            return Err(BridgeError::local("unsupported_command", "local ACP unavailable"));
        }
        let effort = match self {
            Self::ConfigInit(p) => p.provider.fields.uses_turn_effort(),
            Self::ConfigApply(p) => p.ops.iter().any(|op| {
                matches!(op, ConfigOperation::PutProvider { fields, .. } if fields.uses_turn_effort())
            }),
            Self::PrepareHandoff(p) => p.effort.is_some(),
            Self::StartTurn(p) => p.effort.is_some(),
            _ => false,
        };
        if effort && !ack.supports(TurnEffort) {
            return Err(BridgeError::local("unsupported_command", "turn_effort required"));
        }
        let local_efforts = ack.supports_local_command() && ack.supports(TurnEffort);
        let official_auth = match self {
            Self::ConfigInit(p) => p.provider.fields.uses_official_auth(),
            Self::ConfigApply(p) => p.ops.iter().any(|op| {
                matches!(op, ConfigOperation::PutProvider { fields, .. } if fields.uses_official_auth())
            }),
            Self::ProfileSave(p) => p.profile.uses_antigravity(),
            Self::ReadSharedContext(p) => p.target.as_ref().is_some_and(|t| t.driver == "antigravity"),
            Self::PrepareHandoff(p) => p.driver == "antigravity",
            Self::StartTurn(p) => p.driver.as_deref() == Some("antigravity"),
            _ => false,
        };
        if official_auth && !ack.supports(OfficialLocalAuth) {
            return Err(BridgeError::local(
                "unsupported_command",
                "official_local_auth required",
            ));
        }
        if let Some(required) = self.chunked_upload()
            && !(ack.supports(MediaAttachments) && ack.supports(required) && ack.minor >= 7)
        {
            return Err(BridgeError::local("unsupported_command", "chunked upload unavailable"));
        }
        // Attachment permission is additive to the selected start path.
        let attachment = match self {
            Self::MediaUpload(_) | Self::MediaStat(_) => true,
            Self::StartTurn(p) => p.attachments.is_some(),
            Self::WorkflowStart(p) => p.seed_attachment.is_some(),
            _ => false,
        };
        if attachment && !ack.supports(MediaAttachments) {
            return Err(BridgeError::local(
                "unsupported_command",
                "media_attachments required",
            ));
        }
        if matches!(self, Self::WorkflowStart(p) if p.requires_image_output)
            && !ack.supports(MediaOutput)
        {
            return Err(BridgeError::local(
                "unsupported_command",
                "media_output required",
            ));
        }
        if matches!(self, Self::RootHistory(p) if p.include_media) && !ack.supports(MediaRead) {
            return Err(BridgeError::local(
                "unsupported_command",
                "media_read required",
            ));
        }
        let required: &[_] = match self {
            Self::MediaRead(_) => &[MediaRead],
            Self::MediaExport(_) => &[MediaExport],
            Self::ListRoots(_) => &[ListRoots],
            Self::ListWorkspaces(_) | Self::ListSessions(_) => &[WorkspaceIndex],
            Self::ProfileUsage(_) => &[ProfileUsage, AgentProfilesRead],
            Self::ModelUsage(_) => &[ModelUsage],
            Self::ListWorkflowRuns(_) => &[ListWorkflowRuns, WorkspaceIndex, WorkflowsView],
            Self::WorkspaceDiff(_) => &[WorkspaceDiff],
            Self::WorkspaceGitSummary(_) => &[WorkspaceGitSummary],
            Self::RenameRoot(_) | Self::DeleteRoot(_) => &[SessionManage],
            Self::CancelTask(_) => &[TaskCancel],
            Self::SteerTurn(_) | Self::WithdrawSteer(_) | Self::GetTurnSteers(_) => {
                STEERING_CAPABILITIES
            }
            Self::RootHistory(params) if params.include_input => &[RootHistory, TaskHistory],
            Self::RootHistory(_) => &[RootHistory],
            Self::TaskHistory(_) | Self::HistoryInputRead(_) => &[TaskHistory],
            Self::ConfigCatalog(_) => &[ConfigCatalog],
            Self::ModelRulePreview(p) | Self::ModelRuleSave(ModelRuleSaveParams { draft: p, .. })
                if p.profile_ref.is_some() => &[ModelRules, AgentProfilesRead, AgentProfilesUse],
            Self::ModelRuleGet(_) | Self::ModelRulePreview(_) | Self::ModelRuleSave(_) => &[ModelRules],
            Self::ConfigInit(p) if p.provider.fields.requires_discovery(false) => {
                &[ConfigManage, OfficialModelsDiscover]
            }
            Self::ConfigApply(p)
                if p.ops.iter().any(|op| {
                    matches!(op, ConfigOperation::PutProvider { fields, .. } if fields.requires_discovery(local_efforts))
                }) =>
            {
                &[ConfigManage, OfficialModelsDiscover]
            }
            Self::ConfigGet(_)
            | Self::ConfigInit(_)
            | Self::ConfigApply(_)
            | Self::CredentialSet(_)
            | Self::CredentialDelete(_) => &[ConfigManage],
            Self::ProviderProbe(_) => &[ProviderProbe],
            Self::ProviderModelsDiscover(_) => &[ProviderModelsDiscover],
            Self::PresetModelsDiscover(_) => &[PresetModelsDiscover],
            Self::ModelMetadataRefresh(_) => &[ModelMetadataRefresh],
            Self::OfficialCliCheck(_) => &[OfficialCliCheck],
            Self::OfficialQuotaRead(_) => &[OfficialQuotaRead, ConfigManage, OfficialLocalAuth],
            Self::OfficialAccountRead(_) => &[
                OfficialAccountRead, ConfigManage, OfficialLocalAuth,
            ],
            Self::OfficialCliUpdatePreview(_) => &[
                OfficialCliUpdatePreview, ConfigManage, OfficialLocalAuth,
            ],
            Self::OfficialCliUpdateApply(_) => &[
                OfficialCliUpdateApply, ConfigManage, OfficialLocalAuth,
            ],
            Self::OfficialSetupCheck(_) => &[OfficialSetupCheck],
            Self::AcpInspect(_) => &[AcpInspect, AcpLocalCommand, ConfigManage, OfficialLocalAuth],
            Self::OfficialModelsDiscover(_) => {
                &[OfficialModelsDiscover, ConfigManage, OfficialLocalAuth]
            }
            Self::ProfilesList(_) | Self::ProfileGet(_) => &[AgentProfilesRead],
            Self::ProfileSave(p) if p.profile.uses_candidates() => {
                &[AgentProfilesManage, ProfileModelCandidates]
            }
            Self::ProfileSave(_) | Self::ProfileArchive(_) | Self::ProfileDelete(_) => {
                &[AgentProfilesManage]
            }
            Self::ProfilePreflight(_) => &[AgentProfilesUse],
            Self::WorkflowsList(_) | Self::WorkflowGet(_) => &[WorkflowsRead],
            Self::WorkflowSave(p) if p.workflow.nodes.iter().any(|node| node.model.is_some()) => {
                &[WorkflowsManage, WorkflowModelSelection]
            }
            Self::WorkflowSave(_) | Self::WorkflowArchive(_) | Self::WorkflowDelete(_) => {
                &[WorkflowsManage]
            }
            Self::WorkflowPreflight(p) if p.main_model.is_some() => {
                &[WorkflowsUse, WorkflowModelSelection]
            }
            Self::WorkflowPreflight(_) => &[WorkflowsUse],
            Self::WorkflowStart(p) if p.main_model.is_some() => {
                &[WorkflowsRun, WorkflowModelSelection]
            }
            Self::WorkflowStart(_) => &[WorkflowsRun],
            Self::WorkflowView(_) | Self::WorkflowSubscribe(_) => &[WorkflowsView],
            Self::WorkflowDecide(_) | Self::WorkflowResolveRun(_) => &[WorkflowsControl],
            Self::GetInteraction(_) | Self::AnswerApproval(_) | Self::AnswerQuestion(_) => {
                &[HumanInteractions]
            }
            Self::ReadSharedContext(_) | Self::UpdateSharedContext(_) => SHARED_CAPABILITIES,
            Self::PrepareHandoff(p) if p.context.is_some() => SHARED_CAPABILITIES,
            Self::StartTurn(p) if p.handoff.as_ref().is_some_and(|h| h.context.is_some()) => SHARED_CAPABILITIES,
            Self::PrepareHandoff(_) => &[TurnSelection, TurnHandoff],
            Self::GetTurnHandoff(_) => &[TurnHandoff],
            Self::StartTurn(params) if params.profile_ref.is_some() => PROFILE_START_CAPABILITIES,
            Self::StartTurn(params) if params.handoff.is_some() => &[TurnSelection, TurnHandoff],
            Self::StartTurn(params) if params.has_manual_selection() => &[TurnSelection],
            _ => &[],
        };
        for capability in required {
            if !ack.supports(*capability) {
                return Err(BridgeError::local(
                    "unsupported_command",
                    format!("{} requires {}", self.method(), capability.name()),
                ));
            }
        }
        Ok(())
    }

    fn validate(&self, ack: Option<&Negotiated>) -> BridgeResult<()> {
        match self {
            Self::ListWorkspaces(params) => validate_index_limit(params.limit),
            Self::ProfileUsage(params) => validate_index_limit(params.limit),
            Self::ModelUsage(params) => params.validate(),
            Self::WorkspaceDiff(params) => params.validate(),
            Self::WorkspaceGitSummary(params) => params.validate(),
            Self::ListSessions(params) | Self::ListWorkflowRuns(params) => {
                if params.workspace.is_empty() {
                    return Err(BridgeError::invalid("workspace cannot be empty"));
                }
                validate_index_limit(params.limit)
            }
            Self::RenameRoot(params) => {
                validate_session_write(&params.workspace, params.base_head_seq, Some(&params.title))
            }
            Self::DeleteRoot(params) => {
                validate_session_write(&params.workspace, params.base_head_seq, None)
            }
            Self::CancelTask(params)
                if params.workspace.trim().is_empty()
                    || params.tree_id == params.task_id
                    || params.admission_seq == Sequence::ZERO =>
            {
                Err(BridgeError::invalid("invalid task cancellation target"))
            }
            Self::ConfigCatalog(params) if params.cursor.as_deref() == Some("") => {
                Err(BridgeError::invalid("catalog cursor cannot be empty"))
            }
            Self::ConfigGet(params) => params.validate(),
            Self::ModelRuleGet(target) => target.validate(),
            Self::ModelRulePreview(draft) => draft.validate(),
            Self::ModelRuleSave(params) => params.draft.validate(),
            Self::ConfigInit(params) => params.validate(),
            Self::ConfigApply(params) => params.validate(),
            Self::CredentialSet(params) => params.validate(),
            Self::CredentialDelete(params) => params.validate(),
            Self::ProviderProbe(params) => params.validate(ack),
            Self::ProviderModelsDiscover(params) => params.validate(ack),
            Self::PresetModelsDiscover(params) => params.validate(),
            Self::ModelMetadataRefresh(params) => params.validate(),
            Self::OfficialCliCheck(params) => params.validate(ack),
            Self::OfficialAccountRead(params) => params.validate(),
            Self::OfficialQuotaRead(params) => params.validate(),
            Self::OfficialCliUpdatePreview(params) => params.validate(),
            Self::OfficialCliUpdateApply(params) => params.validate(),
            Self::OfficialSetupCheck(params) => params.validate(),
            Self::AcpInspect(params) => params.validate(),
            Self::OfficialModelsDiscover(params) => params.validate(),
            Self::ProfilesList(params) | Self::WorkflowsList(params) => params.validate(),
            Self::ProfileGet(params) => params.validate(),
            Self::ProfileSave(params) => params.validate(),
            Self::ProfileArchive(params) | Self::ProfileDelete(params) => params.validate(),
            Self::ProfilePreflight(params) => params.validate(),
            Self::WorkflowGet(params) => params.validate(),
            Self::WorkflowSave(params) => params.validate(),
            Self::WorkflowArchive(params) | Self::WorkflowDelete(params) => params.validate(),
            Self::WorkflowPreflight(params) => params.validate(),
            Self::WorkflowStart(params) => params.validate(),
            Self::WorkflowView(params) => params.validate(),
            Self::WorkflowSubscribe(params) => params.validate(),
            Self::WorkflowDecide(params) => params.validate(),
            Self::WorkflowResolveRun(params) => params.validate(),
            Self::RootHistory(params) => params.validate(),
            Self::TaskHistory(params) => params.validate(),
            Self::SteerTurn(params) => params.validate(),
            Self::WithdrawSteer(params) if params.workspace.trim().is_empty() => {
                Err(BridgeError::invalid("missing steering workspace"))
            }
            Self::GetTurnSteers(params) if params.workspace.trim().is_empty() => {
                Err(BridgeError::invalid("missing steering workspace"))
            }
            Self::HistoryInputRead(params) => params.validate(),
            Self::MediaUpload(params) => params.validate(),
            Self::MediaUploadBegin(params) => params.validate(),
            Self::MediaUploadChunk(params) => params.validate(),
            Self::MediaUploadCommit(params) => {
                validate_profile_workspace(Some(&params.workspace), None)
            }
            Self::MediaRead(params) => params.validate(),
            Self::MediaExport(params) => params.validate(),
            Self::MediaStat(params) => validate_profile_workspace(Some(&params.workspace), None),
            Self::ReadSharedContext(params) => params.validate(),
            Self::UpdateSharedContext(params) => params.validate(),
            Self::PrepareHandoff(params) => params.validate(),
            Self::StartTurn(params) => params.validate(ack.is_some_and(|ack| {
                ack.supports(Capability::MediaOutput)
                    || self.may_use_video() && ack.supports_video_input()
            })),
            _ => Ok(()),
        }
    }

    fn check_frame_size(&self, frame_size: usize, id: &RequestId) -> BridgeResult<()> {
        if frame_size > MAX_PAYLOAD
            && matches!(self, Self::ModelUsage(_) | Self::ProfileUsage(_) | Self::ListWorkflowRuns(_))
        {
            return Err(BridgeError::invalid("execution index frame exceeds 1 MiB"));
        }
        if matches!(self, Self::WorkspaceDiff(_) | Self::WorkspaceGitSummary(_))
            && !fits_longest_id(frame_size, id)
        {
            return Err(BridgeError::protocol("oversized workspace Git request"));
        }
        if frame_size > MAX_PAYLOAD && self.chunked_upload().is_some() {
            return Err(BridgeError::invalid("media request frame exceeds 1 MiB"));
        }
        if frame_size > MAX_PAYLOAD
            && matches!(self, Self::WorkflowView(_) | Self::WorkflowSubscribe(_))
        {
            return Err(BridgeError::invalid("workflow view frame exceeds 1 MiB"));
        }
        if frame_size > MAX_PAYLOAD
            && (matches!(self, Self::ProfilePreflight(_)) || self.is_profile_start())
        {
            return Err(BridgeError::invalid("profile request frame exceeds 1 MiB"));
        }
        Ok(())
    }

    pub(crate) fn accepts(&self, reply: &Reply) -> bool {
        match (self, reply) {
            (Self::ListRoots(_), Reply::ListRoots(_))
            | (Self::WorkspaceGitSummary(_), Reply::WorkspaceGitSummary(_))
            | (
                Self::RenameRoot(_)
                | Self::DeleteRoot(_)
                | Self::WorkflowDecide(_)
                | Self::WorkflowResolveRun(_)
                | Self::CancelRun(_)
                | Self::CancelTask(_)
                | Self::WithdrawSteer(_)
                | Self::UpdateSharedContext(_)
                | Self::Unsubscribe(_)
                | Self::AnswerApproval(_)
                | Self::AnswerQuestion(_),
                Reply::Empty,
            )
            | (Self::Subscribe(_), Reply::Subscribe(_))
            | (Self::GetTurnHandoff(_), Reply::TurnHandoff(_)) => true,
            (Self::ReadSharedContext(params), Reply::SharedContext(page)) => page.matches(params),
            (Self::PrepareHandoff(params), Reply::PrepareHandoff(preview)) => params.matches(preview),
            (Self::ListWorkspaces(params), Reply::ListWorkspaces(page)) => page.matches(params),
            (Self::ListSessions(params), Reply::ListSessions(page)) => page.matches(params),
            (Self::ProfileUsage(params), Reply::ProfileUsage(page)) => page.matches(params),
            (Self::ModelUsage(params), Reply::ModelUsage(page)) => page.matches(params),
            (Self::ListWorkflowRuns(params), Reply::ListWorkflowRuns(page)) => page.matches(params),
            (Self::WorkspaceDiff(params), Reply::WorkspaceDiff(page)) => params.matches(page),
            (Self::RootView(params), Reply::RootView(view)) => view.tree_id == params.tree_id,
            (Self::ConfigCatalog(params), Reply::ConfigCatalog(page)) => page.view == params.view,
            (Self::ConfigGet(params), Reply::ConfigGet(view)) => view.matches(params),
            (Self::ModelRuleGet(target), Reply::ModelRuleGet(view)) => target.matches(view),
            (Self::ModelRulePreview(draft), Reply::ModelRulePreview(summary)) => {
                draft.matches(summary)
            }
            (Self::ModelRuleSave(params), Reply::ModelRuleSave(receipt)) => {
                params.preview_revision == receipt.preview_revision
            }
            (Self::ProviderProbe(params), Reply::ProviderProbe(report)) => report.matches(params),
            (Self::ProviderModelsDiscover(params), Reply::ProviderModelsDiscover(report)) => {
                report.matches(params)
            }
            (Self::PresetModelsDiscover(params), Reply::PresetModelsDiscover(report)) => {
                report.matches(params)
            }
            (Self::ModelMetadataRefresh(_), Reply::ModelMetadataRefresh(_)) => true,
            (Self::OfficialCliCheck(params), Reply::OfficialCliCheck(report)) => {
                report.matches(params)
            }
            (Self::OfficialQuotaRead(params), Reply::OfficialQuotaRead(report)) => {
                params.matches(report)
            }
            (Self::OfficialAccountRead(params), Reply::OfficialAccountRead(report)) => {
                params.matches(report)
            }
            (Self::OfficialCliUpdatePreview(params), Reply::OfficialCliUpdatePreview(report)) => {
                params.matches(report)
            }
            (Self::OfficialCliUpdateApply(params), Reply::OfficialCliUpdateApply(report)) => {
                params.matches(report)
            }
            (Self::OfficialSetupCheck(params), Reply::OfficialSetupCheck(report)) => {
                report.matches(params)
            }
            (Self::AcpInspect(params), Reply::AcpInspect(report)) => report.matches(params),
            (Self::OfficialModelsDiscover(params), Reply::OfficialModelsDiscover(report)) => {
                report.matches(params)
            }
            (Self::ProfilesList(params), Reply::ProfilesList(page)) => page.matches(params),
            (Self::ProfileGet(params), Reply::ProfileGet(detail)) => detail.matches(params),
            (Self::ProfileSave(params), Reply::ProfileWrite(receipt)) => {
                receipt.matches_save(params)
            }
            (Self::ProfileArchive(params), Reply::ProfileWrite(receipt)) => {
                receipt.matches_withdrawal(params, Some(ProfileState::Archived))
            }
            (Self::ProfileDelete(params), Reply::ProfileWrite(receipt)) => {
                receipt.matches_withdrawal(params, None)
            }
            (Self::ProfilePreflight(params), Reply::ProfilePreflight(result)) => {
                result.profile_ref == params.profile_ref
            }
            (Self::WorkflowsList(params), Reply::WorkflowsList(page)) => page.matches(params),
            (Self::WorkflowGet(params), Reply::WorkflowGet(detail)) => detail.matches(params),
            (Self::WorkflowSave(params), Reply::WorkflowWrite(receipt)) => {
                receipt.matches_save(params)
            }
            (Self::WorkflowArchive(params), Reply::WorkflowWrite(receipt)) => {
                receipt.matches_withdrawal(params, Some(WorkflowState::Archived))
            }
            (Self::WorkflowDelete(params), Reply::WorkflowWrite(receipt)) => {
                receipt.matches_withdrawal(params, None)
            }
            (Self::WorkflowPreflight(params), Reply::WorkflowPreflight(result)) => {
                result.workflow_ref == params.workflow_ref
            }
            (Self::WorkflowView(params), Reply::WorkflowView(page)) => page.matches(params),
            (
                Self::ConfigInit(_)
                | Self::ConfigApply(_)
                | Self::CredentialSet(_)
                | Self::CredentialDelete(_),
                Reply::ConfigWrite(_),
            ) => true,
            (Self::RootHistory(params), Reply::RootHistory(page)) => page.matches(params),
            (Self::TaskHistory(params), Reply::TaskHistory(page)) => page.matches(params),
            (Self::GetTurnSteers(params), Reply::TurnSteers(page)) => page.matches(params),
            (Self::SteerTurn(params), Reply::SteerTurn(receipt)) => {
                receipt.queued_seq > params.start_seq && receipt.queued_seq > params.binding_seq
            }
            (Self::HistoryInputRead(params), Reply::HistoryInputRead(chunk)) => {
                chunk.matches(params)
            }
            // Both starts return only tree_id and run_id. The waiter holds
            // the method originally sent with this request ID.
            (Self::WorkflowStart(_), Reply::StartTurn(_)) => true,
            #[cfg(windows)]
            (Self::MediaUpload(params), Reply::MediaUpload(result)) => params.matches(result),
            (Self::MediaUploadBegin(_), Reply::MediaUploadBegin(result)) => result.next_offset == 0,
            (Self::MediaUploadChunk(params), Reply::MediaUploadChunk(result)) => {
                params.matches(result)
            }
            (Self::MediaUploadCommit(params), Reply::MediaUploadCommit(result)) => {
                params.matches(result)
            }
            (Self::MediaStat(params), Reply::MediaStat(result)) => params.matches(result),
            (Self::MediaRead(params), Reply::MediaRead(result)) => params.matches(result),
            (Self::MediaExport(params), Reply::MediaExport(result)) => {
                params.media_id == result.media_id
            }
            (Self::StartTurn(params), Reply::StartTurn(started)) => params
                .session_id
                .as_ref()
                .is_none_or(|tree| tree == &started.tree_id),
            (Self::GetInteraction(params), Reply::Interaction(item)) => {
                item.tree_id == params.tree_id
                    && item.task_id == params.task_id
                    && item.kind == params.kind
                    && item.id == params.id
            }
            _ => false,
        }
    }
}

pub(crate) fn encode_request(
    ack: &Negotiated,
    id: &RequestId,
    command: &Command,
) -> BridgeResult<Vec<u8>> {
    #[derive(Serialize)]
    struct Request<'a> {
        kind: &'static str,
        instance_id: &'a CoreId,
        request_id: &'a RequestId,
        #[serde(flatten)]
        command: &'a Command,
    }
    command.validate(Some(ack))?;
    // Only the escaped contents of the validated strings get extra room.
    // Quotes, keys and all other fields still share the original 1 MiB.
    // At most six encoded bytes per input byte gives 31 MiB / 37 MiB.
    let escaped = |text: &str| serde_json::to_vec(text).expect("valid JSON string").len() - 2;
    let extra = match command {
        Command::PrepareHandoff(p) => p.body.as_deref().map_or(0, escaped),
        Command::StartTurn(p) => p
            .handoff
            .as_ref()
            .map_or(0, |h| escaped(&h.body) + escaped(&p.input)),
        _ => 0,
    };
    let request = Request {
        kind: "request",
        instance_id: &ack.instance_id,
        request_id: id,
        command,
    };
    let frame = encode_limited(&request, MAX_PAYLOAD + extra)?;
    command.check_frame_size(frame.len(), id)?;
    Ok(frame)
}

fn hello() -> BridgeResult<Vec<u8>> {
    #[derive(Serialize)]
    struct Hello {
        kind: &'static str,
        major: u32,
        minor: u32,
        capabilities: &'static [Capability],
    }
    encode(&Hello {
        kind: "hello",
        major: MAJOR,
        minor: MINOR,
        capabilities: Capability::ALL,
    })
}

pub(crate) fn encode(value: &impl Serialize) -> BridgeResult<Vec<u8>> {
    encode_limited(value, MAX_PAYLOAD)
}

fn encode_limited(value: &impl Serialize, limit: usize) -> BridgeResult<Vec<u8>> {
    let mut raw = vec![0_u8; 4];
    serde_json::to_writer(&mut raw, value).map_err(|err| BridgeError::invalid(err.to_string()))?;
    let size = raw.len() - 4;
    if !(1..=limit).contains(&size) {
        return Err(BridgeError::invalid("IPC payload exceeds its size limit"));
    }
    raw[..4].copy_from_slice(&(size as u32).to_be_bytes());
    Ok(raw)
}

pub(crate) trait Transport: AsyncRead + AsyncWrite + Unpin + Send {}
impl<T: AsyncRead + AsyncWrite + Unpin + Send> Transport for T {}
pub(crate) type Stream = Box<dyn Transport>;

pub(crate) async fn negotiate(io: &mut Stream) -> BridgeResult<Negotiated> {
    let offer = hello()?;
    let frame = timeout(FRAME_TIMEOUT, async {
        io.write_all(&offer).await.map_err(BridgeError::transport)?;
        let mut header = [0_u8; 4];
        io.read_exact(&mut header)
            .await
            .map_err(BridgeError::transport)?;
        // No ID is local yet, and decoder errors may quote untrusted fields.
        read_body(io, header, MAX_PAYLOAD).await.map_err(|err| {
            if err.request_id.is_some() || err.code == "protocol_error" {
                BridgeError::protocol("unexpected reply during handshake")
            } else {
                err
            }
        })
    })
    .await
    .map_err(|_| BridgeError::local("transport_error", "IPC handshake timed out"))??;
    match frame {
        Frame::HelloAck(ack) => verify_ack(ack),
        Frame::Error(err)
            if err.request_id.is_none()
                && (err.code == "protocol_error"
                    || err
                        .supported_major
                        .is_some_and(|major| major > 0 && major != MAJOR)) =>
        {
            Err(err)
        }
        _ => Err(BridgeError::protocol("expected hello_ack")),
    }
}

fn verify_ack(ack: Ack) -> BridgeResult<Negotiated> {
    if ack.major != MAJOR {
        let mut err = BridgeError::local(
            "version_mismatch",
            format!("IPC major {} is required", MAJOR),
        );
        err.supported_major = Some(ack.major);
        return Err(err);
    }
    if ack.minor > MINOR {
        return Err(BridgeError::protocol(
            "hello_ack exceeded the offered minor version",
        ));
    }
    let mut capabilities = Vec::new();
    for name in ack.capabilities {
        let capability = Capability::ALL
            .iter()
            .copied()
            .find(|cap| cap.name() == name)
            .ok_or_else(|| BridgeError::protocol("hello_ack granted an unoffered capability"))?;
        capabilities.push(capability);
    }
    if ack.minor < MINOR {
        return Err(BridgeError::local(
            "unsupported_command",
            "IPC 1.7 is required",
        ));
    }
    for required in [Capability::Tree, Capability::RootView] {
        if !capabilities.contains(&required) {
            return Err(BridgeError::local(
                "unsupported_command",
                format!("Core is missing required capability {}", required.name()),
            ));
        }
    }
    if capabilities.contains(&Capability::SessionAgentStatus)
        && !capabilities.contains(&Capability::WorkspaceIndex)
    {
        return Err(BridgeError::protocol(
            "session status requires workspace index",
        ));
    }
    if capabilities.contains(&Capability::SharedContext)
        && !SHARED_CAPABILITIES.iter().all(|cap| capabilities.contains(cap))
    {
        return Err(BridgeError::protocol("shared context requires handoff, selection and history"));
    }
    if capabilities.contains(&Capability::TurnSteering)
        && !STEERING_CAPABILITIES
            .iter()
            .all(|cap| capabilities.contains(cap))
    {
        return Err(BridgeError::protocol("turn steering requires history"));
    }
    Ok(Negotiated {
        major: ack.major,
        minor: ack.minor,
        instance_id: ack.instance_id,
        capabilities,
    })
}

#[cfg(test)]
pub(crate) async fn read_ready(io: &mut (impl AsyncRead + Unpin)) -> BridgeResult<Frame> {
    read_ready_sized(io, || false).await.map(|(frame, _)| frame)
}

// The router needs the exact size including the header for write errors.
// Re-encoding a decoded error would lose whitespace, escapes and redacted fields.
pub(crate) async fn read_ready_sized(
    io: &mut (impl AsyncRead + Unpin),
    preview_pending: impl FnOnce() -> bool,
) -> BridgeResult<(Frame, usize)> {
    let mut header = [0_u8; 4];
    io.read_exact(&mut header[..1])
        .await
        .map_err(BridgeError::transport)?;
    timeout(FRAME_TIMEOUT, async {
        io.read_exact(&mut header[1..])
            .await
            .map_err(BridgeError::transport)?;
        let size = u32::from_be_bytes(header) as usize;
        let limit = if size > MAX_PAYLOAD && preview_pending() {
            MAX_PREVIEW_PAYLOAD
        } else {
            MAX_PAYLOAD
        };
        let frame = read_body(io, header, limit).await?;
        Ok((frame, size + header.len()))
    })
    .await
    .map_err(|_| BridgeError::local("transport_error", "IPC frame read timed out"))?
}

async fn read_body(
    io: &mut (impl AsyncRead + Unpin),
    header: [u8; 4],
    limit: usize,
) -> BridgeResult<Frame> {
    let size = u32::from_be_bytes(header) as usize;
    if !(1..=limit).contains(&size) {
        return Err(BridgeError::protocol("invalid IPC payload length"));
    }
    let mut body = vec![0; size];
    io.read_exact(&mut body)
        .await
        .map_err(BridgeError::transport)?;
    decode(&body)
}

pub(crate) async fn write_ready(
    io: &mut (impl AsyncWrite + Unpin),
    bytes: &[u8],
) -> BridgeResult<()> {
    timeout(FRAME_TIMEOUT, io.write_all(bytes))
        .await
        .map_err(|_| BridgeError::local("transport_error", "IPC frame write timed out"))?
        .map_err(BridgeError::transport)
}

struct Fields(HashMap<String, Box<RawValue>>);

impl<'de> Deserialize<'de> for Fields {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        struct Object;
        impl<'de> Visitor<'de> for Object {
            type Value = Fields;

            fn expecting(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
                out.write_str("an IPC object")
            }

            fn visit_map<A: MapAccess<'de>>(self, mut entries: A) -> Result<Fields, A::Error> {
                let mut fields = HashMap::new();
                while let Some(key) = entries.next_key::<String>()? {
                    if fields.contains_key(&key) {
                        // Receipt field names are untrusted even before request routing.
                        return Err(de::Error::custom("duplicate IPC field"));
                    }
                    fields.insert(key, entries.next_value()?);
                }
                Ok(Fields(fields))
            }
        }
        deserializer.deserialize_map(Object)
    }
}

impl Fields {
    fn take<T: DeserializeOwned>(&mut self, key: &str) -> BridgeResult<T> {
        self.optional(key)?
            .ok_or_else(|| BridgeError::protocol(format!("missing field {key:?}")))
    }

    fn optional<T: DeserializeOwned>(&mut self, key: &str) -> BridgeResult<Option<T>> {
        self.0.remove(key).map(|raw| decode_json(&raw)).transpose()
    }

    fn finish(self) -> BridgeResult<()> {
        if !self.0.is_empty() {
            return Err(BridgeError::protocol("unknown IPC field"));
        }
        Ok(())
    }
}

fn token(text: &str) -> bool {
    text.as_bytes().first().is_some_and(u8::is_ascii_lowercase)
        && text
            .bytes()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b"_.-".contains(&b))
}

fn versions(fields: &mut Fields) -> BridgeResult<(u32, u32, Vec<String>)> {
    let major = fields.take("major")?;
    let minor = fields.take("minor")?;
    let mut caps: Vec<String> = fields.take("capabilities")?;
    caps.sort_unstable();
    if caps.iter().any(|cap| cap.len() > 64 || !token(cap))
        || caps.windows(2).any(|pair| pair[0] == pair[1])
    {
        return Err(BridgeError::protocol("invalid or duplicate capability"));
    }
    Ok((major, minor, caps))
}

pub(crate) fn decode(body: &[u8]) -> BridgeResult<Frame> {
    if !(1..=MAX_PREVIEW_PAYLOAD).contains(&body.len()) {
        return Err(BridgeError::protocol("invalid IPC payload length"));
    }
    // RawValue can skip decoding strings, so validate UTF-8 before any field is retained.
    std::str::from_utf8(body).map_err(|err| BridgeError::protocol(err.to_string()))?;
    let mut fields: Fields =
        serde_json::from_slice(body).map_err(|err| BridgeError::protocol(err.to_string()))?;
    let kind: String = fields.take("kind")?;
    if body.len() > MAX_PAYLOAD && kind != "result" {
        return Err(BridgeError::protocol("oversized IPC frame"));
    }
    let frame = match kind.as_str() {
        "hello" => {
            versions(&mut fields)?;
            Frame::Hello
        }
        "hello_ack" => {
            let (major, minor, capabilities) = versions(&mut fields)?;
            Frame::HelloAck(Ack {
                major,
                minor,
                capabilities,
                instance_id: fields.take("instance_id")?,
            })
        }
        "request" => {
            fields.take::<CoreId>("instance_id")?;
            let id = fields.take::<RequestId>("request_id")?;
            let method: String = fields.take("method")?;
            let request = fields
                .take::<Box<RawValue>>("params")
                .and_then(|params| decode_command(&method, &params, body.len() + 4, &id))
                .and_then(|()| fields.finish());
            return request
                .map(|()| Frame::Request)
                .map_err(|err| match method.as_str() {
                    "read_shared_context" | "update_shared_context" | "prepare_handoff" | "get_turn_handoff" => {
                        shared_error(err.with_id(id))
                    }
                    "workspace_diff" | "workspace_git_summary" => workspace_diff_error(err.with_id(id)),
                    "steer_turn" | "withdraw_steer" | "get_turn_steers" => {
                        steering_error(err.with_id(id))
                    }
                    "rename_root" | "delete_root" | "cancel_task" => {
                        session_manage_error(err.with_id(id))
                    }
                    "preset_models_discover"
                    | "official_setup_check"
                    | "official_account_read"
                    | "official_quota_read"
                    | "official_cli_update_preview"
                    | "official_cli_update_apply"
                    | "acp_inspect"
                    | "official_models_discover" => inspection_error(err),
                    "profiles_list" | "profile_get" => profile_error(err),
                    "profile_save" | "profile_archive" | "profile_delete" => {
                        profile_error(err.with_id(id))
                    }
                    "profile_preflight" => profile_use_error(err),
                    "workflows_list" | "workflow_get" | "workflow_preflight" => workflow_error(err),
                    "workflow_save" | "workflow_archive" | "workflow_delete" => {
                        workflow_error(err.with_id(id))
                    }
                    "workflow_start" => workflow_start_error(err.with_id(id)),
                    "workflow_decide" | "workflow_resolve_run" => {
                        workflow_control_error(err.with_id(id))
                    }
                    "workflow_view" | "workflow_subscribe" => workflow_view_error(err.with_id(id)),
                    "start_turn"
                    | "media_upload"
                    | "media_stat"
                    | "media_read"
                    | "media_upload_begin"
                    | "media_upload_chunk"
                    | "media_upload_commit"
                    | "media_export" => profile_use_error(err.with_id(id)),
                    _ => err,
                });
        }
        "result" => {
            let id: RequestId = fields.take("request_id")?;
            let value: Box<RawValue> = fields.take("value")?;
            let reply =
                decode_reply(&value, body.len() + 4, &id).map_err(|err| err.with_id(id.clone()))?;
            if matches!(&reply, Reply::WorkflowSubscribe(s) if s.subscription_id != id) {
                return Err(
                    BridgeError::protocol("mismatched workflow subscription ID").with_id(id)
                );
            }
            Frame::Result(id, Box::new(reply))
        }
        "error" => {
            let mut error = decode_error(&mut fields)?;
            // Only main-connection workflow errors may carry a location.
            // All other codes and the logs pipe reject it in Fields::finish.
            if error.code == "workflow_invalid" {
                error.diagnostic = fields.optional("diagnostic")?;
            }
            // Preserve field presence for strict start receipts without
            // exposing peer text on a misaddressed workflow error.
            if error.code.starts_with("workflow_") {
                error.detail = error.detail.map(|_| String::new());
            }
            Frame::Error(error)
        }
        "workflow_delta" => {
            let id = fields.take("subscription_id")?;
            let tree_id = fields.take("tree_id")?;
            let prev_state_seq = fields.take("prev_state_seq")?;
            let state_seq = fields.take("state_seq")?;
            if body.len() + 4 > MAX_PAYLOAD {
                // The payload fit the transport. Reject the oversized graph
                // update in stream order without losing the main connection.
                fields.take::<Box<RawValue>>("changes")?;
                Frame::WorkflowGap(id)
            } else {
                let delta = WorkflowDelta {
                    tree_id,
                    prev_state_seq,
                    state_seq,
                    changes: fields.take("changes")?,
                };
                delta.validate()?;
                Frame::WorkflowDelta(id, delta)
            }
        }
        "event" => {
            let id: RequestId = fields.take("subscription_id")?;
            let tree = fields.take("tree_id")?;
            let event: TreeEvent = fields.take("event")?;
            event.validate()?;
            if event.candidate.is_some() && !fits_longest_id(body.len() + 4, &id) {
                return Err(BridgeError::protocol("oversized candidate event"));
            }
            // Inspect opaque objects without translating JSON numbers or re-encoding the payload.
            decode_json::<UniqueKeys<true>>(&event.payload)?;
            if matches!(
                event.event_type.as_str(),
                "model.called" | "model.measured" | "context.changed" | "backend.progress" | "backend.baseline" | "context.recall" | "context.received" | "handoff.compacted"
            ) {
                if event.candidate.is_some() {
                    return Err(BridgeError::protocol("unexpected private event metadata"));
                }
                decode_json::<Fields>(&event.payload)?.finish()?;
            } else if event.event_type.starts_with("steer.") {
                if !matches!(event.event_type.as_str(), "steer.queued" | "steer.state") {
                    return Err(BridgeError::protocol("invalid steering event"));
                }
                let mut payload: Fields = decode_json(&event.payload)?;
                payload.take::<CoreId>("run_id")?;
                payload.take::<RequestId>("steer_id")?;
                payload.finish()?;
            } else if event.event_type == "run.started" {
                let mut payload: Fields = decode_json(&event.payload)?;
                // The private delivery plan must never reach the WebView.
                if let Some(mut handoff) = payload.optional::<Fields>("handoff")? {
                    for key in ["source", "base_seq", "bytes", "sha256", "confirmation_sha256"] {
                        handoff.0.remove(key);
                    }
                    handoff.finish()?;
                }
                if payload.optional::<bool>("steered")? == Some(false)
                    || payload.0.contains_key("input")
                    || payload.0.contains_key("routing")
                    || payload.0.contains_key("import")
                    || payload.0.contains_key("steered_from")
                {
                    return Err(BridgeError::protocol("invalid turn start payload"));
                }
            }
            event
                .validate_task_state(&tree)
                .map_err(|_| BridgeError::protocol("invalid task state event"))?;
            event.validate_candidate(&tree)
                .map_err(|_| BridgeError::protocol("invalid candidate event"))?;
            Frame::Event(id, tree, event)
        }
        "snapshot" => {
            let id = fields.take("subscription_id")?;
            let snapshot = TreeSnapshot {
                tree_id: fields.take("tree_id")?,
                snapshot_seq: fields.take("snapshot_seq")?,
                tree_state: fields.take("tree_state")?,
                partial_text: fields.take("partial_text")?,
                pending: fields.take("pending")?,
            };
            snapshot.validate()?;
            Frame::Snapshot(id, snapshot)
        }
        _ => {
            return Err(BridgeError::protocol(format!(
                "unknown frame kind {kind:?}"
            )));
        }
    };
    fields.finish()?;
    Ok(frame)
}

fn decode_command(
    method: &str,
    raw: &RawValue,
    frame_size: usize,
    id: &RequestId,
) -> BridgeResult<()> {
    let command = match method {
        "list_roots" => Command::ListRoots(decode_json(raw)?),
        "list_workspaces" => Command::ListWorkspaces(decode_json(raw)?),
        "list_sessions" => Command::ListSessions(decode_json(raw)?),
        "profile_usage" => Command::ProfileUsage(decode_json(raw)?),
        "model_usage" => Command::ModelUsage(decode_json(raw)?),
        "list_workflow_runs" => Command::ListWorkflowRuns(decode_json(raw)?),
        "workspace_diff" => Command::WorkspaceDiff(decode_json(raw)?),
        "workspace_git_summary" => Command::WorkspaceGitSummary(decode_json(raw)?),
        "rename_root" => Command::RenameRoot(decode_json(raw)?),
        "delete_root" => Command::DeleteRoot(decode_json(raw)?),
        "root_view" => Command::RootView(decode_json(raw)?),
        "root_history" => Command::RootHistory(decode_json(raw).map_err(history_error)?),
        "task_history" => Command::TaskHistory(decode_json(raw).map_err(history_error)?),
        "history_input_read" => Command::HistoryInputRead(decode_json(raw).map_err(history_error)?),
        "config_catalog" => Command::ConfigCatalog(decode_json(raw)?),
        "config_get" => Command::ConfigGet(decode_json(raw)?),
        "model_rule_get" => Command::ModelRuleGet(decode_json(raw)?),
        "model_rule_preview" => Command::ModelRulePreview(decode_json(raw)?),
        "model_rule_save" => Command::ModelRuleSave(decode_json(raw)?),
        "config_init" => Command::ConfigInit(decode_config(raw)?),
        "config_apply" => Command::ConfigApply(decode_config(raw)?),
        "credential_set" => Command::CredentialSet(decode_config(raw)?),
        "credential_delete" => Command::CredentialDelete(decode_config(raw)?),
        "provider_probe" => Command::ProviderProbe(decode_json(raw)?),
        "provider_models_discover" => Command::ProviderModelsDiscover(decode_json(raw)?),
        "preset_models_discover" => Command::PresetModelsDiscover(decode_json(raw)?),
        "model_metadata_refresh" => Command::ModelMetadataRefresh(decode_json(raw)?),
        "official_cli_check" => Command::OfficialCliCheck(decode_json(raw)?),
        "official_account_read" => Command::OfficialAccountRead(decode_json(raw)?),
        "official_quota_read" => Command::OfficialQuotaRead(decode_json(raw)?),
        "official_cli_update_preview" => Command::OfficialCliUpdatePreview(decode_json(raw)?),
        "official_cli_update_apply" => Command::OfficialCliUpdateApply(decode_json(raw)?),
        "official_setup_check" => Command::OfficialSetupCheck(decode_json(raw)?),
        "acp_inspect" => Command::AcpInspect(decode_json(raw)?),
        "official_models_discover" => Command::OfficialModelsDiscover(decode_json(raw)?),
        "profiles_list" => Command::ProfilesList(decode_json(raw)?),
        "profile_get" => Command::ProfileGet(decode_json(raw)?),
        "profile_save" => Command::ProfileSave(decode_json(raw)?),
        "profile_archive" => Command::ProfileArchive(decode_json(raw)?),
        "profile_delete" => Command::ProfileDelete(decode_json(raw)?),
        "profile_preflight" => Command::ProfilePreflight(decode_json(raw)?),
        "workflows_list" => Command::WorkflowsList(decode_json(raw)?),
        "workflow_get" => Command::WorkflowGet(decode_json(raw)?),
        "workflow_save" => Command::WorkflowSave(decode_json(raw)?),
        "workflow_archive" => Command::WorkflowArchive(decode_json(raw)?),
        "workflow_delete" => Command::WorkflowDelete(decode_json(raw)?),
        "workflow_preflight" => Command::WorkflowPreflight(decode_json(raw)?),
        "workflow_start" => Command::WorkflowStart(decode_json(raw)?),
        "workflow_view" => Command::WorkflowView(decode_json(raw)?),
        "workflow_subscribe" => Command::WorkflowSubscribe(decode_json(raw)?),
        "workflow_decide" => Command::WorkflowDecide(decode_json(raw)?),
        "workflow_resolve_run" => Command::WorkflowResolveRun(decode_json(raw)?),
        "media_upload" => Command::MediaUpload(decode_json(raw)?),
        "media_upload_begin" => Command::MediaUploadBegin(decode_json(raw)?),
        "media_upload_chunk" => Command::MediaUploadChunk(decode_json(raw)?),
        "media_upload_commit" => Command::MediaUploadCommit(decode_json(raw)?),
        "media_stat" => Command::MediaStat(decode_json(raw)?),
        "media_read" => Command::MediaRead(decode_json(raw)?),
        "media_export" => Command::MediaExport(decode_json(raw)?),
        "start_turn" => Command::StartTurn(decode_json(raw)?),
        "steer_turn" => Command::SteerTurn(decode_json(raw)?),
        "withdraw_steer" => Command::WithdrawSteer(decode_json(raw)?),
        "get_turn_steers" => Command::GetTurnSteers(decode_json(raw)?),
        "cancel_run" => Command::CancelRun(decode_json(raw)?),
        "cancel_task" => Command::CancelTask(decode_json(raw)?),
        "subscribe" => Command::Subscribe(decode_json(raw)?),
        "unsubscribe" => Command::Unsubscribe(decode_json(raw)?),
        "get_interaction" => Command::GetInteraction(decode_json(raw)?),
        "answer_approval" => Command::AnswerApproval(decode_json(raw)?),
        "answer_question" => Command::AnswerQuestion(decode_json(raw)?),
        "read_shared_context" => Command::ReadSharedContext(decode_json(raw)?),
        "update_shared_context" => Command::UpdateSharedContext(decode_json(raw)?),
        "prepare_handoff" => Command::PrepareHandoff(decode_json(raw)?),
        "get_turn_handoff" => Command::GetTurnHandoff(decode_json(raw)?),
        _ => {
            return Err(BridgeError::protocol(format!(
                "unexpected request method {method:?}"
            )));
        }
    };
    command
        .check_frame_size(frame_size, id)
        .and_then(|()| command.validate(None))
        .map_err(|err| BridgeError::protocol(err.to_string()))
}

// Named headers and model keys, like fixed fields, must be unique. Do not
// expose a rejected key or value in a disconnect notification.
fn decode_config<T: DeserializeOwned>(raw: &RawValue) -> BridgeResult<T> {
    decode_json::<UniqueKeys>(raw)
        .and_then(|_| decode_json(raw))
        .map_err(|_| BridgeError::protocol("invalid configuration object"))
}

fn inspection_report<T: DeserializeOwned>(
    raw: &RawValue,
    valid: fn(&T) -> bool,
) -> BridgeResult<T> {
    let report = decode_json(raw)?;
    if !valid(&report) {
        return Err(BridgeError::protocol("invalid inspection report"));
    }
    Ok(report)
}

fn decode_reply(raw: &RawValue, frame_size: usize, id: &RequestId) -> BridgeResult<Reply> {
    let mut fields: Fields = decode_json(raw)?;
    // Charge the original wire representation, including whitespace and
    // escapes. A large result must decode as a strict handoff preview.
    if frame_size > MAX_PAYLOAD + 4 || fields.0.contains_key("source") {
        let preview: PreparedHandoff =
            decode_json(raw).map_err(|_| BridgeError::protocol("invalid handoff preview"))?;
        let escaped = fields.0["body"].get().len() - 2;
        if frame_size > 4 + MAX_PAYLOAD + escaped {
            return Err(BridgeError::protocol("oversized handoff preview envelope"));
        }
        preview.validate()?;
        return Ok(Reply::PrepareHandoff(preview));
    }
    if fields.0.contains_key("shared_context") {
        let invalid = || BridgeError::protocol("invalid shared context page");
        let page: SharedContextPage = fields.take("shared_context").map_err(|_| invalid())?;
        if !fields.0.is_empty() || !page.valid() {
            return Err(invalid());
        }
        return Ok(Reply::SharedContext(page));
    }
    if fields.0.contains_key("queued_seq") {
        let invalid = || BridgeError::protocol("invalid steering receipt");
        let receipt: SteerTurnResult = decode_json(raw).map_err(|_| invalid())?;
        if receipt.steer_id != *id || receipt.queued_seq.get() < 2 || frame_size > MAX_RECEIPT {
            return Err(invalid());
        }
        return Ok(Reply::SteerTurn(receipt));
    }
    if fields.0.contains_key("binding_seq") {
        let invalid = || BridgeError::protocol("invalid steering snapshot");
        let page: TurnSteersResult = decode_json(raw).map_err(|_| invalid())?;
        if frame_size > MAX_PAYLOAD || !page.valid() {
            return Err(invalid());
        }
        return Ok(Reply::TurnSteers(page));
    }
    if fields.0.contains_key("workspace_git_summary") {
        let invalid = || BridgeError::protocol("invalid workspace Git summary");
        if fields.0.len() != 1 || !fits_longest_id(frame_size, id) {
            return Err(invalid());
        }
        let page: WorkspaceGitSummaryPage = fields.take("workspace_git_summary").map_err(|_| invalid())?;
        if !page.valid() {
            return Err(invalid());
        }
        return Ok(Reply::WorkspaceGitSummary(page));
    }
    if fields.0.contains_key("workspace_diff") {
        let invalid = || BridgeError::protocol("invalid workspace diff result");
        if fields.0.len() != 1 || !fits_longest_id(frame_size, id) {
            return Err(invalid());
        }
        let page: WorkspaceDiffPage = fields.take("workspace_diff").map_err(|_| invalid())?;
        if !page.valid() {
            return Err(invalid());
        }
        return Ok(Reply::WorkspaceDiff(page));
    }
    // Both history_input_read and media_read also carry next_offset.
    if fields.0.contains_key("next_offset")
        && (fields.0.contains_key("upload_id") || fields.0.len() == 1)
    {
        let invalid = || BridgeError::protocol("invalid upload progress");
        if frame_size > MAX_RECEIPT {
            return Err(invalid());
        }
        if fields.0.contains_key("upload_id") {
            let result: MediaUploadBeginResult = decode_json(raw).map_err(|_| invalid())?;
            if result.next_offset != 0 {
                return Err(invalid());
            }
            return Ok(Reply::MediaUploadBegin(result));
        }
        let result: MediaUploadChunkResult = decode_json(raw).map_err(|_| invalid())?;
        if !result.valid() {
            return Err(invalid());
        }
        return Ok(Reply::MediaUploadChunk(result));
    }
    if fields.0.contains_key("media_id") {
        let invalid = || BridgeError::protocol("invalid media metadata");
        if fields.0.contains_key("data_b64") {
            if frame_size > MAX_PAYLOAD {
                return Err(invalid());
            }
            let result: MediaReadResult = decode_json(raw).map_err(|_| invalid())?;
            if !result.valid() {
                return Err(invalid());
            }
            return Ok(Reply::MediaRead(result));
        }
        if fields.0.contains_key("workspace_key") {
            let result: MediaStatResult = decode_json(raw).map_err(|_| invalid())?;
            if !result.mime.valid_metadata(result.bytes, result.duration_ms)
                || result.state == MediaState::Bound && result.tree_id.is_none()
            {
                return Err(invalid());
            }
            return Ok(Reply::MediaStat(result));
        }
        if frame_size > MAX_RECEIPT {
            return Err(invalid());
        }
        if !fields.0.contains_key("mime") {
            let result: MediaExportResult = decode_json(raw).map_err(|_| invalid())?;
            if !image_size(result.bytes) {
                return Err(invalid());
            }
            return Ok(Reply::MediaExport(result));
        }
        if fields.0.contains_key("duration_ms") || fields.0.contains_key("upload_id") {
            let result: MediaUploadCommitResult = decode_json(raw).map_err(|_| invalid())?;
            if !result.valid() {
                return Err(invalid());
            }
            return Ok(Reply::MediaUploadCommit(result));
        }
        let result: MediaUploadResult = decode_json(raw).map_err(|_| invalid())?;
        if !image_size(result.bytes) {
            return Err(invalid());
        }
        return Ok(Reply::MediaUpload(result));
    }
    if fields.0.contains_key("workflow_view") || fields.0.contains_key("workflow_subscription") {
        if fields.0.len() != 1 || frame_size > MAX_PAYLOAD {
            return Err(BridgeError::protocol("invalid workflow view frame"));
        }
        if let Some(page) = fields.optional::<WorkflowPage>("workflow_view")? {
            page.validate()?;
            return Ok(Reply::WorkflowView(page));
        }
        return fields
            .take("workflow_subscription")
            .map(Reply::WorkflowSubscribe);
    }
    if fields.0.contains_key("workflows") || fields.0.contains_key("workflow") {
        // Template reads use the common payload limit, excluding the header.
        if fields.0.contains_key("workflows") {
            let page: WorkflowsListResult = decode_json(raw)?;
            page.validate()?;
            return Ok(Reply::WorkflowsList(page));
        }
        let mut detail: Box<WorkflowGetResult> = decode_json(raw)?;
        detail.validate()?;
        return Ok(Reply::WorkflowGet(detail));
    }
    if fields.0.contains_key("workflow_ref") {
        let result: WorkflowPreflightResult = decode_json(raw)?;
        result.validate()?;
        return Ok(Reply::WorkflowPreflight(result));
    }
    if let Some(receipt) = fields.0.get("workflow_write") {
        if fields.0.len() != 1 || frame_size > MAX_RECEIPT {
            return Err(BridgeError::protocol("invalid workflow receipt frame"));
        }
        let receipt: WorkflowWriteReceipt = decode_json(receipt)?;
        receipt.validate()?;
        return Ok(Reply::WorkflowWrite(receipt));
    }
    if let Some(receipt) = fields.0.get("profile_write") {
        if fields.0.len() != 1 || frame_size > MAX_RECEIPT {
            return Err(BridgeError::protocol("invalid profile receipt frame"));
        }
        let receipt: ProfileWriteReceipt = decode_json(receipt)?;
        receipt.validate()?;
        return Ok(Reply::ProfileWrite(receipt));
    }
    if fields.0.contains_key("profiles")
        || fields.0.contains_key("profile")
        || fields.0.contains_key("ref")
    {
        if frame_size > MAX_PAYLOAD {
            return Err(BridgeError::protocol(
                "profile frame including its header exceeds 1 MiB",
            ));
        }
        if fields.0.contains_key("profiles") {
            let page: ProfilesListResult = decode_json(raw)?;
            page.validate()?;
            return Ok(Reply::ProfilesList(page));
        }
        if let Some(profile) = fields.0.get("profile") {
            if profile.get().len() > MAX_PROFILE_BYTES {
                return Err(BridgeError::protocol("profile exceeds 128 KiB"));
            }
            let mut detail: Box<ProfileGetResult> = decode_json(raw)?;
            detail.validate()?;
            return Ok(Reply::ProfileGet(detail));
        }
        let result: ProfilePreflightResult = decode_json(raw)?;
        result.validate()?;
        return Ok(Reply::ProfilePreflight(result));
    }
    if fields.0.contains_key("root_history")
        || fields.0.contains_key("task_history")
        || fields.0.contains_key("next_offset")
    {
        if frame_size > MAX_PAYLOAD {
            return Err(BridgeError::protocol(
                "history frame including its header exceeds 1 MiB",
            ));
        }
        if let Some(page) = fields
            .optional::<RootHistoryPage>("root_history")
            .map_err(history_error)?
        {
            fields.finish()?;
            page.validate()?;
            if page.records.iter().any(|r| r.candidate.is_some()) && !fits_longest_id(frame_size, id) {
                return Err(BridgeError::protocol("oversized root candidate history"));
            }
            return Ok(Reply::RootHistory(page));
        }
        if let Some(page) = fields
            .optional::<TaskHistoryPage>("task_history")
            .map_err(history_error)?
        {
            fields.finish()?;
            page.validate()?;
            if page.records.iter().any(|r| r.candidate.is_some()) && !fits_longest_id(frame_size, id) {
                return Err(BridgeError::protocol("oversized task candidate history"));
            }
            return Ok(Reply::TaskHistory(page));
        }
        let chunk: HistoryInputReadResult = decode_json(raw).map_err(history_error)?;
        chunk.validate()?;
        return Ok(Reply::HistoryInputRead(chunk));
    }
    if let Some(config) = fields.0.get("config") {
        if fields.0.len() != 1 {
            return Err(BridgeError::protocol(
                "unexpected configuration result fields",
            ));
        }
        let view: Box<ConfigView> = decode_config(config)?;
        view.validate()?;
        return Ok(Reply::ConfigGet(view));
    }
    if let Some(receipt) = fields.0.get("config_write") {
        if fields.0.len() != 1 || frame_size > MAX_RECEIPT {
            return Err(BridgeError::protocol("invalid configuration receipt frame"));
        }
        let receipt: ConfigWriteReceipt = decode_config(receipt)?;
        if receipt.saved_revision.is_empty() {
            return Err(BridgeError::protocol("missing saved revision"));
        }
        return Ok(Reply::ConfigWrite(receipt));
    }
    let reply = if fields.0.is_empty() {
        if frame_size > MAX_RECEIPT {
            return Err(BridgeError::protocol("oversized empty receipt"));
        }
        Reply::Empty
    } else if fields.0.contains_key("model_rule") {
        Reply::ModelRuleGet(fields.take("model_rule")?)
    } else if fields.0.contains_key("model_rule_preview") {
        Reply::ModelRulePreview(fields.take("model_rule_preview")?)
    } else if fields.0.contains_key("model_rule_saved") {
        if frame_size > MAX_RECEIPT {
            return Err(BridgeError::protocol("oversized model rule receipt"));
        }
        Reply::ModelRuleSave(fields.take("model_rule_saved")?)
    } else if let Some(report) = fields.0.remove("provider_probe") {
        Reply::ProviderProbe(inspection_report(&report, ProviderProbeReport::valid)?)
    } else if let Some(report) = fields.0.remove("provider_models_discover") {
        Reply::ProviderModelsDiscover(inspection_report(
            &report,
            ProviderModelsDiscoverReport::valid,
        )?)
    } else if let Some(report) = fields.0.remove("preset_models_discover") {
        Reply::PresetModelsDiscover(inspection_report(
            &report,
            PresetModelsDiscoverReport::valid,
        )?)
    } else if let Some(report) = fields.0.remove("model_metadata_refresh") {
        Reply::ModelMetadataRefresh(inspection_report(
            &report,
            ModelMetadataRefreshReport::valid,
        )?)
    } else if let Some(report) = fields.0.remove("official_cli_check") {
        Reply::OfficialCliCheck(inspection_report(&report, OfficialCliCheckReport::valid)?)
    } else if let Some(report) = fields.0.remove("official_quota_read") {
        Reply::OfficialQuotaRead(inspection_report(&report, OfficialQuotaReport::valid)?)
    } else if let Some(report) = fields.0.remove("official_account_read") {
        Reply::OfficialAccountRead(inspection_report(
            &report,
            OfficialAccountReport::valid,
        )?)
    } else if let Some(report) = fields.0.remove("official_cli_update_preview") {
        Reply::OfficialCliUpdatePreview(inspection_report(
            &report,
            OfficialCliUpdateReport::valid_preview,
        )?)
    } else if let Some(report) = fields.0.remove("official_cli_update_apply") {
        Reply::OfficialCliUpdateApply(inspection_report(
            &report,
            OfficialCliUpdateReport::valid_apply,
        )?)
    } else if let Some(report) = fields.0.remove("official_setup_check") {
        Reply::OfficialSetupCheck(inspection_report(&report, OfficialSetupCheckReport::valid)?)
    } else if let Some(report) = fields.0.remove("acp_inspect") {
        Reply::AcpInspect(inspection_report(&report, AcpInspectReport::valid)?)
    } else if let Some(report) = fields.0.remove("official_models_discover") {
        Reply::OfficialModelsDiscover(inspection_report(
            &report,
            OfficialModelsDiscoverReport::valid,
        )?)
    } else if fields.0.contains_key("roots") {
        let list: ListRootsResult = decode_json(raw)?;
        list.validate()?;
        return Ok(Reply::ListRoots(list));
    } else if fields.0.contains_key("model_usage") || fields.0.contains_key("usage") || fields.0.contains_key("runs") {
        if frame_size > MAX_PAYLOAD {
            return Err(BridgeError::protocol("oversized execution index result"));
        }
        if fields.0.contains_key("model_usage") {
            decode_json::<UniqueKeys>(raw)?;
            let page: ModelUsagePage = decode_json(raw)?;
            page.validate()?;
            return Ok(Reply::ModelUsage(page));
        }
        if fields.0.contains_key("usage") {
            let page: UsagePage = decode_json(raw)?;
            page.validate()?;
            return Ok(Reply::ProfileUsage(page));
        }
        let page: WorkflowRunsPage = decode_json(raw)?;
        page.validate()?;
        return Ok(Reply::ListWorkflowRuns(page));
    } else if fields.0.contains_key("workspaces") || fields.0.contains_key("sessions") {
        if frame_size > MAX_PAYLOAD {
            return Err(BridgeError::protocol(
                "workspace index frame including its header exceeds 1 MiB",
            ));
        }
        // Serde diagnostics may quote an untrusted path or title.
        let invalid = |_| BridgeError::protocol("invalid workspace index result");
        if fields.0.contains_key("workspaces") {
            let page: ListWorkspacesResult = decode_json(raw).map_err(invalid)?;
            page.validate()?;
            return Ok(Reply::ListWorkspaces(page));
        }
        let page: ListSessionsResult = decode_json(raw).map_err(invalid)?;
        page.validate()?;
        return Ok(Reply::ListSessions(page));
    } else if fields.0.contains_key("root_view") {
        let view: RootView = fields.take("root_view")?;
        view.validate()?;
        Reply::RootView(view)
    } else if fields.0.contains_key("catalog") {
        let page: CatalogPage = fields.take("catalog")?;
        page.validate()?;
        Reply::ConfigCatalog(page)
    } else if fields.0.contains_key("interaction") {
        let detail: InteractionDetail = fields.take("interaction")?;
        if detail.media.is_some() && frame_size > MAX_PAYLOAD {
            return Err(BridgeError::protocol("oversized media interaction"));
        }
        detail.validate()?;
        Reply::Interaction(detail)
    } else if fields.0.contains_key("handoff") {
        let record: Option<TurnHandoff> = fields.take("handoff")
            .map_err(|_| BridgeError::protocol("invalid handoff receipt"))?;
        if record.as_ref().is_some_and(|r| !r.valid()) {
            return Err(BridgeError::protocol("invalid handoff receipt"));
        }
        Reply::TurnHandoff(record)
    } else if fields.0.contains_key("tree_id") {
        if frame_size > MAX_RECEIPT {
            return Err(BridgeError::protocol("oversized start_turn receipt"));
        }
        return decode_json(raw)
            .map(Reply::StartTurn)
            .map_err(|_| BridgeError::protocol("invalid start_turn receipt"));
    } else if fields.0.contains_key("mode") {
        return Ok(Reply::Subscribe(decode_json(raw)?));
    } else {
        return Err(BridgeError::protocol("unknown result value"));
    };
    fields.finish()?;
    Ok(reply)
}

fn decode_error(fields: &mut Fields) -> BridgeResult<BridgeError> {
    let code: String = fields.take("code")?;
    let request_id: Option<RequestId> = fields.optional("request_id")?;
    let detail: Option<String> = fields.optional("detail")?;
    let supported_major = fields.optional("supported_major")?;
    let failure = fields.optional("failure")?;
    if failure.is_some() && (request_id.is_none() || matches!(code.as_str(), "cancelled" | "core_closing")) {
        return Err(BridgeError::protocol("invalid command failure"));
    }
    let scope_valid = match code.as_str() {
        "version_mismatch" => request_id.is_none() && supported_major.is_some(),
        "protocol_error" => supported_major.is_none(),
        _ => supported_major.is_none() && request_id.is_some(),
    };
    if !token(&code)
        || !scope_valid
        || code == "workflow_invalid" && detail.is_some()
        || detail
            .as_ref()
            .is_some_and(|text| request_id.is_none() || text.is_empty())
    {
        return Err(BridgeError::protocol("invalid error frame"));
    }
    Ok(BridgeError {
        code,
        request_id,
        detail,
        supported_major,
        diagnostic: None,
        failure,
    })
}

struct UniqueKeys<const EVENT: bool = false>;

impl<'de, const EVENT: bool> Deserialize<'de> for UniqueKeys<EVENT> {
    fn deserialize<D: Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        deserializer.deserialize_any(Self)
    }
}

impl<'de, const EVENT: bool> Visitor<'de> for UniqueKeys<EVENT> {
    type Value = Self;

    fn expecting(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
        out.write_str("a JSON value with unique object keys")
    }

    fn visit_map<A: MapAccess<'de>>(self, mut map: A) -> Result<Self, A::Error> {
        let mut seen = HashSet::new();
        while let Some(key) = map.next_key::<String>()? {
            // The negotiated extension is a sibling of payload. No payload
            // (including a base frame on a restricted connection) can carry it.
            if EVENT && matches!(key.as_str(), "candidate" | "candidate_count" | "candidate_exhausted"
                | "session_binding" | "initial_prompt" | "fallbacks")
            {
                return Err(de::Error::custom("private event payload field"));
            }
            if !seen.insert(key) {
                return Err(de::Error::custom("duplicate event payload key"));
            }
            map.next_value::<Self>()?;
        }
        Ok(self)
    }

    fn visit_seq<A: SeqAccess<'de>>(self, mut seq: A) -> Result<Self, A::Error> {
        while seq.next_element::<Self>()?.is_some() {}
        Ok(self)
    }

    fn visit_bool<E: de::Error>(self, _: bool) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_i64<E: de::Error>(self, _: i64) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_u64<E: de::Error>(self, _: u64) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_f64<E: de::Error>(self, _: f64) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_str<E: de::Error>(self, _: &str) -> Result<Self, E> {
        Ok(self)
    }
    fn visit_unit<E: de::Error>(self) -> Result<Self, E> {
        Ok(self)
    }
}
