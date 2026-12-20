import { imageMime, supportsImageChunked, supportsVideoInput, videoMime } from "./protocol-helpers";
import { iconReason, starIcon } from "./star-icons";
import { bindContextMenu, controlItem } from "./context-menu";
import { t, locale } from "./i18n";
import {
  media_stat, media_upload, media_upload_begin, media_upload_chunk, media_upload_commit, type WriteGuard,
} from "./bridge";
import { compressImage, drawImage, previewDraft } from "./media-view";
import { antigravityImageHint, element, uncertainWrites } from "./turn";
import { inlineImageBytes, maxImageBytes, maxImages, maxVideoBytes, mediaChunkBytes, type BridgeError, type CoreId, type ImageMime, type MediaMetadata, type MediaReceipt, type MediaScope, type Negotiated } from "./types";
import "./media-input.css";

const signatures = {
  "image/png": "\x89PNG\r\n\x1a\n",
  "image/jpeg": "\xff\xd8\xff",
  "image/webp": "RIFF",
};
const images = Object.keys(signatures).join(",");
const videos = "video/mp4,video/webm";
const claudeRequestBytes = 20 << 20;
const accept = { image: images, video: videos, both: images + "," + videos };
const labels = { image: t("图片", "image"), video: t("视频", "video"), both: t("附件", "attachment") };
const videoLimit = t("一个 MP4 或 WebM 视频，最多 8 MiB、60 秒", "one MP4 or WebM video up to 8 MiB and 60 seconds");
const mixed = t("一轮只能发送多张图片或一个视频，不能混用。", "Send images or a single video per turn. They cannot be mixed.");
const mismatch = t("附件内容与声明的格式或大小不符，请重新选择。", "Attachment content does not match the declared format or size. Select it again.");
const unreadable = t("无法读取或解码附件，请重新选择。", "Could not read or decode the attachment. Select it again.");

export interface MediaDraft {
  file: File;
  instance: CoreId;
  compressed?: boolean;
  invalid?: string;
  progress?: string;
  staged?: { scope: MediaScope; receipt: MediaReceipt; key?: string };
}

function sizeLabel(bytes: number) {
  const unit = bytes >= (1 << 20) ? 1 << 20 : 1024;
  return (bytes / unit).toLocaleString(locale, { maximumFractionDigits: 2 }) + (unit === 1024 ? " KiB" : " MiB");
}

export function imageLimits(ack: Negotiated | undefined, driver?: string, protocol?: string, acpImage?: boolean) {
  const conservative = driver === "acp" && !acpImage;
  const count = conservative ? 1 : driver === "claude" || driver === "codex" ? 16 : maxImages;
  const chunked = ack && supportsImageChunked(ack);
  const bytes = !chunked ? inlineImageBytes
    : driver === "claude" || protocol === "anthropic-messages" || conservative ? 5 << 20 : maxImageBytes;
  const limit = sizeLabel(bytes);
  const blocked = driver === "antigravity" ? antigravityImageHint : driver === "acp" && acpImage === false
    ? t("此 ACP 程序未声明支持图片。请在提供方中重新检查，或改用支持图片的会话。",
      "This ACP program did not advertise image input. Check it again in Providers or use an image-capable session.") : "";
  const hint = t(`最多 ${count} 张图片，单张 ≤ ${limit}。`, `Up to ${count} ${count === 1 ? "image" : "images"}, ${limit} each. `)
    + (!chunked ? t("本次连接未启用图片分块。", "Chunked images are unavailable. ") : "")
    + (conservative ? t("尚未确认 ACP 识图能力，以会话协商为准。", "Image support is unconfirmed and negotiated per ACP session. ")
      : driver === "acp" ? t("以 ACP 会话协商为准，编码后请求最多 32 MiB。", "Negotiated per ACP session, up to 32 MiB per encoded request. ")
      : driver === "claude" ? t("Claude Code 编码后整条请求（含正文与图片）最多 20 MiB。", "Claude Code allows 20 MiB per encoded request, including text and images. ")
      : driver === "codex" ? "" : t("Anthropic 单张上限 5 MiB。", "Anthropic allows 5 MiB per image. "))
    + t("请求总量由 Core 和提供方核定。", "Core and the provider check the total request size.");
  return { count, bytes, hint, blocked, requestBytes: driver === "acp" ? 32 << 20 : driver === "claude" ? claudeRequestBytes : 0 };
}

type Limits = ReturnType<typeof imageLimits>;
const seedLimits = { count: 1, bytes: inlineImageBytes, hint: t("一张图片，最多 512 KiB。", "One image up to 512 KiB."), blocked: "", requestBytes: 0 };

function tooMany(limit: number) {
  return t("最多添加 " + limit + " 张图片。请减少数量后再试。", "You can add up to " + limit + " images. Choose fewer files.");
}

function tooLarge(file: File, limit: number) {
  const label = file.name + " · " + file.size.toLocaleString(locale) + t(" 字节", " bytes");
  return label + t("，超过单张上限 ", " exceeds the per-image limit of ") + sizeLabel(limit)
    + t("。请压缩此图或移除。", ". Compress or remove this image.");
}

export function mediaProblem(item: MediaDraft, ack: Negotiated, required?: "image" | "video",
  limit = required ? inlineImageBytes : supportsImageChunked(ack) ? maxImageBytes : inlineImageBytes) {
  if (item.invalid) return item.invalid;
  if (item.instance !== ack.instance_id) return t("Core 实例已更换，请重新选择附件。", "Core instance changed. Select the attachment again.");
  if (!ack.capabilities.includes("media")) return t("本次连接不支持附件，请重新连接或移除附件。",
    "This connection does not support attachments. Reconnect or remove the attachment.");
  const { type, size } = item.file;
  if (required === "image" && !imageMime(type)) return t("请选择 PNG、JPEG 或 WebP 图片。", "Choose a PNG, JPEG or WebP image.");
  if (required === "video" && !videoMime(type)) return t("请选择 MP4 或 WebM 视频。", "Choose an MP4 or WebM video.");
  if (videoMime(type)) {
    if (!supportsVideoInput(ack)) return t("视频需要 media 权限。", "Video requires media permission.");
    if (!size || size > maxVideoBytes) return t("请选择非空且不超过 8 MiB 的短视频。", "Choose a nonempty video up to 8 MiB.");
  } else {
    if (!imageMime(type) || !size) return t("请选择非空的 PNG、JPEG 或 WebP 图片。", "Choose a nonempty PNG, JPEG or WebP image.");
    if (size > limit) return tooLarge(item.file, limit);
  }
  return "";
}

function listProblem(items: MediaDraft[], limits: Limits) {
  if (limits.blocked) return limits.blocked;
  if (items.length > 1 && items.some(item => videoMime(item.file.type))) return mixed;
  return items.length > limits.count ? tooMany(limits.count) : "";
}

export function mediaListProblem(items: MediaDraft[], ack: Negotiated, limits: Limits) {
  const blocked = listProblem(items, limits);
  if (blocked) return blocked;
  for (const item of items) {
    const error = mediaProblem(item, ack, undefined, limits.bytes);
    if (error) return error;
  }
  // Base64 alone can exhaust the budget. Core checks the complete request.
  if (limits.requestBytes && items.reduce((size, item) => size + 4 * Math.ceil(item.file.size / 3), 0) >= limits.requestBytes) {
    if (limits.requestBytes === claudeRequestBytes) return t("编码后的图片已占满 Claude Code 请求的 20 MiB 上限，请压缩或移除部分图片。",
      "Encoded images fill the 20 MiB Claude Code request limit. Compress or remove some images.");
    return t("编码后的图片已占满 ACP 请求的 32 MiB 上限，请压缩或移除部分图片。",
      "Encoded images fill the 32 MiB ACP request limit. Compress or remove some images.");
  }
  return "";
}

interface Selection {
  ack: Negotiated;
  current(): boolean;
  unchanged(): boolean;
  problem?(item: MediaDraft): string;
}

function validHeader(bytes: Uint8Array, mime: string) {
  const head = binary(bytes.subarray(0, 12));
  // Core checks the container, tracks and duration on commit.
  return mime === "video/mp4" ? head.slice(4, 8) === "ftyp"
    : mime === "video/webm" ? head.startsWith("\x1a\x45\xdf\xa3")
    : head.startsWith(signatures[mime as ImageMime]) && (mime !== "image/webp" || head.slice(8) === "WEBP");
}

function mediaCard() {
  const root = element("div", "", "image-file");
  const thumb = element("button", "", "quiet image-thumbnail");
  thumb.setAttribute("aria-haspopup", "dialog");
  const name = element("bdi");
  const info = element("div", "", "image-info");
  const size = element("span");
  const dimensions = element("span");
  const progress = element("span");
  const remove = element("button", "", "icon image-remove");
  remove.append(starIcon("close"));
  const controls = element("div", "", "image-order");
  const left = element("button", "", "quiet icon");
  left.append(starIcon("back"));
  const right = element("button", "", "quiet icon");
  right.append(starIcon("forward"));
  const compress = element("button", t("压缩此图", "Compress"), "quiet image-compress");
  const actions = [
    [thumb, t("预览图片", "Preview image")], [left, t("左移", "Move left")],
    [right, t("右移", "Move right")], [compress, t("压缩此图", "Compress image")],
    [remove, t("移除附件", "Remove attachment")],
  ] as const;
  controls.append(left, right);
  info.append(name, dimensions, size, progress, compress);
  root.append(thumb, info, remove, controls);
  return { root, thumb, name, size, dimensions, progress, remove, left, right, controls, compress, actions };
}

function release(canvas?: HTMLCanvasElement) {
  if (canvas) canvas.width = canvas.height = 0;
}

type Card = ReturnType<typeof mediaCard> & { painting?: () => boolean };
type Batch = { target: Selection; items: MediaDraft[]; message: string; compressing?: boolean; replace?: boolean };

// Drafts retain Files and verified receipts only. The picker owns the
// current view's bounded thumbnails, pending selections and modal preview.
export function createMediaPicker(
  begin: () => Selection | undefined, change: (items: MediaDraft[]) => void, focus: HTMLElement, refresh: () => void, icon?: SVGSVGElement,
) {
  let kind: keyof typeof accept = "image";
  let limits = seedLimits;
  let shown: MediaDraft[] = [];
  let pending: Batch | undefined;
  let notice: { text: string; current(): boolean; replacement?: MediaDraft } | undefined;
  let preview: ReturnType<typeof previewDraft> | undefined;
  let opening = 0;
  const cards = new Map<MediaDraft, Card>();
  const pick = element("button", t("添加图片", "Add image"), "quiet image-pick");
  if (icon) {
    pick.classList.add("icon");
    pick.replaceChildren(icon);
  }
  const row = element("div", "", "media-draft");
  const strip = element("div", "", "image-strip");
  const status = element("div", "", "image-status");
  const compressSeed = element("button", t("压缩此图", "Compress image"), "quiet image-compress");
  compressSeed.onclick = () => { if (notice?.replacement) void compress(notice.replacement); };
  status.setAttribute("role", "status");
  row.append(strip, status, compressSeed);

  function cancel() {
    opening++;
    pending = notice = undefined;
    preview?.close();
    preview = undefined;
  }
  function reset() {
    cancel();
    for (const card of cards.values()) release(card.thumb.querySelector("canvas") ?? undefined);
    cards.clear();
    strip.replaceChildren();
    shown = [];
  }
  function warn(text: string, replacement?: MediaDraft) {
    const owner = begin();
    if (owner) notice = { text, current: () => owner.current() && owner.unchanged(), ...(replacement && { replacement }) };
    refresh();
  }
  function edit(items: MediaDraft[]) {
    cancel();
    change(items);
  }
  function move(index: number, delta: number) {
    const items = shown.slice();
    const other = index + delta;
    if (!items[other]) return;
    [items[index], items[other]] = [items[other], items[index]];
    edit(items);
    cards.get(items[other])?.thumb.focus();
  }

  function open(file: File, owner: Selection, confirm?: () => void) {
    const version = opening;
    preview = previewDraft(file, () => version === opening && owner.current() && owner.unchanged(), confirm);
    const view = preview;
    view.dialog.addEventListener("close", () => {
      if (preview === view) preview = undefined;
    });
  }

  async function compress(item: MediaDraft) {
    const target = begin();
    if (!target || pending) return;
    const limit = limits.bytes;
    const batch = { target, items: [], message: t("正在本地压缩…", "Compressing locally…"), compressing: true };
    const current = () => pending === batch && target.current() && target.unchanged();
    pending = batch;
    notice = undefined;
    refresh();
    const file = await compressImage(item.file, limit, current).catch(() => undefined);
    if (!current()) return;
    pending = undefined;
    refresh();
    if (!file) return warn(item.file.name + t(" 无法压缩到上限内，请更换图片。", " could not be compressed within the limit. Choose a different image."));
    open(file, target, () => {
      const replacement = { file, instance: item.instance, compressed: true };
      edit(limits === seedLimits ? [replacement] : shown.map(existing => existing === item ? replacement : existing));
    });
  }

  function thumbnail(card: Card, canvas: HTMLCanvasElement, resolution: string) {
    card.thumb.replaceChildren(canvas);
    card.dimensions.textContent = resolution;
    card.thumb.disabled = pick.disabled;
  }

  // A second drop may extend a batch while an earlier file is decoding.
  // Only commit results to the revision that accepted the selection.
  async function choose(batch: Batch) {
    const { target, items } = batch;
    const current = () => pending === batch && target.current() && target.unchanged();
    const ready = new Map<MediaDraft, Card>();
    let error = "";
    try {
      for (const [index, item] of items.entries()) {
        const { file } = item;
        batch.message = t("正在校验附件 ", "Checking attachment ") + (index + 1) + "/" + items.length + "…";
        refresh();
        const card = mediaCard();
        const canvas = element("canvas");
        try {
          const bytes = new Uint8Array(await file.slice(0, 12).arrayBuffer());
          if (!current()) return;
          if (!validHeader(bytes, file.type)) throw new Error(mismatch);
          if (imageMime(file.type)) {
            const resolution = await drawImage(file, canvas, current, 192);
            if (!resolution || !current()) return;
            thumbnail(card, canvas, resolution);
          }
          ready.set(item, card);
        } catch (cause) {
          if (!current()) return;
          error ||= file.name + " · " + (cause instanceof Error && cause.message === mismatch ? mismatch : unreadable);
        } finally {
          if (!ready.has(item)) release(canvas);
        }
      }
      if (!current()) return;
      const accepted = [...ready.keys()];
      const next = batch.replace ? accepted : shown.concat(accepted);
      const blocked = listProblem(next, limits) || accepted.map(item => target.problem?.(item)).find(Boolean);
      pending = undefined;
      if (blocked || !accepted.length) return warn(blocked || error);
      // A failed replacement must leave the previous workflow seed intact.
      if (limits === seedLimits && shown.length && imageMime(accepted[0].file.type) && accepted[0].file.size > limits.bytes) {
        return warn(tooLarge(accepted[0].file, limits.bytes), accepted[0]);
      }
      const rejected = notice?.text;
      for (const [item, card] of ready) cards.set(item, card);
      ready.clear();
      edit(next);
      if (error || rejected) warn([error && t("部分附件未添加。", "Some files were not added. ") + error, rejected].filter(Boolean).join(" "));
      cards.get(accepted.at(-1)!)?.root.scrollIntoView({ block: "nearest", inline: "nearest" });
      const active = document.activeElement;
      if (!active || active === document.body || active === pick || active === focus || row.contains(active)) {
        focus.focus({ preventScroll: true });
      }
    } finally {
      for (const card of ready.values()) release(card.thumb.querySelector("canvas") ?? undefined);
      if (pending === batch) {
        pending = undefined;
        refresh();
      }
    }
  }

  function receive(files: (File | null)[], target = begin(), replaceVideo = false) {
    opening++;
    if (!target || !target.current() || !target.unchanged() || pending?.compressing) return;
    if (limits.blocked) return warn(limits.blocked);
    if (!files.length || files.some(file => !file)) return warn(unreadable);
    const replace = limits === seedLimits || replaceVideo;
    const prior = replace ? [] : shown.concat(pending?.items ?? []);
    if (prior.length + files.length > limits.count) return warn(tooMany(limits.count)
      + t(" 本批未添加，已有附件保留。", " This batch was not added. Existing files were kept."));
    const items = files.map(file => ({ file: file!, instance: target.ack.instance_id }));
    const blocked = listProblem(prior.concat(items), limits);
    if (blocked) return warn(blocked);
    for (const item of items) {
      // Over-limit images remain visible until explicitly compressed or removed.
      const required = replaceVideo ? "video" : kind === "both" ? undefined : kind;
      const problem = mediaProblem(item, target.ack, required, Infinity) || target.problem?.(item);
      if (problem) return warn(item.file.name + " · " + problem + t(" 本批未添加。", " This batch was not added."));
    }
    notice = undefined;
    if (!replace && pending) {
      pending.items.push(...items);
      return;
    }
    pending = { target, items, message: "", replace };
    void choose(pending);
  }
  pick.onclick = () => {
    if (pick.disabled || pick.hidden) return;
    if (limits.blocked) return warn(limits.blocked);
    const target = begin();
    if (!target) return;
    const version = ++opening;
    const input = element("input");
    const replaceVideo = kind === "both" && shown.length === 1 && videoMime(shown[0].file.type);
    input.type = "file";
    input.multiple = !replaceVideo && limits !== seedLimits && kind !== "video";
    input.accept = replaceVideo ? videos : accept[kind];
    input.onchange = () => {
      if (version === opening && input.files?.length) receive(Array.from(input.files), target, replaceVideo);
    };
    input.click();
  };

  function render(items: MediaDraft[], ack: Negotiated | undefined, locked: boolean, allowed: keyof typeof accept, policy = seedLimits) {
    kind = allowed;
    const sizeChanged = limits.bytes !== policy.bytes;
    limits = policy;
    const enabled = ack?.capabilities.includes("media");
    if (notice && !notice.current()) notice = undefined;
    if (pending && !pending.target.current()) pending = undefined;
    if (pending && !pending.target.unchanged()) {
      const target = pending.target;
      pending = undefined;
      notice = { text: t("草稿已更改，本次附件操作已取消。", "Draft changed. Attachment action cancelled."), current: target.current };
    }
    if (preview && !preview.current()) preview.close();
    pick.disabled = locked || !enabled || !!pending?.compressing;
    const replaceVideo = kind === "both" && items.length === 1 && videoMime(items[0].file.type);
    const hint = kind === "video" || replaceVideo ? videoLimit : "PNG / JPEG / WebP · " + limits.hint
      + (kind === "both" ? t(" 或", " Or ") + videoLimit : "");
    const lockReason = locked ? t("草稿已锁定。", "Draft locked.") : "";
    pick.title = lockReason || (pending?.compressing ? pending.message
      : enabled ? limits.blocked || hint + t(" 提交时才上传。", " Uploaded only on submission.")
      : t("本次连接不支持此附件。", "This connection does not support this attachment."));
    const title = (replaceVideo || items.length && limits === seedLimits ? t("重选", "Replace ") : t("添加", "Add "))
      + labels[replaceVideo ? "video" : kind];
    if (icon) {
      pick.setAttribute("aria-label", title);
      pick.title = title + " · " + pick.title;
    }
    else if (pick.textContent !== title) pick.textContent = title;
    const changed = shown.length !== items.length || shown.some((item, i) => item !== items[i]);
    shown = items;
    if (changed) {
      for (const [item, card] of cards) {
        if (items.includes(item)) continue;
        release(card.thumb.querySelector("canvas") ?? undefined);
        cards.delete(item);
      }
      strip.replaceChildren(...items.map(item => {
        if (!cards.has(item)) {
          const card = mediaCard();
          cards.set(item, card);
          bindContextMenu(card.root, () => {
            const owner = begin();
            const index = shown.indexOf(item);
            const items = card.actions.filter(([button]) => !button.closest("[hidden]"))
              .map(([button, label]) => ({ ...controlItem(button, label), danger: button === card.remove }));
            return { items, current: () => !!owner && owner.current() && owner.unchanged()
              && index >= 0 && shown[index] === item && cards.get(item) === card };
          });
        }
        return cards.get(item)!.root;
      }));
    }
    let oversized = "";
    for (const [i, item] of items.entries()) {
      const card = cards.get(item)!;
      const { root, thumb, remove, left, right, controls, compress: compressButton } = card;
      const { file } = item;
      const invalid = item.invalid || ack && item.instance !== ack.instance_id;
      const video = videoMime(file.type);
      const large = !video && file.size > limits.bytes;
      if (large && !invalid) oversized ||= tooLarge(file, limits.bytes);
      const live = () => cards.get(item) === card && shown[i] === item && !remove.disabled;
      // Turn events and progress updates may arrive often. Rebind controls
      // only when the user changes the list or its order.
      if (changed) {
        const label = (i + 1) + " · " + file.name;
        for (const [button, action] of card.actions) {
          button.title = action + " · " + label;
          button.setAttribute("aria-label", button.title);
        }
        card.name.title = card.name.textContent = label;
        card.size.title = file.size.toLocaleString(locale) + t(" 字节", " bytes");
        controls.hidden = items.length < 2;
        compressButton.onclick = () => { if (live()) void compress(item); };
        left.onclick = () => { if (live()) move(i, -1); };
        right.onclick = () => { if (live()) move(i, 1); };
        remove.onclick = () => {
          if (!live()) return;
          edit(shown.filter(value => value !== item));
          (pick.disabled || pick.hidden ? focus : pick).focus();
        };
        thumb.onclick = () => {
          const owner = begin();
          if (owner && live() && !thumb.disabled) open(file, owner);
        };
      }
      if (changed || sizeChanged) card.size.textContent = large ? file.size.toLocaleString(locale) + " B" : sizeLabel(file.size);
      const duration = item.staged?.receipt.duration_ms;
      const progress = invalid ? t("请重选", "Select again") : item.progress
        ?? (large ? t("超过上限", "Too large") : duration ? (duration / 1000).toLocaleString(locale) + t(" 秒", " s")
          : item.staged ? t("已暂存", "Staged") : item.compressed ? t("已压缩", "Compressed") : t("本地", "Local"));
      if (card.progress.textContent !== progress) card.progress.textContent = progress;
      root.classList.toggle("image-warning", !!invalid || large);
      compressButton.hidden = (!large && (!oversized || video)) || !!invalid;
      compressButton.disabled = locked || !!pending || !enabled;
      remove.disabled = locked;
      left.disabled = locked || i === 0;
      right.disabled = locked || i === items.length - 1;
      iconReason(remove, lockReason);
      iconReason(left, lockReason || (i === 0 ? t("已是第一个附件。", "First attachment.") : ""));
      iconReason(right, lockReason || (i === items.length - 1 ? t("已是最后一个附件。", "Last attachment.") : ""));
      thumb.hidden = video || !!invalid || !enabled;
      thumb.disabled = pick.disabled || !thumb.childElementCount;
      if (card.painting && !card.painting()) delete card.painting;
      const owner = !thumb.hidden && !thumb.childElementCount && !card.painting && !pick.disabled && begin();
      if (owner) {
        const canvas = element("canvas");
        const current = (): boolean => card.painting === current && live() && !item.invalid && owner.current() && owner.unchanged();
        card.painting = current;
        void drawImage(file, canvas, current, 192).then(resolution => {
          if (resolution && current()) thumbnail(card, canvas, resolution);
          else release(canvas);
        }, () => {
          if (current()) card.dimensions.textContent = t("预览失败，请重选", "Preview failed. Select again.");
        }).finally(() => { if (card.painting === current) delete card.painting; });
      }
    }
    const message = notice?.text ?? pending?.message ?? oversized;
    compressSeed.hidden = !notice?.replacement;
    compressSeed.disabled = pick.disabled || !!pending;
    if (status.textContent !== message) status.textContent = message;
    status.hidden = !message;
    status.classList.toggle("error", !!notice || !!oversized && !pending);
    strip.hidden = !items.length;
    row.hidden = !items.length && !message;
  }
  return { pick, row, render, cancel, reset, receive, get checking() { return !!pending; } };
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
    if (bytes.length !== file.size || !validHeader(bytes, file.type)) {
      item.invalid = mismatch;
      return;
    }
    const digest = await crypto.subtle.digest("SHA-256", bytes);
    if (!current()) return;
    const sha256 = Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, "0")).join("");
    return { bytes, sha256 };
  } catch {
    if (current()) item.invalid = t("无法读取或校验附件，请重新选择。", "Could not read or verify the attachment. Select it again.");
  }
}

export function mediaFailure(item: MediaDraft, error: BridgeError, multiple = false) {
  const video = videoMime(item.file.type);
  if (multiple && (error.code === "media_not_found" || error.code === "invalid_media")) {
    return t("有图片已过期或无效。草稿已保留，下次提交时将逐张重新核实。",
      "An image expired or is invalid. Your draft is saved. Each image will be verified on your next submission.");
  }
  if (error.code === "media_not_found") item.invalid = t("附件已过期、被占用或归属不符，请重新选择。",
    "The attachment expired, is in use or belongs elsewhere. Select it again.");
  if (error.code === "invalid_media") item.invalid = video
    ? t("视频或分片无效，请重选带视频轨、时长不超过 60 秒的 MP4 或 WebM。",
      "Invalid video or chunk. Choose an MP4 or WebM file with a video track up to 60 seconds.") : t("图片无效，请重新选择。", "Invalid image. Choose another image.");
  if (error.code === "media_quota_exceeded") return t("暂存已满。请减少附件，或等待未认领项过期后再试。",
    "Temporary storage is full. Remove some attachments or wait for unused uploads to expire.");
  if (error.code === "modality_unsupported") {
    return video ? t("请核对模型的 videoInput、模板输入模态及待回放的历史。图片和视频不能混用。",
      "Check videoInput, profile inputs and history to replay. Images and videos cannot be mixed.")
      : t("请核对识图能力（Native 的 imageInput 或 ACP 的 promptCapabilities.image）、图片数量和大小、模板输入及待回放的历史。",
        "Check image support (Native imageInput or ACP promptCapabilities.image), image count and size, profile inputs and history to replay.");
  }
  return "";
}

async function uploadChunks(data: Uint8Array, meta: MediaMetadata, scope: MediaScope, guard: WriteGuard,
  progress: (message: string) => void) {
  progress(t("开始上传…", "Starting upload…"));
  const { upload_id } = await media_upload_begin({ ...guard, params: { ...scope, ...meta } });
  const target = { ...scope, upload_id, ...(imageMime(meta.mime) && { mime: meta.mime }) };
  let offset = 0;
  while (offset < data.length) {
    if (!guard.current()) throw stopped;
    const part = data.subarray(offset, offset + mediaChunkBytes);
    const params = { ...target, offset, data_b64: btoa(binary(part)) };
    const receipt = await media_upload_chunk({ ...guard, params }, data.length);
    if (!guard.current()) throw stopped;
    offset = receipt.next_offset;
    if (videoMime(meta.mime)) {
      const count = Math.ceil(offset / mediaChunkBytes) + "/" + Math.ceil(data.length / mediaChunkBytes);
      progress(t(`已上传 ${count} 片`, `Uploaded ${count} chunks`));
    }
  }
  if (!guard.current()) throw stopped;
  return media_upload_commit({ ...guard, params: target }, meta);
}

// A receipt belongs to the original file object. Never reuse an upload ID,
// guess the next offset or carry a staged file across scopes.
export async function stageMedia(item: MediaDraft, scope: MediaScope, guard: WriteGuard, refresh: () => void, workspaceKey?: string) {
  const { ack, current } = guard;
  if (!current() || mediaProblem(item, ack)) throw stopped;
  if (!item.staged) {
    const file = await readFile(item, current);
    if (!file || !current()) throw stopped;
    const { bytes, sha256 } = file;
    const mime = item.file.type as MediaMetadata["mime"];
    const progress = (message: string) => {
      item.progress = message;
      refresh();
    };
    try {
      const receipt = videoMime(mime) || bytes.length > inlineImageBytes
        ? await uploadChunks(bytes, { mime, bytes: bytes.length, sha256 }, scope, guard, progress)
        : await media_upload({ params: { ...scope, mime, data_b64: btoa(binary(bytes)) }, ack, current },
            { mime, bytes: bytes.length, sha256 });
      if (!current()) throw stopped;
      item.staged = { scope, receipt };
    } catch (error) {
      const failure = error as BridgeError;
      if (uncertainWrites.has(failure.code)) {
        item.invalid = [t("附件上传结果未知，尚未发起轮次。请重新选择附件。",
          "Attachment upload result unknown. The turn has not started. Select the attachment again."), failure.code, failure.request_id].filter(Boolean).join(" · ");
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
  if (stat.state !== "staged" || (key && stat.workspace_key !== key) || (workspaceKey && stat.workspace_key !== workspaceKey)
      || stat.bytes !== receipt.bytes || stat.sha256 !== receipt.sha256) {
    item.invalid = t("附件已绑定或暂存信息不符，请重新选择。", "Attachment already bound or staging details do not match. Select it again.");
    throw stopped;
  }
  item.staged.key = stat.workspace_key;
  return receipt.media_id;
}
