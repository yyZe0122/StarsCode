import type { Method, ImageMime, Negotiated, SessionSummary, VideoMime } from "./types";
import { capabilityGroups, methods, protocolMajor, protocolMinor, sessionAgents, sessionStates } from "./types";

export function validMainConnection(ack: Negotiated) {
  return ack?.major === protocolMajor && ack.minor === protocolMinor
    && (!("handoff_continuity" in ack) || ack.handoff_continuity === true)
    && (!("tool_call_sequences" in ack) || ack.tool_call_sequences === true)
    && (ack.mode === "persistent" || ack.mode === "ephemeral")
    && Array.isArray(ack.capabilities) && ack.capabilities.includes("core")
    && ack.capabilities.every(group => group !== "diagnostics" && capabilityGroups.includes(group))
    && new Set(ack.capabilities).size === ack.capabilities.length;
}

export function supportsMethod(ack: Negotiated | undefined, method: Method) {
  const spec = methods[method];
  return ack?.major === protocolMajor && ack.minor === protocolMinor && ack.capabilities.includes(spec.group)
    && (ack.mode === "persistent" || ack.mode === "ephemeral" && spec.ephemeral);
}

export function validPromptLanguage(params: object) {
  return !("prompt_language" in params) || params.prompt_language === "zh" || params.prompt_language === "en";
}

export function supportsSessionStatus(ack: Negotiated) {
  return supportsMethod(ack, "list_sessions");
}

export function validSessionStatus(row: SessionSummary, granted: boolean) {
  if (!granted) return !("agent" in row || "state" in row);
  return row.agent !== undefined && sessionAgents.includes(row.agent)
    && row.state !== undefined && sessionStates.includes(row.state);
}

export function supportsSteering(ack: Negotiated) {
  return supportsMethod(ack, "steer_turn");
}

export function supportsImageChunked(ack: Negotiated) {
  return supportsMethod(ack, "media_upload_chunk");
}

export function imageMime(mime: unknown): mime is ImageMime {
  return mime === "image/png" || mime === "image/jpeg" || mime === "image/webp";
}

export function supportsVideoInput(ack: Negotiated) {
  return supportsMethod(ack, "media_upload_begin");
}

export function videoMime(mime: string): mime is VideoMime {
  return mime === "video/mp4" || mime === "video/webm";
}
