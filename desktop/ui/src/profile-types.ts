import type { ProfileCandidate, ProfileModels } from "./types";
export type { ProfileId, ProfileRevision, ProfileScope, ProfileState, ProfileKind, ProfileMode, ProfileWorktree, ProfilePermission, ProfileModality, WorkflowPresetKey, ProfileRef, ProfilesListParams, ProfileSummary, ProfilesListResult, ProfileGetParams, ProfileCandidate, ProfileBinding, ProfileV1, ProfileGetResult, ProfileSaveParams, ProfileArchiveParams, ProfileDeleteParams, ProfileSaveReceipt, ProfileArchiveReceipt, ProfileDeleteReceipt, ProfileWriteReceipt, ProfilePreflightParams, ProfileSelection, ProfileBlockedReason, ProfilePreflightResult } from "./types";
export { mediaChunkOrCommitErrorCodes, mediaUploadErrorCodes, mediaExportErrorCodes, profileWriteErrorCodes, profileStartErrorCodes, profileErrorCodes } from "./types";

import { t } from "./i18n";
import { effortLabel } from "./effort";

export function usesProfileCandidates(profile: ProfileModels) {
  return "fallbacks" in profile || "effort" in profile.binding;
}

export function profileUsesAntigravity(profile: ProfileModels) {
  return profile.binding.driver === "antigravity" || !!profile.fallbacks?.some(b => b.driver === "antigravity");
}

export function candidateLabel({ driver, model, effort }: ProfileCandidate, index: number) {
  return (index ? t("备用 ", "Fallback ") + index : t("首选", "Preferred")) + " · " + driver + " · " + model + t(" · 强度 ", " · Effort ") + (effort ? effortLabel(driver, effort) : t("继承", "Inherited"));
}

export function profileModelLabels(profile: ProfileModels, showEffort = false) {
  if (profile.binding.slot === "default") return [];
  const first = profile.binding;
  if (!showEffort && !usesProfileCandidates(profile)) return [first.driver + " · " + first.model];
  return [first, ...(profile.fallbacks ?? [])].map(candidateLabel);
}
