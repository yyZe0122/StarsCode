//! Each inspection borrows its page's main ACK and owns one dial-only connection.
use super::Bridge;
use crate::client::ExchangeError;
use crate::wire::types::*;
use crate::wire::{Command, Reply};

impl Bridge {
    pub fn reserve_inspection(
        &self,
        capability: InspectionMethod,
        instance: &CoreId,
    ) -> BridgeResult<RequestId> {
        self.inner
            .current()
            .and_then(|main| main.reserve_inspection(capability, instance))
            .map_err(inspection_error)
    }

    /// Late cancellation is harmless, including after a physical reconnect.
    pub fn cancel_inspection(
        &self,
        capability: InspectionMethod,
        ticket: &RequestId,
    ) -> BridgeResult<()> {
        if let Ok(main) = self.inner.current() {
            main.cancel_inspection(capability, ticket);
        }
        Ok(())
    }

    pub async fn provider_probe(
        &self,
        ticket: RequestId,
        params: ProviderProbeParams,
    ) -> BridgeResult<ProviderProbeReport> {
        let Reply::ProviderProbe(report) =
            self.inspect(ticket, Command::ProviderProbe(params)).await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn provider_models_discover(
        &self,
        ticket: RequestId,
        params: ProviderModelsDiscoverParams,
    ) -> BridgeResult<ProviderModelsDiscoverReport> {
        let Reply::ProviderModelsDiscover(report) = self
            .inspect(ticket, Command::ProviderModelsDiscover(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn preset_models_discover(
        &self,
        ticket: RequestId,
        params: PresetModelsDiscoverParams,
    ) -> BridgeResult<PresetModelsDiscoverReport> {
        let Reply::PresetModelsDiscover(report) = self
            .inspect(ticket, Command::PresetModelsDiscover(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn model_metadata_refresh(
        &self,
        ticket: RequestId,
        params: ModelMetadataRefreshParams,
    ) -> BridgeResult<ModelMetadataRefreshReport> {
        let Reply::ModelMetadataRefresh(report) = self
            .inspect(ticket, Command::ModelMetadataRefresh(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn official_cli_check(
        &self,
        ticket: RequestId,
        params: OfficialCliCheckParams,
    ) -> BridgeResult<OfficialCliCheckReport> {
        let Reply::OfficialCliCheck(report) = self
            .inspect(ticket, Command::OfficialCliCheck(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn official_quota_read(
        &self,
        ticket: RequestId,
        params: OfficialQuotaReadParams,
    ) -> BridgeResult<OfficialQuotaReport> {
        let Reply::OfficialQuotaRead(report) = self
            .inspect(ticket, Command::OfficialQuotaRead(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn official_account_read(
        &self,
        ticket: RequestId,
        params: OfficialAccountReadParams,
    ) -> BridgeResult<OfficialAccountReport> {
        let Reply::OfficialAccountRead(report) = self
            .inspect(ticket, Command::OfficialAccountRead(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn official_cli_update_preview(
        &self,
        ticket: RequestId,
        params: OfficialCliUpdatePreviewParams,
    ) -> BridgeResult<OfficialCliUpdateReport> {
        let Reply::OfficialCliUpdatePreview(report) = self
            .inspect(ticket, Command::OfficialCliUpdatePreview(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn official_cli_update_apply(
        &self,
        ticket: RequestId,
        params: OfficialCliUpdateApplyParams,
    ) -> BridgeResult<OfficialCliUpdateReport> {
        let Reply::OfficialCliUpdateApply(report) = self
            .inspect(ticket, Command::OfficialCliUpdateApply(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn official_setup_check(
        &self,
        ticket: RequestId,
        params: OfficialSetupCheckParams,
    ) -> BridgeResult<OfficialSetupCheckReport> {
        let Reply::OfficialSetupCheck(report) = self
            .inspect(ticket, Command::OfficialSetupCheck(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn acp_inspect(
        &self,
        ticket: RequestId,
        params: AcpInspectParams,
    ) -> BridgeResult<AcpInspectReport> {
        let Reply::AcpInspect(report) = self.inspect(ticket, Command::AcpInspect(params)).await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    pub async fn official_models_discover(
        &self,
        ticket: RequestId,
        params: OfficialModelsDiscoverParams,
    ) -> BridgeResult<OfficialModelsDiscoverReport> {
        let Reply::OfficialModelsDiscover(report) = self
            .inspect(ticket, Command::OfficialModelsDiscover(params))
            .await?
        else {
            unreachable!()
        };
        Ok(report)
    }

    async fn inspect(&self, ticket: RequestId, command: Command) -> BridgeResult<Reply> {
        let main = self.inner.current().map_err(inspection_error)?;
        let (inspection, request) = main
            .take_inspection(&ticket, command)
            .map_err(inspection_error)?;
        let failure = |err| inspection_error(err).with_id(request.id.clone());
        let short = tokio::select! {
            biased;
            err = inspection.cancelled() => return Err(failure(err)),
            opened = async {
                let pipe = self.inner.endpoint.dial().await?;
                inspection.open(pipe).await
            } => opened.map_err(failure)?,
        };

        let correlation = || {
            inspection_correlation_id(
                &main.negotiated.instance_id,
                request.command.method(),
                &request.id,
            )
        };
        // Exchange checks the short ACK against the frozen instance and method.
        // Cancellation stops only its router. Always drain the original waiter:
        // a receipt already delivered to it wins even if cancellation followed.
        match short.exchange(&request).await {
            // The router has matched both the ticket and the discovery target.
            Ok(Reply::OfficialModelsDiscover(mut report)) => {
                if report.product == OfficialModelsProduct::Codex && report.failure.is_some() {
                    report.correlation_id = correlation();
                }
                Ok(Reply::OfficialModelsDiscover(report))
            }
            Ok(reply) => Ok(reply),
            // Only Received has passed the router's exact ticket and peer-code checks.
            Err(ExchangeError::Received(err)) => {
                let mut err = failure(err);
                err.correlation_id = correlation();
                Err(err)
            }
            Err(ExchangeError::Lost(_))
                if matches!(
                    request.command.as_ref(),
                    Command::ModelMetadataRefresh(_) | Command::OfficialCliUpdateApply(_)
                ) =>
            {
                Err(failure(BridgeError::local(
                    "run_unresolved",
                    "operation receipt lost",
                )))
            }
            Err(err) => Err(failure(err.into_error())),
        }
    }
}
