//! Graph reads and subscriptions use the main connection, independently of root_view.
use super::*;

#[derive(Serialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum WorkflowFrame {
    Boundary(WorkflowSubscription),
    WorkflowDelta {
        subscription_id: RequestId,
        #[serde(flatten)]
        delta: WorkflowDelta,
    },
    Ended {
        subscription_id: RequestId,
        error: Option<BridgeError>,
        // Carry the remaining transport retry through a UI-initiated gap refresh.
        reconnect_available: bool,
    },
}

impl LinkSlot {
    fn workflow_client(&self, instance: &CoreId) -> BridgeResult<Arc<Client>> {
        let client = self.current().map_err(workflow_view_error)?;
        if client.negotiated.instance_id != *instance {
            return Err(workflow_view_error(BridgeError::local(
                "instance_changed",
                "",
            )));
        }
        if !client.negotiated.supports(Capability::WorkflowsView) {
            return Err(workflow_view_error(BridgeError::local(
                "unsupported_command",
                "",
            )));
        }
        Ok(client)
    }
}

impl Bridge {
    pub async fn workflow_view(
        &self,
        expected_instance: &CoreId,
        params: WorkflowViewParams,
    ) -> BridgeResult<WorkflowPage> {
        let client = self
            .inner
            .slot
            .lock()
            .unwrap()
            .workflow_client(expected_instance)?;
        let Reply::WorkflowView(page) = client
            .query(Command::WorkflowView(params))
            .await
            .map_err(workflow_view_error)?
        else {
            unreachable!()
        };
        self.inner
            .slot
            .lock()
            .unwrap()
            .workflow_client(expected_instance)?;
        Ok(page)
    }

    /// Returns the logical unsubscribe ID. The initial and resumed physical
    /// acknowledgements arrive on the channel before any corresponding deltas.
    pub fn workflow_subscribe(
        &self,
        expected_instance: &CoreId,
        params: WorkflowSubscribeParams,
        frames: mpsc::UnboundedSender<WorkflowFrame>,
        allow_reconnect: bool,
    ) -> BridgeResult<RequestId> {
        let slot = self.inner.slot.lock().unwrap();
        let client = slot.workflow_client(expected_instance)?;
        if params.after_state_seq == Sequence::ZERO || frames.is_closed() {
            return Err(workflow_view_error(BridgeError::invalid(
                "missing applied workflow view",
            )));
        }
        self.open_stream(
            client,
            params.workspace,
            params.tree_id,
            params.after_state_seq,
            StreamSink::Workflow(frames),
            allow_reconnect,
        )
        .map_err(workflow_view_error)
    }

    /// Local only. A graph cursor is independent of all tree and log cursors.
    pub fn workflow_applied(
        &self,
        subscription_id: &RequestId,
        state_seq: Sequence,
    ) -> BridgeResult<()> {
        self.applied(subscription_id, state_seq, true)
            .map_err(workflow_view_error)
    }
}
