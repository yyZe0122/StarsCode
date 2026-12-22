use std::collections::{HashMap, VecDeque};
use std::future::Future;
use std::os::windows::io::{AsRawHandle, OwnedHandle};
use std::path::PathBuf;
use std::sync::{Arc, Mutex};

use serde::Serialize;
use tokio::sync::{Mutex as AsyncMutex, Notify, mpsc, oneshot, watch};
use windows_sys::Win32::Foundation::WAIT_TIMEOUT;
use windows_sys::Win32::System::Threading::WaitForSingleObject;

use crate::client::{
    Client, ExchangeError, Feed, FrameCharge, FrozenRequest, StreamData, StreamFrame,
};
use crate::endpoint::Endpoint;
use crate::wire::types::*;
use crate::wire::{Command, Reply, MAX_INFLIGHT_BATCHES};

mod inspection;
mod logs;
mod workflow;
pub use workflow::WorkflowFrame;

#[derive(Debug, Clone, Serialize)]
#[serde(tag = "status", rename_all = "snake_case")]
pub enum ConnectionState {
    Disconnected { error: Option<BridgeError> },
    Connecting,
    Connected { negotiated: Negotiated },
    Closed,
}

#[derive(Debug, Serialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum SubscriptionFrame {
    Boundary {
        subscription_id: RequestId,
        boundary: SubscriptionBoundary,
        after_seq: Sequence,
    },
    Event {
        subscription_id: RequestId,
        tree_id: CoreId,
        event: TreeEvent,
    },
    EventsBatch {
        subscription_id: RequestId,
        tree_id: CoreId,
        events: Vec<TreeEvent>,
    },
    Snapshot {
        subscription_id: RequestId,
        snapshot: TreeSnapshot,
        /// The separately fetched run binding, at its own committed head.
        root_view: Box<RootView>,
    },
    Ended {
        subscription_id: RequestId,
        error: Option<BridgeError>,
    },
}

impl SubscriptionFrame {
    /// One boundary, the application window and a reserved terminal slot.
    pub fn channel() -> (mpsc::Sender<Self>, mpsc::Receiver<Self>) {
        mpsc::channel(MAX_INFLIGHT_BATCHES + 2)
    }
}

#[derive(Serialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum LogsFrame {
    Ended {
        subscription_id: RequestId,
        error: Option<BridgeError>,
    },
    #[serde(untagged)]
    Push(LogsPush),
}

/// One native window's Core connection and subscription lifetime.
pub struct Bridge {
    inner: Arc<Inner>,
}

// Window-local evidence from the read-only recovery of one reserved write.
// The Core error frame stays closed and cannot supply this field.
#[derive(Debug, Serialize)]
pub struct WriteFailure {
    #[serde(flatten)]
    pub error: BridgeError,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub accepted_run_id: Option<CoreId>,
}

impl From<BridgeError> for WriteFailure {
    fn from(error: BridgeError) -> Self {
        Self {
            error,
            accepted_run_id: None,
        }
    }
}

impl From<WriteFailure> for BridgeError {
    fn from(failure: WriteFailure) -> Self {
        failure.error
    }
}

impl Bridge {
    /// The native host supplies the trusted absolute executable path.
    pub fn new(executable: PathBuf) -> BridgeResult<Self> {
        Ok(Self::with_endpoint(
            Endpoint::from_environment()?,
            executable,
        ))
    }

    /// Native setup can explicitly supply a configuration directory.
    pub fn with_config_directory(config_dir: &str, executable: PathBuf) -> BridgeResult<Self> {
        Ok(Self::with_endpoint(
            Endpoint::resolve(config_dir)?,
            executable,
        ))
    }

    #[cfg(test)]
    pub(crate) fn with_fixture_core(
        config_dir: &str,
        executable: &std::path::Path,
        pair: &crate::endpoint::FixtureCorePair,
    ) -> BridgeResult<Self> {
        let mut endpoint = Endpoint::resolve(config_dir)?;
        endpoint.fixture_pair = Some(pair.clone());
        Ok(Self::with_endpoint(endpoint, executable.to_owned()))
    }

    fn with_endpoint(endpoint: Endpoint, executable: PathBuf) -> Self {
        let (state, _) = watch::channel(ConnectionState::Disconnected { error: None });
        Self {
            inner: Arc::new(Inner {
                endpoint: Arc::new(endpoint),
                executable,
                connect_gate: AsyncMutex::new(()),
                logs_gate: Arc::default(),
                slot: Mutex::new(LinkSlot::default()),
                state,
                views: Mutex::new(HashMap::new()),
                subscriptions: Mutex::new(HashMap::new()),
            }),
        }
    }

    /// An ordinary reconnect is dial-only. An aborted update resets the initial
    /// dial because the paired Core may already have exited normally.
    pub async fn connect(&self) -> BridgeResult<Negotiated> {
        Ok(self.inner.connect(None).await?.negotiated.clone())
    }

    /// The receiver provides the current state and subsequent connection changes.
    pub fn connection_state(&self) -> watch::Receiver<ConnectionState> {
        self.inner.state.subscribe()
    }

    /// Only the native host supplies the current user's LocalAppData directory.
    pub fn workflow_global_workspace(
        &self,
        local: &std::path::Path,
        prepare: bool,
    ) -> std::io::Result<(PathBuf, bool)> {
        self.inner
            .endpoint
            .workflow_workspace(local, &self.inner.executable, prepare)
    }

    /// Releases IPC and subscriptions. Core owns the lifetime of running turns.
    pub fn close(&self) {
        self.inner.close();
    }

    /// Retain the exact process object authenticated on this physical main pipe.
    pub fn update_peer(&self, instance: &CoreId) -> BridgeResult<Arc<OwnedHandle>> {
        let client = self.inner.current()?;
        if client.negotiated.mode != Mode::Persistent || &client.negotiated.instance_id != instance
        {
            return Err(BridgeError::local("instance_changed", ""));
        }
        Ok(client.server.clone())
    }

    /// The page keeps its logical connection generation while waiting, so
    /// only its own update ticket can still cancel. No IPC can use this slot.
    pub fn pause_for_update(&self, server: &Arc<OwnedHandle>) -> BridgeResult<()> {
        let mut slot = self.inner.slot.lock().unwrap();
        let client = slot.current()?;
        if !Arc::ptr_eq(&client.server, server)
            || !matches!(&*self.inner.state.borrow(), ConnectionState::Connected { negotiated }
                if negotiated == &client.negotiated)
            || unsafe { WaitForSingleObject(server.as_raw_handle(), 0) } != WAIT_TIMEOUT
        {
            return Err(BridgeError::local("instance_changed", ""));
        }
        slot.update_pause = Some(client.pause_for_update()?);
        self.inner.release(&mut slot);
        Ok(())
    }

    pub fn resume_after_update(&self) {
        let mut slot = self.inner.slot.lock().unwrap();
        if !slot.closed && slot.update_pause.take().is_some() {
            self.inner
                .state
                .send_replace(ConnectionState::Disconnected { error: None });
        }
    }

    pub fn update_endpoint_absent(&self) -> bool {
        self.inner.endpoint.absent()
    }

    pub fn update_endpoint_key(&self) -> &str {
        self.inner.endpoint.key()
    }

    pub fn update_user_sid() -> std::io::Result<String> {
        Endpoint::user_sid()
    }

    /// Resolve the existing user directory without creating it. Both the staged
    /// updater and the restarted desktop must see the original endpoint.
    pub fn update_environment_key() -> BridgeResult<String> {
        Ok(Endpoint::environment(false)?.key().to_owned())
    }

    pub fn update_directory(path: &std::path::Path) -> std::io::Result<String> {
        Endpoint::update_directory(path)
    }

    pub fn environment_endpoint_absent(expected: &str) -> bool {
        Endpoint::environment(false).is_ok_and(|ep| ep.key() == expected && ep.absent())
    }

    pub fn after_update(executable: PathBuf, expected: &str) -> BridgeResult<Self> {
        let endpoint = Endpoint::environment(false)?;
        if endpoint.key() != expected {
            return Err(BridgeError::local(
                "invalid_config_directory",
                "update identity changed",
            ));
        }
        Ok(Self::with_endpoint(endpoint, executable))
    }

    pub async fn get_command_receipt(
        &self,
        params: GetCommandReceiptParams,
    ) -> BridgeResult<GetCommandReceiptResult> {
        let client = self.inner.current()?;
        let start = params.method == "start_turn";
        if start && client.negotiated.instance_id != params.origin_instance {
            return Err(BridgeError::local(
                "instance_changed",
                "original instance required",
            ));
        }
        let Reply::GetCommandReceipt(result) =
            client.query(Command::GetCommandReceipt(params)).await?
        else {
            unreachable!()
        };
        if start && !Arc::ptr_eq(&client, &self.inner.current()?) {
            return Err(BridgeError::local("instance_changed", "connection changed"));
        }
        Ok(result)
    }

    pub async fn list_roots(&self, params: ListRootsParams) -> BridgeResult<ListRootsResult> {
        let Reply::ListRoots(result) = self.query(Command::ListRoots(params)).await? else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn list_workspaces(
        &self,
        params: ListWorkspacesParams,
    ) -> BridgeResult<ListWorkspacesResult> {
        let Reply::ListWorkspaces(page) = self
            .query(Command::ListWorkspaces(params))
            .await
            .map_err(index_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn list_sessions(
        &self,
        params: ListSessionsParams,
    ) -> BridgeResult<ListSessionsResult> {
        let Reply::ListSessions(page) = self
            .query(Command::ListSessions(params))
            .await
            .map_err(index_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn model_usage(&self, params: ModelUsageParams) -> BridgeResult<ModelUsagePage> {
        let Reply::ModelUsage(page) = self
            .query(Command::ModelUsage(params))
            .await
            .map_err(index_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn profile_usage(&self, params: ProfileUsageParams) -> BridgeResult<UsagePage> {
        let Reply::ProfileUsage(page) = self
            .query(Command::ProfileUsage(params))
            .await
            .map_err(index_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn list_workflow_runs(
        &self,
        params: ListWorkflowRunsParams,
    ) -> BridgeResult<WorkflowRunsPage> {
        let Reply::ListWorkflowRuns(page) = self
            .query(Command::ListWorkflowRuns(params))
            .await
            .map_err(index_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn list_workflow_sessions(
        &self,
        params: ListWorkflowSessionsParams,
    ) -> BridgeResult<WorkflowSessionsPage> {
        let Reply::ListWorkflowSessions(page) = self
            .query(Command::ListWorkflowSessions(params))
            .await
            .map_err(index_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    fn workspace_git_client(
        &self,
        instance: &CoreId,
        capability: Capability,
    ) -> BridgeResult<Arc<Client>> {
        let client = self.inner.current().map_err(workspace_diff_error)?;
        let error = |code| workspace_diff_error(BridgeError::local(code, ""));
        if &client.negotiated.instance_id != instance {
            return Err(error("instance_changed"));
        }
        if client.negotiated.mode != Mode::Persistent || !client.negotiated.supports(capability) {
            return Err(error("unsupported_command"));
        }
        Ok(client)
    }

    async fn checkpoint_request(
        &self,
        instance: &CoreId,
        command: Command,
    ) -> BridgeResult<CheckpointReply> {
        let client = self.inner.current()?;
        if &client.negotiated.instance_id != instance {
            return Err(BridgeError::local("instance_changed", ""));
        }
        let result = if matches!(
            command,
            Command::RewindApply(_) | Command::WorkflowGateAnswer(_)
        ) {
            let request = FrozenRequest::new(&client.negotiated, command)?;
            self.send_write(client.clone(), request)
                .await
                .map_err(ExchangeError::into_error)
        } else {
            let result = client.query(command).await;
            if !Arc::ptr_eq(&client, &self.inner.current()?) {
                return Err(BridgeError::local("instance_changed", ""));
            }
            result
        };
        match result {
            Ok(Reply::Checkpoint(page)) => Ok(page),
            Ok(_) => Err(BridgeError::protocol("unexpected checkpoint reply")),
            Err(mut err) => {
                err.detail = None;
                err.failure = None;
                err.diagnostic = None;
                Err(err)
            }
        }
    }

    pub async fn turn_diff(
        &self,
        instance: &CoreId,
        params: TurnDiffParams,
    ) -> BridgeResult<CheckpointReply> {
        self.checkpoint_request(instance, Command::TurnDiff(params))
            .await
    }

    pub async fn rewind_preview(
        &self,
        instance: &CoreId,
        params: RewindPreviewParams,
    ) -> BridgeResult<CheckpointReply> {
        self.checkpoint_request(instance, Command::RewindPreview(params))
            .await
    }

    pub async fn rewind_apply(
        &self,
        instance: &CoreId,
        params: RewindApplyParams,
    ) -> BridgeResult<CheckpointReply> {
        self.checkpoint_request(instance, Command::RewindApply(params))
            .await
    }

    pub async fn workflow_gate_preview(
        &self,
        instance: &CoreId,
        params: WorkflowGatePreviewParams,
    ) -> BridgeResult<CheckpointReply> {
        self.checkpoint_request(instance, Command::WorkflowGatePreview(params))
            .await
    }

    pub async fn workflow_gate_answer(
        &self,
        instance: &CoreId,
        params: WorkflowGateAnswerParams,
    ) -> BridgeResult<CheckpointReply> {
        self.checkpoint_request(instance, Command::WorkflowGateAnswer(params))
            .await
    }

    async fn root_worktree_request(
        &self,
        instance: &CoreId,
        command: Command,
    ) -> BridgeResult<Reply> {
        let client = self.workspace_git_client(instance, Capability::Core)?;
        if matches!(command, Command::RootWorktreeCreate(_) | Command::RootWorktreeClean(_)) {
            let request = FrozenRequest::new(&client.negotiated, command).map_err(root_worktree_error)?;
            return self.send_write(client, request).await
                .map_err(|error| root_worktree_error(error.into_error()));
        }
        let reply = client.query(command).await.map_err(root_worktree_error)?;
        if !Arc::ptr_eq(&client, &self.inner.current().map_err(root_worktree_error)?) {
            return Err(root_worktree_error(BridgeError::local("instance_changed", "")));
        }
        Ok(reply)
    }

    pub async fn root_worktree_branches(
        &self,
        instance: &CoreId,
        params: RootWorktreeBranchesParams,
    ) -> BridgeResult<RootWorktreeListing> {
        let Reply::RootWorktreeBranches(value) = self
            .root_worktree_request(instance, Command::RootWorktreeBranches(params)).await?
        else { unreachable!() };
        Ok(value)
    }

    pub async fn root_worktree_create(
        &self,
        instance: &CoreId,
        params: RootWorktreeCreateParams,
    ) -> BridgeResult<RootWorktreeCreated> {
        let Reply::RootWorktreeCreate(value) = self
            .root_worktree_request(instance, Command::RootWorktreeCreate(params)).await?
        else { unreachable!() };
        Ok(value)
    }

    pub async fn root_worktree_diff(
        &self,
        instance: &CoreId,
        params: RootWorktreeDiffParams,
    ) -> BridgeResult<RootWorktreeDiffPage> {
        let Reply::RootWorktreeDiff(value) = self
            .root_worktree_request(instance, Command::RootWorktreeDiff(params)).await?
        else { unreachable!() };
        Ok(value)
    }

    pub async fn root_worktree_clean(
        &self,
        instance: &CoreId,
        params: RootWorktreeCleanParams,
    ) -> BridgeResult<RootWorktreeCleaned> {
        let Reply::RootWorktreeClean(value) = self
            .root_worktree_request(instance, Command::RootWorktreeClean(params)).await?
        else { unreachable!() };
        Ok(value)
    }

    pub async fn workspace_diff(
        &self,
        instance: &CoreId,
        params: &str,
    ) -> BridgeResult<WorkspaceDiffPage> {
        let client = self.workspace_git_client(instance, Capability::Inspection)?;
        // Decode only after checking the ACK of the client that will send this query.
        let params = serde_json::from_str(params)
            .map_err(|_| workspace_diff_error(BridgeError::protocol("")))?;
        let Reply::WorkspaceDiff(page) = client
            .query(Command::WorkspaceDiff(params))
            .await
            .map_err(workspace_diff_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub fn verified_session_workspace(
        &self,
        instance: &CoreId,
        tree_id: &CoreId,
        workspace: &str,
    ) -> bool {
        let Ok(client) = self.inner.current() else {
            return false;
        };
        if &client.negotiated.instance_id != instance {
            return false;
        }
        self.inner
            .subscriptions
            .lock()
            .unwrap()
            .values()
            .any(|sub| {
                !sub.workflow
                    && sub.tree == *tree_id
                    && sub.workspace == workspace
                    && Arc::ptr_eq(&sub.client, &client)
            })
    }

    pub async fn workspace_git_summary(
        &self,
        instance: &CoreId,
        params: &str,
    ) -> BridgeResult<WorkspaceGitSummaryPage> {
        let client = self.workspace_git_client(instance, Capability::Inspection)?;
        let params = serde_json::from_str(params)
            .map_err(|_| workspace_diff_error(BridgeError::protocol("")))?;
        let Reply::WorkspaceGitSummary(page) = client
            .query(Command::WorkspaceGitSummary(params))
            .await
            .map_err(workspace_diff_error)?
        else {
            unreachable!()
        };
        if !Arc::ptr_eq(&client, &self.inner.current().map_err(workspace_diff_error)?) {
            return Err(workspace_diff_error(BridgeError::local("instance_changed", "")));
        }
        Ok(page)
    }

    pub fn reserve_session_write(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| client.reserve_write(Capability::Core, method, instance))
            .map_err(session_manage_error)
    }

    pub async fn rename_root(
        &self,
        ticket: RequestId,
        params: RenameRootParams,
    ) -> BridgeResult<()> {
        self.session_write(ticket, Command::RenameRoot(params))
            .await
    }

    pub async fn delete_root(
        &self,
        ticket: RequestId,
        params: DeleteRootParams,
    ) -> BridgeResult<()> {
        self.session_write(ticket, Command::DeleteRoot(params))
            .await
    }

    pub async fn set_root_archived(
        &self,
        ticket: RequestId,
        params: SetRootArchivedParams,
    ) -> BridgeResult<()> {
        self.session_write(ticket, Command::SetRootArchived(params))
            .await
    }

    pub async fn set_root_pinned(
        &self,
        ticket: RequestId,
        params: SetRootPinnedParams,
    ) -> BridgeResult<()> {
        self.session_write(ticket, Command::SetRootPinned(params))
            .await
    }

    pub async fn resolve_root_run(
        &self,
        ticket: RequestId,
        params: ResolveRootRunParams,
    ) -> BridgeResult<()> {
        self.session_write(ticket, Command::ResolveRootRun(params))
            .await
    }

    pub fn reserve_steering(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| client.reserve_write(Capability::Core, method, instance))
            .map_err(steering_error)
    }

    pub async fn steer_turn(
        &self,
        ticket: RequestId,
        params: SteerTurnParams,
    ) -> BridgeResult<SteerTurnResult> {
        let Reply::SteerTurn(result) = self
            .submit_write(ticket, Command::SteerTurn(params), steering_error)
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn withdraw_steer(
        &self,
        ticket: RequestId,
        params: WithdrawSteerParams,
    ) -> BridgeResult<()> {
        self.submit_write(ticket, Command::WithdrawSteer(params), steering_error)
            .await?;
        Ok(())
    }

    pub async fn get_turn_steers(
        &self,
        params: GetTurnSteersParams,
    ) -> BridgeResult<TurnSteersResult> {
        let Reply::TurnSteers(result) = self.history_page(Command::GetTurnSteers(params)).await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub fn reserve_task_cancel(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| client.reserve_write(Capability::Core, method, instance))
            .map_err(session_manage_error)
    }

    /// The receipt confirms acceptance. Only committed events establish the final state.
    pub async fn cancel_task(
        &self,
        ticket: RequestId,
        params: CancelTaskParams,
    ) -> BridgeResult<()> {
        self.session_write(ticket, Command::CancelTask(params))
            .await
    }

    async fn session_write(&self, ticket: RequestId, command: Command) -> BridgeResult<()> {
        let Reply::Empty = self
            .submit_write(ticket, command, session_manage_error)
            .await?
        else {
            unreachable!()
        };
        Ok(())
    }

    pub async fn root_view(&self, params: RootViewParams) -> BridgeResult<RootView> {
        let client = self.inner.current()?;
        let workspace = params.workspace.clone();
        let root = read_root_view(&client, params).await?;
        let mut views = self.inner.views.lock().unwrap();
        if client.error().is_none() {
            views.insert(
                root.tree_id.clone(),
                ViewAnchor {
                    workspace,
                    instance: client.negotiated.instance_id.clone(),
                    head: root.head_seq,
                },
            );
        }
        Ok(root)
    }

    pub async fn root_history(&self, params: RootHistoryParams) -> BridgeResult<RootHistoryPage> {
        let Reply::RootHistory(result) = self.history_page(Command::RootHistory(params)).await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn root_turns(&self, params: RootTurnsParams) -> BridgeResult<RootTurnsPage> {
        let Reply::RootTurns(page) = self.history_page(Command::RootTurns(params)).await? else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn root_turn_items(
        &self,
        params: RootTurnItemsParams,
    ) -> BridgeResult<RootTurnItemsPage> {
        let Reply::RootTurnItems(page) = self.history_page(Command::RootTurnItems(params)).await?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn turn_rules(
        &self,
        instance: &CoreId,
        params: TurnRulesParams,
    ) -> BridgeResult<TurnRulesResult> {
        let Reply::TurnRules(page) = self.read_turn(instance, Command::TurnRules(params)).await?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn turn_usage(
        &self,
        instance: &CoreId,
        params: TurnUsageParams,
    ) -> BridgeResult<TurnUsagePage> {
        let Reply::TurnUsage(page) = self.read_turn(instance, Command::TurnUsage(params)).await?
        else {
            unreachable!()
        };
        Ok(page)
    }

    async fn read_turn(&self, instance: &CoreId, command: Command) -> BridgeResult<Reply> {
        let clean = |error| BridgeError {
            detail: None,
            ..BridgeError::local(&history_error(error).code, "")
        };
        let client = self.inner.current().map_err(clean)?;
        if &client.negotiated.instance_id != instance {
            return Err(clean(BridgeError::local("instance_changed", "")));
        }
        let page = client.query(command).await.map_err(clean)?;
        if !Arc::ptr_eq(&client, &self.inner.current().map_err(clean)?) {
            return Err(clean(BridgeError::local("instance_changed", "")));
        }
        Ok(page)
    }

    pub async fn task_history(&self, params: TaskHistoryParams) -> BridgeResult<TaskHistoryPage> {
        let Reply::TaskHistory(page) = self.history_page(Command::TaskHistory(params)).await?
        else {
            unreachable!()
        };
        Ok(page)
    }

    async fn history_page(&self, command: Command) -> BridgeResult<Reply> {
        let client = self.inner.current().map_err(history_error)?;
        let reply = client.query(command).await.map_err(history_error)?;
        // The reply may already have left the router when a new ACK retires
        // this connection. Never deliver its projection under the new grant.
        if !Arc::ptr_eq(&client, &self.inner.current().map_err(history_error)?) {
            return Err(history_error(BridgeError::local("not_connected", "")));
        }
        Ok(reply)
    }

    pub async fn history_input_read(
        &self,
        params: HistoryInputReadParams,
    ) -> BridgeResult<HistoryInputReadResult> {
        let Reply::HistoryInputRead(result) = self
            .query(Command::HistoryInputRead(params))
            .await
            .map_err(history_error)?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn config_catalog(&self, params: ConfigCatalogParams) -> BridgeResult<CatalogPage> {
        let Reply::ConfigCatalog(page) = self.query(Command::ConfigCatalog(params)).await? else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn config_get(&self, params: ConfigGetParams) -> BridgeResult<ConfigView> {
        let Reply::ConfigGet(view) = self
            .query(Command::ConfigGet(params))
            .await
            .map_err(config_error)?
        else {
            unreachable!()
        };
        Ok(*view)
    }

    pub async fn mcp_probe(&self, instance: &CoreId, params: McpProbeParams) -> BridgeResult<McpProbeReport> {
        let client = self.inner.current().map_err(inspection_error)?;
        if &client.negotiated.instance_id != instance {
            return Err(inspection_error(BridgeError::local("instance_changed", "")));
        }
        let Reply::ConfigGet(view) = client.query(Command::McpProbe(params)).await.map_err(inspection_error)? else {
            unreachable!()
        };
        if !Arc::ptr_eq(&client, &self.inner.current().map_err(inspection_error)?) {
            return Err(inspection_error(BridgeError::local("not_connected", "")));
        }
        view.mcp_probe.ok_or_else(|| BridgeError::protocol("missing MCP probe result"))
    }

    async fn query_model_rule(&self, instance: &CoreId, command: Command) -> BridgeResult<Reply> {
        let client = self.inner.current().map_err(model_rule_error)?;
        if &client.negotiated.instance_id != instance {
            return Err(model_rule_error(BridgeError::local("instance_changed", "")));
        }
        client.query(command).await.map_err(model_rule_error)
    }

    pub async fn model_rule_get(
        &self,
        instance: &CoreId,
        params: ModelRuleTarget,
    ) -> BridgeResult<ModelRuleView> {
        let Reply::ModelRuleGet(view) = self
            .query_model_rule(instance, Command::ModelRuleGet(params))
            .await?
        else {
            unreachable!()
        };
        Ok(view)
    }

    pub async fn model_rule_preview(
        &self,
        instance: &CoreId,
        params: ModelRuleDraft,
    ) -> BridgeResult<ModelRuleSummary> {
        let Reply::ModelRulePreview(summary) = self
            .query_model_rule(instance, Command::ModelRulePreview(params))
            .await?
        else {
            unreachable!()
        };
        Ok(summary)
    }

    pub fn reserve_model_rule_save(&self, instance: &CoreId) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| {
                client.reserve_write(Capability::Profiles, "model_rule_save", instance)
            })
            .map_err(model_rule_error)
    }

    pub async fn model_rule_save(
        &self,
        ticket: RequestId,
        params: ModelRuleSaveParams,
    ) -> BridgeResult<ModelRuleReceipt> {
        let Reply::ModelRuleSave(receipt) = self
            .submit_write(ticket, Command::ModelRuleSave(params), model_rule_error)
            .await?
        else {
            unreachable!()
        };
        Ok(receipt)
    }

    pub fn reserve_config_write(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| client.reserve_write(Capability::Profiles, method, instance))
            .map_err(config_error)
    }

    pub async fn config_init(
        &self,
        ticket: RequestId,
        params: ConfigInitParams,
    ) -> BridgeResult<ConfigWriteReceipt> {
        self.config_write(ticket, Command::ConfigInit(Box::new(params)))
            .await
    }

    pub async fn config_apply(
        &self,
        ticket: RequestId,
        params: ConfigApplyParams,
    ) -> BridgeResult<ConfigWriteReceipt> {
        self.config_write(ticket, Command::ConfigApply(params))
            .await
    }

    pub async fn credential_set(
        &self,
        ticket: RequestId,
        params: CredentialSetParams,
    ) -> BridgeResult<ConfigWriteReceipt> {
        self.config_write(ticket, Command::CredentialSet(params))
            .await
    }

    pub async fn credential_delete(
        &self,
        ticket: RequestId,
        params: CredentialDeleteParams,
    ) -> BridgeResult<ConfigWriteReceipt> {
        self.config_write(ticket, Command::CredentialDelete(params))
            .await
    }

    async fn config_write(
        &self,
        ticket: RequestId,
        command: Command,
    ) -> BridgeResult<ConfigWriteReceipt> {
        let Reply::ConfigWrite(receipt) = self.submit_write(ticket, command, config_error).await?
        else {
            unreachable!()
        };
        Ok(receipt)
    }

    pub async fn profiles_list(
        &self,
        params: ProfilesListParams,
    ) -> BridgeResult<ProfilesListResult> {
        let Reply::ProfilesList(page) = self
            .query(Command::ProfilesList(params))
            .await
            .map_err(profile_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn profile_get(&self, params: ProfileGetParams) -> BridgeResult<ProfileGetResult> {
        let client = self.inner.current().map_err(profile_error)?;
        let Reply::ProfileGet(detail) = client
            .query(Command::ProfileGet(params))
            .await
            .map_err(profile_error)?
        else {
            unreachable!()
        };
        if detail.profile.uses_candidates()
            && !client.negotiated.supports(Capability::Profiles)
        {
            return Err(profile_error(BridgeError::local(
                "unsupported_command",
                "profile candidates require profiles",
            )));
        }
        Ok(*detail)
    }

    pub fn reserve_profile_write(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| {
                client.reserve_write(Capability::Profiles, method, instance)
            })
            .map_err(profile_error)
    }

    pub async fn profile_save(
        &self,
        ticket: RequestId,
        params: ProfileSaveParams,
    ) -> BridgeResult<ProfileWriteReceipt> {
        self.profile_write(ticket, Command::ProfileSave(Box::new(params)))
            .await
    }

    pub async fn profile_archive(
        &self,
        ticket: RequestId,
        params: ProfileArchiveParams,
    ) -> BridgeResult<ProfileWriteReceipt> {
        self.profile_write(ticket, Command::ProfileArchive(params))
            .await
    }

    pub async fn profile_delete(
        &self,
        ticket: RequestId,
        params: ProfileDeleteParams,
    ) -> BridgeResult<ProfileWriteReceipt> {
        self.profile_write(ticket, Command::ProfileDelete(params))
            .await
    }

    async fn profile_write(
        &self,
        ticket: RequestId,
        command: Command,
    ) -> BridgeResult<ProfileWriteReceipt> {
        let Reply::ProfileWrite(receipt) =
            self.submit_write(ticket, command, profile_error).await?
        else {
            unreachable!()
        };
        Ok(receipt)
    }

    pub async fn profile_preflight(
        &self,
        params: ProfilePreflightParams,
    ) -> BridgeResult<ProfilePreflightResult> {
        let Reply::ProfilePreflight(result) = self
            .query(Command::ProfilePreflight(params))
            .await
            .map_err(profile_use_error)?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn workflows_list(
        &self,
        params: WorkflowsListParams,
    ) -> BridgeResult<WorkflowsListResult> {
        let Reply::WorkflowsList(page) = self
            .query(Command::WorkflowsList(params))
            .await
            .map_err(workflow_error)?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn workflow_get(&self, params: WorkflowGetParams) -> BridgeResult<WorkflowGetResult> {
        let Reply::WorkflowGet(detail) = self
            .query(Command::WorkflowGet(params))
            .await
            .map_err(workflow_error)?
        else {
            unreachable!()
        };
        Ok(*detail)
    }

    pub fn reserve_workflow_write(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| client.reserve_write(Capability::Workflows, method, instance))
            .map_err(workflow_error)
    }

    pub async fn workflow_save(
        &self,
        ticket: RequestId,
        params: WorkflowSaveParams,
    ) -> BridgeResult<WorkflowWriteReceipt> {
        self.workflow_write(ticket, Command::WorkflowSave(Box::new(params)))
            .await
    }

    pub async fn workflow_archive(
        &self,
        ticket: RequestId,
        params: WorkflowArchiveParams,
    ) -> BridgeResult<WorkflowWriteReceipt> {
        self.workflow_write(ticket, Command::WorkflowArchive(params))
            .await
    }

    pub async fn workflow_delete(
        &self,
        ticket: RequestId,
        params: WorkflowDeleteParams,
    ) -> BridgeResult<WorkflowWriteReceipt> {
        self.workflow_write(ticket, Command::WorkflowDelete(params))
            .await
    }

    async fn workflow_write(
        &self,
        ticket: RequestId,
        command: Command,
    ) -> BridgeResult<WorkflowWriteReceipt> {
        let Reply::WorkflowWrite(receipt) =
            self.submit_write(ticket, command, workflow_error).await?
        else {
            unreachable!()
        };
        Ok(receipt)
    }

    pub async fn workflow_preflight(
        &self,
        params: WorkflowPreflightParams,
    ) -> BridgeResult<WorkflowPreflightResult> {
        let Reply::WorkflowPreflight(result) = self
            .query(Command::WorkflowPreflight(params))
            .await
            .map_err(workflow_error)?
        else {
            unreachable!()
        };
        Ok(result)
    }

    /// Opens a subscription from the applied root view. The returned ID can
    /// always be used to unsubscribe. Frame IDs change on a physical reconnect.
    pub fn subscribe_open(
        &self,
        params: SubscribeParams,
        frames: mpsc::Sender<SubscriptionFrame>,
    ) -> BridgeResult<RequestId> {
        let slot = self.inner.slot.lock().unwrap();
        let client = slot.current()?;
        let views = self.inner.views.lock().unwrap();
        let anchor = views
            .get(&params.tree_id)
            .filter(|view| {
                view.instance == client.negotiated.instance_id && view.head == params.after_seq
            })
            .ok_or_else(|| {
                BridgeError::invalid(
                    "subscribe from an applied root_view head on the current Core instance",
                )
            })?;
        self.open_stream(
            client,
            anchor.workspace.clone(),
            params.tree_id,
            params.after_seq,
            StreamSink::Tree(frames),
            true,
        )
    }

    // The caller holds the main link slot until registration is complete.
    fn open_stream(
        &self,
        client: Arc<Client>,
        workspace: String,
        tree: CoreId,
        applied: Sequence,
        frames: StreamSink,
        allow_reconnect: bool,
    ) -> BridgeResult<RequestId> {
        let id = RequestId::new()?;
        let (retire, retired) = watch::channel(false);
        let acknowledged = Arc::new(Notify::new());
        let workflow = matches!(frames, StreamSink::Workflow(_));
        let sub_tree = tree.clone();
        let sub_workspace = workspace.clone();
        let stream = SubscriptionTask {
            logical_id: id.clone(),
            tree,
            workspace,
            frames,
            retired,
            acknowledged: acknowledged.clone(),
        };
        let feed = client.register_stream(id.clone(), stream.command(applied))?;
        let mut subscriptions = self.inner.subscriptions.lock().unwrap();
        // One graph per page. Retire a superseded open even if its ID has
        // not yet reached JavaScript. Never disturb the tree routes.
        let previous = if workflow {
            let prior = subscriptions
                .iter()
                .find_map(|(id, sub)| sub.workflow.then(|| id.clone()));
            prior
                .and_then(|id| subscriptions.remove(&id))
                .map(ActiveSubscription::unsubscribe)
        } else {
            None
        };
        subscriptions.insert(
            id.clone(),
            ActiveSubscription {
                wire_id: id.clone(),
                client: client.clone(),
                tree: sub_tree,
                workspace: sub_workspace,
                workflow,
                allow_reconnect,
                applied,
                pending: VecDeque::new(),
                retire,
                acknowledged,
            },
        );
        let follow = self.inner.clone().follow(stream, id.clone(), client, feed);
        if let Some(previous) = previous {
            // Queue the previous physical unsubscribe first on the serial
            // writer. Its receipt must not block the new subscription.
            tokio::spawn(async move {
                let _ = tokio::join!(biased; previous, follow);
            });
        } else {
            tokio::spawn(follow);
        }
        Ok(id)
    }

    /// Confirms a contiguous prefix of complete deliveries on the current wire ID.
    pub fn subscribe_applied(
        &self,
        subscription_id: &RequestId,
        seq: Sequence,
    ) -> BridgeResult<()> {
        self.applied(subscription_id, seq, false)
    }

    fn applied(
        &self,
        subscription_id: &RequestId,
        seq: Sequence,
        workflow: bool,
    ) -> BridgeResult<()> {
        let mut subscriptions = self.inner.subscriptions.lock().unwrap();
        let state = subscriptions
            .values_mut()
            .find(|sub| sub.workflow == workflow && &sub.wire_id == subscription_id)
            .ok_or_else(|| {
                BridgeError::local("subscription_closed", "subscription is no longer active")
            })?;
        if state.client.error().is_some() {
            return Err(BridgeError::local(
                "subscription_closed",
                "subscription connection was lost",
            ));
        }
        if !workflow && seq != Sequence::ZERO && seq <= state.applied {
            return Ok(());
        }
        let Some(end) = state.pending.iter().position(|(last, _)| *last == seq) else {
            return Err(BridgeError::invalid("sequence was not delivered on this stream"));
        };
        if !workflow {
            state.client.applied(subscription_id, seq)?;
        }
        state.pending.drain(..=end);
        state.applied = seq;
        state.allow_reconnect = true;
        state.acknowledged.notify_one();
        Ok(())
    }

    pub async fn unsubscribe(&self, subscription_id: &RequestId) -> BridgeResult<()> {
        let active = {
            let mut subscriptions = self.inner.subscriptions.lock().unwrap();
            let logical_id = subscriptions.iter().find_map(|(id, sub)| {
                (id == subscription_id || !sub.workflow && &sub.wire_id == subscription_id)
                    .then(|| id.clone())
            });
            logical_id.and_then(|id| subscriptions.remove(&id))
        };
        if let Some(active) = active {
            active.unsubscribe().await?;
        }
        Ok(())
    }

    pub fn reserve_workflow_start(&self, instance: &CoreId) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| {
                client.reserve_write(Capability::Workflows, "workflow_start", instance)
            })
            .map_err(workflow_start_error)
    }

    pub async fn workflow_start(
        &self,
        ticket: RequestId,
        params: WorkflowStartParams,
    ) -> BridgeResult<StartTurnResult> {
        let Reply::StartTurn(result) = self
            .submit_write(ticket, Command::WorkflowStart(params), workflow_start_error)
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub fn reserve_workflow_control(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| client.reserve_write(Capability::Workflows, method, instance))
            .map_err(workflow_control_error)
    }

    pub async fn workflow_decide(
        &self,
        ticket: RequestId,
        params: WorkflowDecideParams,
    ) -> BridgeResult<()> {
        self.workflow_control(ticket, Command::WorkflowDecide(params))
            .await
    }

    pub async fn workflow_resolve_run(
        &self,
        ticket: RequestId,
        params: WorkflowResolveRunParams,
    ) -> BridgeResult<()> {
        self.workflow_control(ticket, Command::WorkflowResolveRun(params))
            .await
    }

    pub async fn workflow_supplement(
        &self,
        ticket: RequestId,
        params: WorkflowSupplementParams,
    ) -> BridgeResult<()> {
        self.workflow_control(ticket, Command::WorkflowSupplement(params))
            .await
    }

    async fn workflow_control(&self, ticket: RequestId, command: Command) -> BridgeResult<()> {
        let Reply::Empty = self
            .submit_write(ticket, command, workflow_control_error)
            .await?
        else {
            unreachable!()
        };
        Ok(())
    }

    pub fn reserve_media_upload(&self, instance: &CoreId) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| {
                client.reserve_write(Capability::Media, "media_upload", instance)
            })
            .map_err(profile_use_error)
    }

    pub async fn media_upload(
        &self,
        ticket: RequestId,
        params: MediaUploadParams,
    ) -> BridgeResult<MediaUploadResult> {
        let Reply::MediaUpload(result) = self
            .submit_write(ticket, Command::MediaUpload(params), profile_use_error)
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub fn reserve_chunked_upload(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| client.reserve_write(Capability::Media, method, instance))
            .map_err(profile_use_error)
    }

    pub async fn media_upload_begin(
        &self,
        ticket: RequestId,
        params: MediaUploadBeginParams,
    ) -> BridgeResult<MediaUploadBeginResult> {
        let Reply::MediaUploadBegin(result) = self
            .submit_write(ticket, Command::MediaUploadBegin(params), profile_use_error)
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn media_upload_chunk(
        &self,
        ticket: RequestId,
        params: MediaUploadChunkParams,
    ) -> BridgeResult<MediaUploadChunkResult> {
        let Reply::MediaUploadChunk(result) = self
            .submit_write(ticket, Command::MediaUploadChunk(params), profile_use_error)
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn media_upload_commit(
        &self,
        ticket: RequestId,
        params: MediaUploadCommitParams,
    ) -> BridgeResult<MediaUploadCommitResult> {
        let Reply::MediaUploadCommit(result) = self
            .submit_write(
                ticket,
                Command::MediaUploadCommit(params),
                profile_use_error,
            )
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn media_stat(
        &self,
        instance: &CoreId,
        params: MediaStatParams,
    ) -> BridgeResult<MediaStatResult> {
        let client = self.inner.current().map_err(profile_use_error)?;
        if &client.negotiated.instance_id != instance {
            return Err(profile_use_error(BridgeError::local(
                "instance_changed",
                "stale media query",
            )));
        }
        let Reply::MediaStat(result) = client
            .query(Command::MediaStat(params))
            .await
            .map_err(profile_use_error)?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn media_read(
        &self,
        instance: &CoreId,
        params: MediaReadParams,
    ) -> BridgeResult<MediaReadResult> {
        let client = self.inner.current().map_err(profile_use_error)?;
        if &client.negotiated.instance_id != instance {
            return Err(profile_use_error(BridgeError::local(
                "instance_changed",
                "stale media query",
            )));
        }
        let Reply::MediaRead(result) = client
            .query(Command::MediaRead(params))
            .await
            .map_err(profile_use_error)?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub fn reserve_media_export(&self, instance: &CoreId) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| {
                client.reserve_write(Capability::Media, "media_export", instance)
            })
            .map_err(profile_use_error)
    }

    pub async fn media_export(
        &self,
        ticket: RequestId,
        params: MediaExportParams,
    ) -> BridgeResult<MediaExportResult> {
        let Reply::MediaExport(result) = self
            .submit_write(ticket, Command::MediaExport(params), profile_use_error)
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub fn reserve_turn_start(&self, instance: &CoreId) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|client| {
                // Preparation contains no parameters. Check the complete combination
                // once the original start_turn object is available, before writing.
                client.reserve_write(Capability::Core, "start_turn", instance)
            })
            .map_err(profile_use_error)
    }

    pub async fn start_reserved_turn(
        &self,
        ticket: RequestId,
        params: StartTurnParams,
    ) -> BridgeResult<StartTurnResult> {
        Ok(self.submit_turn(ticket, params).await?)
    }

    pub async fn submit_turn(
        &self,
        ticket: RequestId,
        mut params: StartTurnParams,
    ) -> Result<StartTurnResult, WriteFailure> {
        if params.attachments.is_some() && params.input.trim().is_empty() {
            params.input.clear();
        }
        let Reply::StartTurn(result) = self
            .submit_write(ticket, Command::StartTurn(params), profile_use_error)
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn start_turn(&self, params: StartTurnParams) -> BridgeResult<StartTurnResult> {
        let Reply::StartTurn(result) = self.write(Command::StartTurn(params)).await? else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn cancel_run(&self, ticket: RequestId, params: RunParams) -> BridgeResult<()> {
        self.run_write(ticket, Command::CancelRun(params)).await
    }

    pub async fn get_interaction(
        &self,
        params: InteractionParams,
    ) -> BridgeResult<InteractionDetail> {
        let client = self.inner.current().map_err(profile_use_error)?;
        let Reply::Interaction(result) = client
            .query(Command::GetInteraction(params))
            .await
            .map_err(profile_use_error)?
        else {
            unreachable!()
        };
        if result.media.is_some() && !client.negotiated.supports(Capability::Media) {
            return Err(profile_use_error(BridgeError::protocol(
                "unauthorized media",
            )));
        }
        Ok(result)
    }

    pub async fn answer_approval(
        &self,
        ticket: RequestId,
        params: ApprovalParams,
    ) -> BridgeResult<()> {
        self.run_write(ticket, Command::AnswerApproval(params))
            .await
    }

    pub async fn answer_question(
        &self,
        ticket: RequestId,
        params: QuestionParams,
    ) -> BridgeResult<()> {
        self.run_write(ticket, Command::AnswerQuestion(params))
            .await
    }

    async fn run_write(&self, ticket: RequestId, command: Command) -> BridgeResult<()> {
        self.submit_write(ticket, command, |mut err| {
            // A transport diagnostic may include text from the original frame.
            err.detail = None;
            err
        })
        .await?;
        Ok(())
    }

    pub fn reserve_shared_context(
        &self,
        method: &'static str,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner.current()
            .and_then(|client| client.reserve_write(Capability::Core, method, instance))
            .map_err(shared_error)
    }

    pub async fn update_shared_context(
        &self,
        ticket: RequestId,
        params: UpdateSharedContextParams,
    ) -> BridgeResult<()> {
        self.submit_write(ticket, Command::UpdateSharedContext(params), shared_error)
            .await?;
        Ok(())
    }

    async fn private_query(&self, instance: &CoreId, command: Command) -> BridgeResult<Reply> {
        let client = self.inner.current().map_err(shared_error)?;
        if &client.negotiated.instance_id != instance {
            return Err(shared_error(BridgeError::local("instance_changed", "")));
        }
        let reply = client.query(command).await.map_err(shared_error)?;
        if !Arc::ptr_eq(&client, &self.inner.current().map_err(shared_error)?) {
            return Err(shared_error(BridgeError::local("instance_changed", "")));
        }
        Ok(reply)
    }

    pub async fn read_shared_context(
        &self,
        instance: &CoreId,
        params: ReadSharedContextParams,
    ) -> BridgeResult<SharedContextPage> {
        let Reply::SharedContext(page) = self
            .private_query(instance, Command::ReadSharedContext(params))
            .await?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn read_task_notebook(
        &self,
        instance: &CoreId,
        params: ReadTaskNotebookParams,
    ) -> BridgeResult<TaskNotebookPage> {
        let Reply::TaskNotebook(page) = self
            .private_query(instance, Command::ReadTaskNotebook(params))
            .await?
        else {
            unreachable!()
        };
        Ok(page)
    }

    pub async fn prepare_handoff(
        &self,
        instance: &CoreId,
        params: PrepareHandoffParams,
    ) -> BridgeResult<PreparedHandoff> {
        let Reply::PrepareHandoff(result) = self
            .private_query(instance, Command::PrepareHandoff(params))
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    pub async fn get_turn_handoff(
        &self,
        instance: &CoreId,
        params: RunParams,
    ) -> BridgeResult<Option<TurnHandoff>> {
        let Reply::TurnHandoff(result) = self
            .private_query(instance, Command::GetTurnHandoff(params))
            .await?
        else {
            unreachable!()
        };
        Ok(result)
    }

    async fn query(&self, command: Command) -> BridgeResult<Reply> {
        self.inner.current()?.query(command).await
    }

    async fn write(&self, command: Command) -> BridgeResult<Reply> {
        let client = self.inner.current()?;
        let request = FrozenRequest::new(&client.negotiated, command)?;
        self.send_write(client, request)
            .await
            .map_err(ExchangeError::into_error)
    }

    async fn submit_write(
        &self,
        ticket: RequestId,
        command: Command,
        sanitize: fn(BridgeError) -> BridgeError,
    ) -> Result<Reply, WriteFailure> {
        // Only the first attempt can establish that no frame was sent.
        let unsent = |_| BridgeError {
            code: "write_not_submitted".into(),
            request_id: None,
            correlation_id: None,
            detail: None,
            supported_major: None,
            diagnostic: None,
            failure: None,
        };
        let client = self.inner.current().map_err(unsent)?;
        let request = client.take_write(ticket, command).map_err(unsent)?;
        self.send_write(client, request)
            .await
            .map_err(|error| match error {
                ExchangeError::Unsent(err) => unsent(err).into(),
                ExchangeError::UnverifiedHandoff(err, run) => WriteFailure {
                    error: sanitize(err),
                    accepted_run_id: Some(run),
                },
                other => sanitize(other.into_error()).into(),
            })
    }

    async fn send_write(
        &self,
        client: Arc<Client>,
        request: FrozenRequest,
    ) -> Result<Reply, ExchangeError> {
        let lost = match client.exchange(&request).await {
            Err(ExchangeError::Lost(err)) => err,
            outcome => return outcome,
        };
        let unresolved = |reason: &BridgeError| {
            ExchangeError::Lost(
                BridgeError::local(
                    "run_unresolved",
                    format!("{} receipt is unknown: {reason}", request.command.method()),
                )
                .with_id(request.id.clone()),
            )
        };
        // Edits settle only through the original receipt, even on the same Core.
        if lost.code != "transport_error"
            || matches!(request.command.as_ref(), Command::AnswerQuestion(p) if p.answers.is_some())
            || matches!(
                request.command.as_ref(),
                Command::ConfigInit(_)
                    | Command::ConfigApply(_)
                    | Command::CredentialSet(_)
                    | Command::CredentialDelete(_)
                    | Command::ModelRuleSave(_)
                    | Command::ProfileSave(_)
                    | Command::WorkflowSave(_)
                    | Command::WorkflowSupplement(_)
                    | Command::RenameRoot(_)
                    | Command::SteerTurn(_)
                    | Command::WithdrawSteer(_)
            )
        {
            return Err(unresolved(&lost));
        }

        // Dropping the call future cancels this recovery. The connection gate
        // shares a completed reconnect between simultaneous writes and streams.
        let next = self
            .inner
            .connect(Some(&client))
            .await
            .map_err(|err| unresolved(&err))?;
        if let Command::StartTurn(params) = request.command.as_ref()
            && let Some(handoff) = &params.handoff
        {
            // A repeated body, even with the same ID, could start a second
            // handoff. Resolve this attempt only by reading its two receipts.
            if next.negotiated != client.negotiated {
                return Err(unresolved(&lost));
            }
            let key = GetCommandReceiptParams {
                origin_instance: client.negotiated.instance_id.clone(),
                request_id: request.id.clone(),
                method: request.command.method().into(),
            };
            let Ok(Reply::GetCommandReceipt(page)) =
                next.query(Command::GetCommandReceipt(key)).await
            else {
                return Err(unresolved(&lost));
            };
            let receipt = page.command_receipt;
            let (CommandReceiptState::Done, Some(raw)) = (receipt.state, receipt.reply) else {
                return Err(unresolved(&lost));
            };
            // Command::accepts already checked the original ID, method, size
            // and closed frame. Match the tree and the reviewed material too.
            let reply = match crate::wire::decode(raw.as_bytes()) {
                Ok(crate::wire::Frame::Result(_, reply)) if request.command.accepts(&reply) => {
                    *reply
                }
                Ok(crate::wire::Frame::Error(err))
                    if !matches!(
                        err.code.as_str(),
                        "run_unresolved"
                            | "storage_error"
                            | "receipt_too_large"
                            | "invalid_result"
                            | "deadline_exceeded"
                            | "protocol_error"
                            | "request_id_conflict"
                            | "not_found"
                            | "handoff_delivery_unconfirmed"
                            | "instance_changed"
                            | "resume_unavailable"
                    ) && (err.code != "handoff_resume_unverified"
                        || handoff.action == Some(HandoffAction::Resume))
                        && self.inner.current().is_ok_and(|c| Arc::ptr_eq(&c, &next)) =>
                {
                    return Err(ExchangeError::Received(err));
                }
                _ => return Err(unresolved(&lost)),
            };
            let Reply::StartTurn(start) = &reply else {
                unreachable!()
            };
            let run = RunParams {
                tree_id: start.tree_id.clone(),
                run_id: start.run_id.clone(),
            };
            if let Ok(Reply::TurnHandoff(Some(record))) =
                next.query(Command::GetTurnHandoff(run)).await
                && self.inner.current().is_ok_and(|c| Arc::ptr_eq(&c, &next))
                && record.matches_start(params, handoff)
            {
                return Ok(reply);
            }
            return Err(ExchangeError::UnverifiedHandoff(
                unresolved(&lost).into_error(),
                start.run_id.clone(),
            ));
        }
        match next.exchange(&request).await {
            Ok(reply) => Ok(reply),
            Err(err @ ExchangeError::Received(_)) => Err(err),
            Err(err) => Err(unresolved(&err.into_error())),
        }
    }
}

impl Drop for Bridge {
    fn drop(&mut self) {
        self.close();
    }
}

#[derive(Default)]
struct LinkSlot {
    client: Option<Arc<Client>>,
    logs: Option<logs::Route>,
    reconnect_error: Option<BridgeError>,
    closed: bool,
    // Dropping the sender revokes a final frame the old pump has not sent.
    update_pause: Option<oneshot::Sender<()>>,
}

impl LinkSlot {
    fn current(&self) -> BridgeResult<Arc<Client>> {
        if self.closed {
            return Err(closed());
        }
        let client = self
            .client
            .as_ref()
            .ok_or_else(|| BridgeError::local("not_connected", "Core has no open connection"))?;
        match client.error() {
            Some(err) => Err(err),
            None => Ok(client.clone()),
        }
    }
}

struct ViewAnchor {
    workspace: String,
    instance: CoreId,
    head: Sequence,
}

struct Inner {
    endpoint: Arc<Endpoint>,
    executable: PathBuf,
    connect_gate: AsyncMutex<()>,
    logs_gate: Arc<AsyncMutex<()>>,
    slot: Mutex<LinkSlot>,
    state: watch::Sender<ConnectionState>,
    views: Mutex<HashMap<CoreId, ViewAnchor>>,
    subscriptions: Mutex<HashMap<RequestId, ActiveSubscription>>,
}

impl Inner {
    fn current(&self) -> BridgeResult<Arc<Client>> {
        self.slot.lock().unwrap().current()
    }

    fn close(&self) {
        let mut slot = self.slot.lock().unwrap();
        if slot.closed {
            return;
        }
        slot.closed = true;
        slot.update_pause = None;
        self.release(&mut slot);
        self.state.send_replace(ConnectionState::Closed);
    }

    fn release(&self, slot: &mut LinkSlot) {
        slot.logs = None;
        if let Some(client) = slot.client.take() {
            client.close();
        }
        self.views.lock().unwrap().clear();
        for (_, sub) in self.subscriptions.lock().unwrap().drain() {
            sub.retire.send_replace(true);
        }
    }

    async fn connect(self: &Arc<Self>, failed: Option<&Arc<Client>>) -> BridgeResult<Arc<Client>> {
        let mut state = self.state.subscribe();
        tokio::select! {
            biased;
            _ = state.wait_for(|state| matches!(state, ConnectionState::Closed)) => Err(closed()),
            result = self.connect_serial(failed) => result,
        }
    }

    async fn connect_serial(
        self: &Arc<Self>,
        failed: Option<&Arc<Client>>,
    ) -> BridgeResult<Arc<Client>> {
        let _gate = self.connect_gate.lock().await;
        let initial = {
            let slot = self.slot.lock().unwrap();
            if slot.closed {
                return Err(closed());
            }
            if slot.update_pause.is_some() {
                return Err(BridgeError::local("not_connected", "desktop update"));
            }
            if let Ok(client) = slot.current() {
                return Ok(client);
            }
            if let Some(failed) = failed {
                // A later physical connection may itself have already stopped.
                // A failure from an earlier link cannot move recovery along again.
                if slot
                    .client
                    .as_ref()
                    .is_none_or(|current| !Arc::ptr_eq(failed, current))
                {
                    return slot.current();
                }
                if let Some(err) = &slot.reconnect_error {
                    return Err(err.clone());
                }
            }
            self.state.send_replace(ConnectionState::Connecting);
            slot.client.is_none()
        };
        let mut attempt = ConnectionAttempt {
            inner: self,
            settled: false,
        };
        let result = async {
            let pipe = if initial {
                self.endpoint.dial_or_launch(&self.executable).await?
            } else {
                self.endpoint.dial().await?
            };
            Client::open(pipe).await
        }
        .await;

        let mut slot = self.slot.lock().unwrap();
        attempt.settled = true;
        if slot.closed {
            return Err(closed());
        }
        match result {
            Ok(client) => {
                if slot.client.as_ref().is_some_and(|prior| {
                    prior.negotiated.instance_id != client.negotiated.instance_id
                }) {
                    self.views.lock().unwrap().clear();
                }
                slot.client = Some(client.clone());
                slot.reconnect_error = None;
                self.state.send_replace(ConnectionState::Connected {
                    negotiated: client.negotiated.clone(),
                });
                let watched = client.clone();
                let owner = Arc::downgrade(self);
                tokio::spawn(async move {
                    let error = watched.disconnected().await;
                    if let Some(inner) = owner.upgrade() {
                        let slot = inner.slot.lock().unwrap();
                        if slot
                            .client
                            .as_ref()
                            .is_some_and(|current| Arc::ptr_eq(current, &watched))
                            && matches!(*inner.state.borrow(), ConnectionState::Connected { .. })
                        {
                            inner
                                .state
                                .send_replace(ConnectionState::Disconnected { error: Some(error) });
                        }
                    }
                });
                Ok(client)
            }
            Err(err) => {
                if !initial {
                    slot.reconnect_error = Some(err.clone());
                }
                self.state.send_replace(ConnectionState::Disconnected {
                    error: Some(err.clone()),
                });
                Err(err)
            }
        }
    }

    async fn follow(
        self: Arc<Self>,
        stream: SubscriptionTask,
        mut id: RequestId,
        mut client: Arc<Client>,
        mut feed: Feed,
    ) {
        let mut retired = stream.retired.clone();
        let error = loop {
            let mut slow = feed.slow.clone();
            let outcome = tokio::select! {
                biased;
                _ = retired.wait_for(|value| *value) => break None,
                _ = stream.frames.closed() => break None,
                error = client.disconnected() => Err(error),
                Ok(_) = slow.wait_for(|ended| *ended) => {
                    Err(BridgeError::local("slow_consumer", "subscription budget exceeded"))
                }
                result = self.consume(&stream, &id, &client, &mut feed) => result,
            };
            drop(feed);
            let err = outcome.expect_err("subscription consumption ends on an error");
            if err.code != "transport_error" {
                break Some(err);
            }
            {
                let mut subscriptions = self.subscriptions.lock().unwrap();
                let Some(active) = subscriptions.get_mut(&stream.logical_id) else {
                    break None;
                };
                active.pending.clear();
                if active.workflow {
                    if !active.allow_reconnect {
                        break Some(err);
                    }
                    active.allow_reconnect = false;
                }
            }
            let next = tokio::select! {
                biased;
                _ = retired.wait_for(|value| *value) => break None,
                _ = stream.frames.closed() => break None,
                result = self.connect(Some(&client)) => match result {
                    Ok(next) => next,
                    Err(err) => break Some(err),
                },
            };
            if next.negotiated.instance_id != client.negotiated.instance_id {
                break Some(BridgeError::local(
                    "instance_changed",
                    "reopen the tree on the new Core instance",
                ));
            }
            let new_id = match RequestId::new() {
                Ok(id) => id,
                Err(err) => break Some(err),
            };
            let mut subscriptions = self.subscriptions.lock().unwrap();
            let Some(active) = subscriptions.get_mut(&stream.logical_id) else {
                break None;
            };
            match next.register_stream(new_id.clone(), stream.command(active.applied)) {
                Ok(next_feed) => feed = next_feed,
                Err(err) => break Some(err),
            }
            active.pending.clear();
            active.wire_id = new_id.clone();
            active.client = next.clone();
            id = new_id;
            client = next;
        };
        let active = self
            .subscriptions
            .lock()
            .unwrap()
            .remove(&stream.logical_id);
        stream.frames.end(
            id,
            error,
            active.as_ref().is_some_and(|sub| sub.allow_reconnect),
        );
        if let Some(active) = active
            && active.client.error().is_none()
        {
            let _ = active.unsubscribe().await;
        }
    }

    async fn consume(
        &self,
        stream: &SubscriptionTask,
        id: &RequestId,
        client: &Client,
        feed: &mut Feed,
    ) -> BridgeResult<()> {
        client.start_stream(feed).await?;
        loop {
            let Some(message) = feed.rx.recv().await else {
                return Err(client.disconnected().await);
            };
            let frame = message?;
            let root = if let StreamFrame::Data(StreamData::Snapshot(snapshot), _) = &frame {
                let root = read_root_view(
                    client,
                    RootViewParams {
                        workspace: stream.workspace.clone(),
                        tree_id: stream.tree.clone(),
                    },
                )
                .await?;
                if root.head_seq < snapshot.snapshot_seq {
                    return Err(BridgeError::protocol(
                        "root_view is older than the subscription snapshot",
                    ));
                }
                Some(Box::new(root))
            } else {
                None
            };
            // A snapshot must be acknowledged at its own sequence before
            // any newer delivery. Workflow deltas keep the predecessor fence.
            let window = if matches!(&frame, StreamFrame::Data(StreamData::EventsBatch(_), _)) {
                MAX_INFLIGHT_BATCHES
            } else {
                1
            };
            {
                let mut subscriptions = self.subscriptions.lock().unwrap();
                let state = subscriptions.get_mut(&stream.logical_id).ok_or_else(closed)?;
                if let Some(delivery) = stream.frames.deliver(id, &stream.tree, state.applied, frame, root)? {
                    state.pending.push_back(delivery);
                }
            }
            loop {
                let acknowledged = stream.acknowledged.notified();
                let outstanding = self.subscriptions.lock().unwrap()
                    .get(&stream.logical_id).ok_or_else(closed)?.pending.len();
                if outstanding < window {
                    break;
                }
                acknowledged.await;
            }
        }
    }
}

struct ConnectionAttempt<'a> {
    inner: &'a Inner,
    settled: bool,
}

impl Drop for ConnectionAttempt<'_> {
    fn drop(&mut self) {
        if !self.settled && !self.inner.slot.lock().unwrap().closed {
            self.inner
                .state
                .send_replace(ConnectionState::Disconnected {
                    error: Some(BridgeError::local(
                        "closed",
                        "Core connection attempt was canceled",
                    )),
                });
        }
    }
}

struct ActiveSubscription {
    wire_id: RequestId,
    client: Arc<Client>,
    tree: CoreId,
    workspace: String,
    workflow: bool,
    allow_reconnect: bool,
    applied: Sequence,
    pending: VecDeque<(Sequence, FrameCharge)>,
    retire: watch::Sender<bool>,
    acknowledged: Arc<Notify>,
}

impl ActiveSubscription {
    // Retire synchronously, even when the wire cleanup is scheduled later.
    fn unsubscribe(mut self) -> impl Future<Output = BridgeResult<()>> {
        self.client.retire_stream(&self.wire_id);
        self.retire.send_replace(true);
        self.pending.clear();
        async move {
            let result = self.client.unsubscribe(self.wire_id).await;
            if self.workflow {
                result.map_err(workflow_view_error)
            } else {
                result
            }
        }
    }
}

struct SubscriptionTask {
    logical_id: RequestId,
    tree: CoreId,
    workspace: String,
    frames: StreamSink,
    retired: watch::Receiver<bool>,
    acknowledged: Arc<Notify>,
}

enum StreamSink {
    Tree(mpsc::Sender<SubscriptionFrame>),
    Workflow(mpsc::UnboundedSender<WorkflowFrame>),
}

impl StreamSink {
    // Called under the subscription lock. Reserve one slot for Ended
    // even when a reconnect interrupts an unresponsive WebView.
    fn deliver(
        &self,
        id: &RequestId,
        tree: &CoreId,
        applied: Sequence,
        frame: StreamFrame,
        root: Option<Box<RootView>>,
    ) -> BridgeResult<Option<(Sequence, FrameCharge)>> {
        if let Self::Tree(tx) = self && tx.capacity() <= 1 {
            return Err(BridgeError::local("slow_consumer", "subscription channel is full"));
        }
        let subscription_id = id.clone();
        let (data, charge) = match frame {
            StreamFrame::Boundary(boundary) => {
                let Self::Tree(tx) = self else { unreachable!() };
                tx.try_send(SubscriptionFrame::Boundary {
                    subscription_id,
                    boundary,
                    after_seq: applied,
                })
                .map_err(|_| closed())?;
                return Ok(None);
            }
            StreamFrame::WorkflowBoundary(boundary) => {
                let Self::Workflow(tx) = self else {
                    unreachable!()
                };
                tx.send(WorkflowFrame::Boundary(boundary))
                    .map_err(|_| closed())?;
                return Ok(None);
            }
            StreamFrame::WorkflowError(error) => return Err(error),
            StreamFrame::Data(data, charge) => (data, charge),
        };
        let seq = data.sequence();
        match (self, data) {
            (Self::Tree(tx), StreamData::Event(event)) => tx
                .try_send(SubscriptionFrame::Event {
                    subscription_id,
                    tree_id: tree.clone(),
                    event,
                })
                .map_err(|_| closed())?,
            (Self::Tree(tx), StreamData::EventsBatch(events)) => tx
                .try_send(SubscriptionFrame::EventsBatch {
                    subscription_id,
                    tree_id: tree.clone(),
                    events,
                })
                .map_err(|_| closed())?,
            (Self::Tree(tx), StreamData::Snapshot(snapshot)) => tx
                .try_send(SubscriptionFrame::Snapshot {
                    subscription_id,
                    snapshot,
                    root_view: root.unwrap(),
                })
                .map_err(|_| closed())?,
            (Self::Workflow(tx), StreamData::Workflow(delta)) => {
                if delta.prev_state_seq != applied {
                    return Err(BridgeError::local("cursor_expired", "").with_id(subscription_id));
                }
                tx.send(WorkflowFrame::WorkflowDelta {
                    subscription_id,
                    delta,
                })
                .map_err(|_| closed())?;
            }
            _ => return Err(BridgeError::protocol("wrong subscription frame type")),
        }
        Ok(Some((seq, charge)))
    }

    async fn closed(&self) {
        match self {
            Self::Tree(tx) => tx.closed().await,
            Self::Workflow(tx) => tx.closed().await,
        }
    }

    fn end(
        &self,
        subscription_id: RequestId,
        error: Option<BridgeError>,
        reconnect_available: bool,
    ) {
        match self {
            Self::Tree(tx) => {
                let _ = tx.try_send(SubscriptionFrame::Ended {
                    subscription_id,
                    error,
                });
            }
            Self::Workflow(tx) => {
                let _ = tx.send(WorkflowFrame::Ended {
                    subscription_id,
                    error: error.map(workflow_view_error),
                    reconnect_available,
                });
            }
        }
    }
}

impl SubscriptionTask {
    fn command(&self, after: Sequence) -> Command {
        match self.frames {
            StreamSink::Tree(_) => Command::Subscribe(SubscribeParams {
                tree_id: self.tree.clone(),
                after_seq: after,
            }),
            StreamSink::Workflow(_) => Command::WorkflowSubscribe(WorkflowSubscribeParams {
                tree_id: self.tree.clone(),
                workspace: self.workspace.clone(),
                after_state_seq: after,
            }),
        }
    }
}

async fn read_root_view(client: &Client, params: RootViewParams) -> BridgeResult<RootView> {
    let Reply::RootView(root) = client.query(Command::RootView(params)).await? else {
        unreachable!()
    };
    Ok(root)
}

// Management failures carry only stable codes and the original request ID.
fn config_error(mut error: BridgeError) -> BridgeError {
    error.detail = None;
    if !config_receipt_error(&error.code)
        && !matches!(
            error.code.as_str(),
            "invalid_argument"
                | "not_connected"
                | "closed"
                | "transport_error"
                | "slow_consumer"
                | "random_failed"
                | "run_unresolved"
        )
    {
        error.code = "command_failed".into();
    }
    error
}

// Index diagnostics, including arbitrary peer error codes, can contain paths or titles.
fn index_error(mut error: BridgeError) -> BridgeError {
    error.detail = None;
    if !matches!(
        error.code.as_str(),
        "unsupported_command"
            | "instance_changed"
            | "protocol_error"
            | "invalid_workspace"
            | "core_closing"
            | "storage_error"
            | "invalid_result"
            | "receipt_too_large"
            | "invalid_argument"
            | "not_connected"
            | "closed"
            | "transport_error"
            | "slow_consumer"
            | "random_failed"
            | "request_id_conflict"
    ) {
        error.code = "command_failed".into();
    }
    error
}

fn closed() -> BridgeError {
    BridgeError::local("closed", "desktop Core bridge was closed")
}
