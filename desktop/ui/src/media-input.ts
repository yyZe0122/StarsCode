import {
  media_stat, media_upload, media_upload_begin, media_upload_chunk, media_upload_commit, type WriteGuard,
} from "./bridge";
import { element } from "./turn";
import {
  maxVideoBytes, supportsVideoInput, videoChunkBytes, videoMime,
  type BridgeError, type CoreId, type ImageMime, type MediaReceipt, type MediaScope, type Negotiated, type VideoMetadata,
} from "./types";
import "./media-input.css";

const maxImage = 512 * 1024;
const signatures = {
  "image/png": "\x89PNG\r\n\x1a\n",
  "image/jpeg": "\xff\xd8\xff",
  "image/webp": "RIFF",
};
const images = Object.keys(signatures).join(",");
const videos = "video/mp4,video/webm";
const accept = { image: images, video: videos, both: images + "," + videos };
const labels = { image: "图片", video: "视频", both: "附件" };
const limits = {
  image: "PNG、JPEG 或 WebP 图片，最多 512 KiB",
  video: "MP4 或 WebM 视频，最多 8 MiB、60 秒",
  both: "一张图片（最多 512 KiB）或一个短视频（最多 8 MiB、60 秒）",
};

export interface MediaDraft {
  file: File;
  instance: CoreId;
  invalid?: string;
  progress?: string;
  staged?: { scope: MediaScope; receipt: MediaReceipt; key?: string };
}

export function mediaProblem(item: MediaDraft, ack: Negotiated, required?: "image" | "video") {
  if (item.invalid) return item.invalid;
  if (item.instance !== ack.instance_id) return "Core 实例已更换，请重新选择附件。";
  if (!ack.capabilities.includes("media_attachments")) return "本次连接不支持附件，请重新连接或移除附件。";
  const { type, size } = item.file;
  const video = videoMime(type);
  if (required && (required === "video") !== video) return "此端口只接受" + limits[required] + "。";
  if (video) {
    if (!supportsVideoInput(ack)) return "视频需要同时授予 media_attachments 和 media_video_input。";
    if (!size || size > maxVideoBytes) return "请选择非空且不超过 8 MiB 的短视频。";
  } else {
    if (!Object.hasOwn(signatures, type)) return "请选择 PNG、JPEG、WebP、MP4 或 WebM 文件。";
    if (!size || size > maxImage) return "请选择非空且不超过 512 KiB 的图片。";
  }
  return "";
}

// Each explicit choice opens a fresh single-file input. Cancelling retains the draft.
export function createMediaPicker(
  begin: () => ((file: File) => void) | undefined, clear: () => void, focus: HTMLElement, icon?: SVGSVGElement,
) {
  let kind: keyof typeof accept = "image";
  const pick = element("button", "添加图片", "quiet image-pick");
  if (icon) pick.replaceChildren(icon);
  const row = element("div", "", "image-file");
  row.setAttribute("role", "status");
  const name = element("bdi");
  const size = element("span");
  const progress = element("span");
  const remove = element("button", "移除", "quiet");
  remove.setAttribute("aria-label", "移除附件");
  row.append(name, size, progress, remove);
  row.hidden = true;
  pick.onclick = () => {
    if (pick.disabled || pick.hidden) return;
    const choose = begin();
    if (!choose) return;
    const input = element("input");
    input.type = "file";
    input.accept = accept[kind];
    input.onchange = () => {
      if (input.files?.length === 1) choose(input.files[0]);
    };
    input.click();
  };
  remove.onclick = () => {
    if (remove.disabled || row.hidden) return;
    clear();
    (pick.disabled || pick.hidden ? focus : pick).focus();
  };
  function render(item: MediaDraft | undefined, enabled: boolean, locked: boolean, allowed: keyof typeof accept) {
    kind = allowed;
    pick.disabled = locked || !enabled;
    pick.title = enabled ? "选择" + limits[kind] + "，提交时才上传。" : "本次连接不支持此附件。";
    const title = (item ? "重选" : "添加") + labels[kind];
    if (icon) pick.setAttribute("aria-label", title);
    else if (pick.textContent !== title) pick.textContent = title;
    row.hidden = !item;
    remove.disabled = locked;
    const label = item?.file.name ?? "";
    if (name.textContent !== label) name.title = name.textContent = label;
    const bytes = item ? item.file.size.toLocaleString() + " 字节" : "";
    if (size.textContent !== bytes) size.textContent = bytes;
    const duration = item?.staged?.receipt.duration_ms;
    const message = item?.progress ?? (duration ? duration / 1000 + " 秒" : "");
    if (progress.textContent !== message) progress.textContent = message;
    progress.hidden = !message;
  }
  return { pick, row, render };
}

function binary(bytes: Uint8Array) {
  let data = "";
  for (let offset = 0; offset < bytes.length; offset += 8192) {
    data += String.fromCharCode(...bytes.subarray(offset, offset + 8192));
  }
  return data;
}

const stopped = { code: "write_not_submitted" } satisfies BridgeError;

async function readFile(item: MediaDraft, current: () => boolean) {
  try {
    const { file } = item;
    const bytes = new Uint8Array(await file.arrayBuffer());
    if (!current()) return;
    const head = binary(bytes.subarray(0, 12));
    const mime = file.type;
    // Core checks the container, tracks and duration on commit.
    const valid = mime === "video/mp4" ? head.slice(4, 8) === "ftyp"
      : mime === "video/webm" ? head.startsWith("\x1a\x45\xdf\xa3")
      : head.startsWith(signatures[mime as ImageMime]) && (mime !== "image/webp" || head.slice(8) === "WEBP");
    if (bytes.length !== file.size || !valid) {
      item.invalid = "附件内容与声明的格式或大小不符，请重新选择。";
      return;
    }
    const digest = await crypto.subtle.digest("SHA-256", bytes);
    if (!current()) return;
    const sha256 = Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, "0")).join("");
    return { bytes, sha256 };
  } catch {
    item.invalid = "无法读取或校验附件，请重新选择。";
  }
}

export const uncertainWrites = new Set(["run_unresolved", "storage_error", "receipt_too_large", "invalid_result", "deadline_exceeded"]);

export function mediaFailure(item: MediaDraft, error: BridgeError) {
  const video = videoMime(item.file.type);
  if (error.code === "media_not_found") item.invalid = "附件已过期、被占用或归属不符，请重新选择。";
  if (error.code === "invalid_media") item.invalid = video
    ? "视频或分片无效，请重选带视频轨、时长不超过 60 秒的 MP4 或 WebM。" : "图片无效，请重新选择。";
  if (error.code === "media_quota_exceeded") return "本代暂存已满（共用 16 MiB、64 项）。请等待未认领项过期后再试。";
  if (error.code === "modality_unsupported") return "请核对当前模型的 " + (video ? "videoInput" : "imageInput")
    + "、角色输入模态及待回放的历史。图片和视频不能混用。";
  return "";
}

async function uploadVideo(data: Uint8Array, meta: VideoMetadata, scope: MediaScope, guard: WriteGuard,
  progress: (message: string) => void) {
  progress("开始上传…");
  const { upload_id } = await media_upload_begin({ ...guard, params: { ...scope, ...meta } });
  const target = { ...scope, upload_id };
  let offset = 0;
  while (offset < data.length) {
    if (!guard.current()) throw stopped;
    const part = data.subarray(offset, offset + videoChunkBytes);
    const params = { ...target, offset, data_b64: btoa(binary(part)) };
    const receipt = await media_upload_chunk({ ...guard, params }, data.length);
    if (!guard.current()) throw stopped;
    offset = receipt.next_offset;
    progress("已上传 " + Math.ceil(offset / videoChunkBytes) + "/" + Math.ceil(data.length / videoChunkBytes) + " 片");
  }
  if (!guard.current()) throw stopped;
  return media_upload_commit({ ...guard, params: target }, meta);
}

// A receipt belongs to the original file object. Never reuse an upload ID,
// guess the next offset or carry a staged file across scopes.
export async function stageMedia(item: MediaDraft, scope: MediaScope, guard: WriteGuard, refresh: () => void) {
  const { ack, current } = guard;
  if (!current() || mediaProblem(item, ack)) throw stopped;
  if (!item.staged) {
    const file = await readFile(item, current);
    if (!file || !current()) throw stopped;
    const { bytes, sha256 } = file;
    const mime = item.file.type as ImageMime | VideoMetadata["mime"];
    const progress = (message: string) => {
      item.progress = message;
      refresh();
    };
    try {
      const receipt = videoMime(mime)
        ? await uploadVideo(bytes, { mime, bytes: bytes.length, sha256 }, scope, guard, progress)
        : await media_upload({ params: { ...scope, mime, data_b64: btoa(binary(bytes)) }, ack, current },
            { mime, bytes: bytes.length, sha256 });
      item.staged = { scope, receipt };
    } catch (error) {
      const failure = error as BridgeError;
      if (uncertainWrites.has(failure.code)) {
        item.invalid = ["附件上传结果未知，尚未发起轮次。请重新选择附件。", failure.code, failure.request_id].filter(Boolean).join(" · ");
      }
      throw failure;
    } finally {
      delete item.progress;
      if (current()) refresh();
    }
  }
  if (!current()) throw stopped;
  const { receipt, scope: original, key } = item.staged;
  if (original.workspace !== scope.workspace || original.tree_id !== scope.tree_id) throw stopped;
  const params = { ...scope, media_id: receipt.media_id };
  const stat = await media_stat({ params, ack, current }, receipt);
  if (!current()) throw stopped;
  if (stat.state !== "staged" || (key && stat.workspace_key !== key)
      || stat.bytes !== receipt.bytes || stat.sha256 !== receipt.sha256) {
    item.invalid = "附件已绑定或暂存信息不符，请重新选择。";
    throw stopped;
  }
  item.staged.key = stat.workspace_key;
  return receipt.media_id;
}
