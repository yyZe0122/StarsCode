import { codexModelChecks, type Failure, type OfficialModelsDiscoverReport } from "./types";

export type { ModelMetadataRefreshParams, ProviderModelsDiscoverParams, PresetId, PresetModelsDiscoverParams, ProviderProbeParams, OfficialCLICheckParams, OfficialAccountReadParams, OfficialCLIUpdatePreviewParams, OfficialCLIUpdateApplyParams, OfficialAccountReport, CLIUpdateItem, OfficialCLIUpdateReport, OfficialSetupProduct, OfficialSetupCheckParams, ACPInspectParams, ACPSelectOption, ACPCapabilities, ACPAuthMethod, ACPInspectReport, OfficialModelsProduct, OfficialModelsDiscoverParams, OfficialProgram, OfficialModel, OfficialModelsDiscoverReport, InspectionReason, InspectionErrorCode, InspectionSource, ProbeObservation, ProviderProbeReport, ProviderModelsDiscoverReport, PresetModelsDiscoverReport, ModelMetadataRefreshReport, LocalCLI, UpstreamCLI, OfficialCLICheckReport, OfficialSetupPolicy, OfficialSetupCheckReport } from "./types";
export { inspectionErrorCodes, officialSetupPolicies } from "./types";

export function codexModelCheck(f: Failure) {
  if (f.source === "codex" && f.category === "driver" && f.code === "protocol_invalid"
      && f.stage === "protocol" && f.retryable === false && f.runtime_reason === undefined) {
    return codexModelChecks.find(check => check === f.check);
  }
}

// Only a matched discovery report can have a desktop diagnostic ID without
// the request ID that accompanies a command error.
export function codexModelFailureReport(value: unknown) {
  const report = value as OfficialModelsDiscoverReport | null;
  return report?.product === "codex" && !("code" in report || "request_id" in report)
    && !!report.failure && Array.isArray(report.programs) && Array.isArray(report.models) && !report.models.length
    && ["failed", "blocked", "missing", "unverified", "signed_out"].includes(report.state);
}
