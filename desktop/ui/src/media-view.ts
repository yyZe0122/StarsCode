import { supportsVideoInput, videoMime, supportsMethod } from "./protocol-helpers";
import { iconButton } from "./star-icons";
import { bindContextMenu, controlItem, type MenuItem } from "./context-menu";
import { t, locale } from "./i18n";
import { media_export, media_read, type WriteGuard } from "./bridge";
import { pathButton } from "./path-picker";
import type { ThreadSession } from "./session";
import { element, uncertainWrites } from "./turn";
import { type BridgeError, type MediaRef, type Negotiated } from "./types";
import "./media-view.css";

const chunkSize = 65536;

// The reference comes from a checked history row or the current approval.
// No partial data is exposed to a decoder, a DOM attribute or an event.
async function readCommitted(workspace: string, ref: MediaRef, guard: WriteGuard) {
  const { tree_id, media_id, bytes, mime, sha256 } = ref;
  const data = new Uint8Array(bytes);
  for (let offset = 0; offset < bytes;) {
    if (!guard.current()) return;
    const params = { workspace, tree_id, media_id, offset, length: chunkSize };
    const part = await media_read({ ...guard, params }, ref);
    if (!guard.current()) return;
    const next = Math.min(bytes, offset + chunkSize);
    if (Object.keys(part).length !== 8 || part.media_id !== media_id || part.bytes !== bytes
      || part.mime !== mime || part.sha256 !== sha256 || part.offset !== offset || part.next_offset !== next
      || part.eof !== (next === bytes) || typeof part.data_b64 !== "string"
      || part.data_b64.length !== Math.ceil((next - offset) / 3) * 4) throw new Error();
    const binary = atob(part.data_b64);
    if (binary.length !== next - offset || btoa(binary) !== part.data_b64) throw new Error();
    for (let i = 0; i < binary.length; i++) data[offset + i] = binary.charCodeAt(i);
    offset = next;
  }
  const digest = await crypto.subtle.digest("SHA-256", data);
  if (!guard.current()) return;
  if (Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, "0")).join("") !== sha256) throw new Error();
  return new Blob([data], { type: mime });
}

function releaseVideo(body: HTMLElement) {
  const video = body.querySelector("video");
  if (!video) return;
  const url = video.src;
  video.onerror = null;
  video.pause();
  video.removeAttribute("src");
  video.load();
  video.remove();
  URL.revokeObjectURL(url);
}

// Serialize decodes across picker batches, view changes and previews. A
// cancelled view may still have one browser decode in flight.
let imageQueue = Promise.resolve();
export function drawImage(blob: Blob, canvas: HTMLCanvasElement, current: () => boolean, limit = 2048) {
  const work = imageQueue.then(() => current() ? paint(blob, canvas, current, limit) : undefined);
  imageQueue = work.then(() => {}, () => {});
  return work;
}

async function paint(blob: Blob, canvas: HTMLCanvasElement, current: () => boolean, limit: number) {
  const bitmap = await createImageBitmap(blob);
  try {
    if (!current()) return;
    const scale = Math.min(1, limit / Math.max(bitmap.width, bitmap.height));
    canvas.width = Math.max(1, Math.round(bitmap.width * scale));
    canvas.height = Math.max(1, Math.round(bitmap.height * scale));
    canvas.getContext("2d")!.drawImage(bitmap, 0, 0, canvas.width, canvas.height);
    return bitmap.width + " × " + bitmap.height;
  } finally {
    bitmap.close();
  }
}

// Only the explicit compression action calls this. Keep the source File
// unchanged until the user has seen and accepted the encoded result.
export async function compressImage(file: File, limit: number, current: () => boolean) {
  let canvas = element("canvas");
  try {
    if (!await drawImage(file, canvas, current, 4096)) return;
    for (let step = 0; step < 10 && current(); step++) {
      const blob = await new Promise<Blob | null>(resolve => canvas.toBlob(resolve, "image/webp", 0.88));
      if (!current() || !blob || blob.type !== "image/webp") return;
      if (blob.size && blob.size <= limit) {
        return new File([blob], file.name.replace(/\.[^.]*$/, "") + ".webp", { type: blob.type });
      }
      const next = element("canvas");
      next.width = Math.max(1, Math.floor(canvas.width * 0.75));
      next.height = Math.max(1, Math.floor(canvas.height * 0.75));
      next.getContext("2d")!.drawImage(canvas, 0, 0, next.width, next.height);
      canvas.width = canvas.height = 0;
      canvas = next;
    }
  } finally {
    canvas.width = canvas.height = 0;
  }
}

function imageCanvas(label: string) {
  const canvas = element("canvas");
  canvas.setAttribute("role", "img");
  canvas.setAttribute("aria-label", label);
  return canvas;
}

export function previewDraft(file: File, valid: () => boolean, confirm?: () => void) {
  const title = t("预览草稿图片", "Preview draft image");
  const view = openMediaDialog(title, valid);
  const status = element("p", t("正在读取本地图片…", "Reading the local image…"));
  status.setAttribute("role", "status");
  const canvas = imageCanvas(title);
  canvas.hidden = true;
  view.body.append(status, canvas);
  void drawImage(file, canvas, view.current).then(dimensions => {
    if (!dimensions || !view.current()) return;
    const bytes = file.size.toLocaleString(locale) + t(" 字节", " bytes");
    status.textContent = [dimensions, bytes, confirm ? t("已压缩为 WebP", "Compressed to WebP") : t("本地文件", "Local file")].join(" · ");
    if (confirm) {
      const apply = element("button", t("使用压缩图", "Use compressed image"), "primary");
      apply.onclick = () => {
        if (!view.current()) return;
        view.close();
        confirm();
      };
      status.append(" ", apply);
    }
    canvas.hidden = false;
  }, () => {
    if (view.current()) status.textContent = t("无法解码本地图片，请重新选择。", "Could not decode the local image. Select it again.");
  });
  return view;
}

async function preview(body: HTMLElement, workspace: string, ref: MediaRef, guard: WriteGuard) {
  const video = videoMime(ref.mime);
  const kind = video ? t("视频", "video") : t("图片", "image");
  const status = element("p", t(`正在读取并校验${kind}…`, `Reading and verifying ${kind}…`));
  status.setAttribute("role", "status");
  body.append(status);
  try {
    const blob = await readCommitted(workspace, ref, guard);
    if (!blob || !guard.current()) return;
    if (video) {
      const player = element("video");
      player.setAttribute("aria-label", t("已校验的待审视频", "Verified video for review"));
      player.controls = true;
      player.autoplay = false;
      player.preload = "metadata";
      player.setAttribute("controlslist", "nodownload noremoteplayback");
      player.disablePictureInPicture = true;
      player.disableRemotePlayback = true;
      player.oncontextmenu = event => event.preventDefault();
      player.ondragstart = event => event.preventDefault();
      player.onerror = () => {
        releaseVideo(body);
        if (guard.current()) status.textContent = t("此视频解码失败或当前系统不支持其编码。",
          "Could not decode the video. Your system may not support this codec.");
      };
      status.textContent = t("长度和 SHA-256 已核对。使用播放器开始播放。", "Length and SHA-256 verified. Use the player to start playback.");
      player.src = URL.createObjectURL(blob);
      body.append(player);
      return;
    }
    const canvas = imageCanvas(t("已校验的图片", "Verified image"));
    canvas.hidden = true;
    body.append(canvas);
    const dimensions = await drawImage(blob, canvas, guard.current);
    if (!dimensions || !guard.current()) return;
    status.textContent = dimensions + t(" · SHA-256 已核对", " · SHA-256 verified");
    canvas.hidden = false;
  } catch (error) {
    if (!guard.current()) return;
    const code = (error as BridgeError)?.code;
    status.textContent = code === "media_not_found" ? t(`未找到此${kind}，请重新核实所属会话。`,
      `Could not find this ${kind}. Check the conversation it belongs to.`)
      : code === "storage_error" ? t("Core 无法核实完整副本，请检查存储。", "Core could not verify the complete copy. Check storage.")
      : t(`此${kind}读取、校验或解码失败。`, `Could not read, verify or decode this ${kind}.`);
  }
}

function relativeName(path: string) {
  if (!path.trim() || /[\u0000-\u001f<>:"|?*\uD800-\uDFFF]/u.test(path)) return false;
  return path.split(/[\\/]/).every(part => part && !/[. ]$/.test(part)
    && !/^\.(git|starscode)$/i.test(part)
    && !/^(con|prn|aux|nul|com[1-9¹²³]|lpt[1-9¹²³]) *(?:\.|$)/i.test(part));
}

function pathKey(path: string) {
  return path.replaceAll("\\", "/").toLowerCase();
}

function projectFile(workspace: string, selected: string) {
  // Check the absolute path before removing separators. A drive root needs
  // its slash, while a UNC share root can arrive with or without one.
  const root = workspace.replaceAll("\\", "/");
  if (!/^(?:[a-z]:\/|\/\/[^/?.][^/]*\/[^/]+(?:\/|$))/i.test(root)) return;
  const parts = selected.split(/[\\/]/);
  const base = root.replace(/\/+$/, "").split("/");
  if (parts.length <= base.length || !base.every((part, i) =>
    part !== "." && part !== ".." && part.toLowerCase() === parts[i].toLowerCase())) return;
  const relative = parts.slice(base.length).join("/");
  return relativeName(relative) && /\.webp$/i.test(relative) ? relative : undefined;
}

interface ExportRecord {
  workspace: string;
  ref: MediaRef;
  path: string;
  status: "pending" | "unknown" | "done" | "rejected";
  message: string;
}

function describe(record: ExportRecord) {
  const { workspace, path, message, ref } = record;
  return [workspace, path, t("树 ID ", "Tree ID ") + ref.tree_id, "SHA-256 " + ref.sha256, message].join("\n");
}

function openMediaDialog(title: string, valid: () => boolean) {
  const dialog = element("dialog", "", "media-view");
  dialog.setAttribute("aria-label", title);
  const header = element("header", "", "line");
  const close = iconButton(element("button", "", "quiet"), "close", t("关闭", "Close"));
  close.autofocus = true;
  header.append(element("h2", title), close);
  const body = element("section");
  body.tabIndex = 0;
  dialog.append(header, body);
  const current = () => dialog.open && valid();
  const release = () => {
    releaseVideo(body);
    const canvas = body.querySelector("canvas");
    if (canvas) canvas.width = canvas.height = 0;
    body.replaceChildren();
  };
  const dismiss = () => {
    release();
    dialog.close();
  };
  close.onclick = dismiss;
  dialog.oncancel = event => {
    event.preventDefault();
    dismiss();
  };
  dialog.onclose = () => {
    release();
    dialog.remove();
  };
  document.body.append(dialog);
  dialog.showModal();
  return { dialog, body, current, close: dismiss };
}

// One dialog owns the only active read. Durable effects are tracked separately
// so a late receipt cannot affect a different item, even after switching back.
export class MediaViewer {
  readonly records = element("button", t("另存回执", "Save receipts"), "quiet");
  private readonly exports = new Set<ExportRecord>();
  updateBlockers() {
    return [...this.exports].filter(r => r.status === "pending" || r.status === "unknown").map(r => ({
      target: { kind: "receipts" as const, workspace: r.workspace, row: () => this.records },
      location: r.workspace, reason: t("请等待图片另存回执或核实原目标文件。", "Wait for the image save receipt or verify the original target file."),
    }));
  }
  private active?: { dialog: HTMLDialogElement; current: () => boolean; close: () => void };

  constructor(private readonly session: ThreadSession) {
    window.addEventListener("pagehide", () => this.active?.close());
    this.records.hidden = true;
    this.records.setAttribute("aria-haspopup", "dialog");
    this.records.onclick = () => {
      const { workspace } = session;
      const { dialog, body } = this.open(t("本项目的另存回执", "Save receipts for this project"),
        () => workspace === session.workspace && session.connection.status !== "closed");
      const render = () => {
        body.replaceChildren();
        for (const record of this.exports) {
          if (record.workspace !== workspace) continue;
          body.append(element("p", describe(record)));
          if (record.status === "pending") continue;
          const dismiss = element("button", record.status === "unknown" ? t("已核实原目标文件，解除锁定", "Target file verified, unlock") : t("关闭此提示", "Dismiss"));
          dismiss.onclick = () => {
            this.exports.delete(record);
            this.update();
            if (this.records.hidden) dialog.close();
            else {
              render();
              body.focus();
            }
          };
          body.append(dismiss);
        }
      };
      this.refreshRecords = render;
      dialog.addEventListener("close", () => {
        if (this.refreshRecords === render) delete this.refreshRecords;
      });
      render();
    };
  }

  private refreshRecords?: () => void;

  update() {
    if (this.active && !this.active.current()) this.active.close();
    const items = [...this.exports].filter(record => record.workspace === this.session.workspace);
    this.records.hidden = !items.length;
    const label = items.some(item => item.status === "unknown") ? t("另存结果待核实", "Verify save") : t("另存回执", "Save receipts");
    if (this.records.textContent !== label) this.records.textContent = label;
  }

  private open(title: string, valid: () => boolean) {
    this.active?.close();
    const view = openMediaDialog(title, valid);
    this.active = view;
    view.dialog.addEventListener("close", () => {
      if (this.active === view) delete this.active;
      if (document.activeElement === document.body) {
        document.getElementById("output-scroll")!.focus({ preventScroll: true });
      }
    });
    return view;
  }

  row(ref: MediaRef, label: string, generated: boolean, ack: Negotiated) {
    const { session } = this;
    const { generation, workspace } = session;
    const row = element("div", "", "media-item");
    const video = videoMime(ref.mime);
    const info = label + " · " + ref.mime + " · " + ref.bytes.toLocaleString(locale) + t(" 字节", " bytes")
      + (ref.duration_ms ? " · " + (ref.duration_ms / 1000).toLocaleString(locale) + t(" 秒", " s") : "");
    const read = iconButton(element("button", "", "quiet"), "preview", video ? t("预览视频", "Preview video") : t("预览图片", "Preview image"));
    read.setAttribute("aria-haspopup", "dialog");
    row.append(element("span", info), read);
    const valid = () => row.isConnected && !row.closest("[hidden], fieldset:disabled")
      && session.generation === generation && session.workspace === workspace && session.selectedTree === ref.tree_id
      && !session.isRemoved(ref.tree_id) && !session.deleteBlocked && session.subscribed
      && session.connection.status === "connected" && session.connection.negotiated === ack
      && ack.capabilities.includes("media") && (!video || supportsVideoInput(ack));
    read.onclick = () => {
      if (!valid()) return;
      const { body, current } = this.open(label, valid);
      body.append(element("p", info), element("code", "SHA-256 " + ref.sha256));
      void preview(body, workspace, ref, { ack, current });
    };
    const items: MenuItem[] = [controlItem(read)];
    if (generated && ref.mime === "image/webp" && supportsMethod(ack, "media_export")) {
      const save = element("button", t("另存…", "Save as…"), "quiet");
      save.setAttribute("aria-haspopup", "dialog");
      const canExport = () => valid() && supportsMethod(ack, "media_export");
      const saveAs = (event: MouseEvent | KeyboardEvent) => {
        if (!event.isTrusted || event.detail > 1 || !canExport()) return;
        const { body, current } = this.open(t("另存生成图", "Save generated image"), canExport);
        body.append(element("p", info), element("code", "SHA-256 " + ref.sha256));
        this.destination(body, workspace, ref, { ack, current });
      };
      save.onclick = saveAs;
      items.push({ label: save.textContent!, run: saveAs });
      row.append(save);
    }
    bindContextMenu(row, () => ({ current: valid, items }));
    return row;
  }

  private destination(body: HTMLElement, workspace: string, ref: MediaRef, guard: WriteGuard) {
    const label = element("label", t("相对新文件名", "New relative file path"));
    const input = element("input");
    input.value = "starscode-" + Math.floor(Date.now() / 1000) + ".webp";
    input.placeholder = t("例如 images/result.webp", "e.g. images/result.webp");
    input.autocomplete = "off";
    input.spellcheck = false;
    label.append(input);
    const confirm = element("button", t("确认新建文件", "Confirm new file"), "primary");
    const status = element("p");
    status.setAttribute("role", "status");
    const choose = pathButton(input, "image_export", () => guard.current() ? guard.ack : undefined, path => {
      const relative = path && projectFile(workspace, path);
      if (!relative) {
        confirm.disabled = true;
        status.textContent = path ? t("请选择当前项目内的新 WebP 文件。", "Choose a new WebP file inside this project.")
          : t("无法选择目标，请在已有目录中使用新的 .webp 文件名，或手动输入相对路径。",
            "Couldn’t select a destination. Choose a new .webp name in an existing folder or enter a relative path.");
        return;
      }
      input.value = relative;
      validate();
      input.focus();
    });
    body.append(element("p", t("工作区\n", "Workspace\n") + workspace), element("p", t("在当前项目的已有目录中选择新文件或填写相对路径。确认后才新建 WebP 文件，不覆盖同名文件。",
      "Choose a new file in an existing project folder or enter a relative path. Confirmation creates a WebP file. Existing files are never overwritten.")),
      choose, label, status, confirm);
    const blocked = () => [...this.exports].find(record =>
      (record.status === "pending" || record.status === "unknown") &&
      ((record.ref.tree_id === ref.tree_id && record.ref.media_id === ref.media_id)
        || (record.ref.workspace_key === ref.workspace_key && pathKey(record.path) === pathKey(input.value))));
    const validate = () => {
      const lock = blocked();
      choose.disabled = input.readOnly = !!lock && lock.ref.tree_id === ref.tree_id && lock.ref.media_id === ref.media_id;
      confirm.disabled = !!lock || !relativeName(input.value);
      status.textContent = lock ? describe(lock) : confirm.disabled && input.value ? t("请核对相对路径，不能越出工作区、使用设备名或私有目录。",
        "Check the relative path. Stay inside the workspace and avoid device names and private folders.") : "";
    };
    input.oninput = validate;
    validate();
    confirm.onclick = async event => {
      if (!event.isTrusted || event.detail > 1 || confirm.disabled || choose.hasAttribute("aria-busy")
        || !guard.current() || blocked() || !relativeName(input.value)) return;
      const path = input.value;
      const record: ExportRecord = { workspace, ref, path, status: "pending", message: t("正在等待另存回执…", "Waiting for save receipt…") };
      this.exports.add(record);
      choose.disabled = input.readOnly = confirm.disabled = true;
      status.textContent = record.message;
      this.update();
      try {
        const params = { workspace, tree_id: ref.tree_id, media_id: ref.media_id, relative_path: path };
        const id = await media_export({ ...guard, params }, ref);
        record.status = "done";
        record.message = t("已新建文件，长度和 SHA-256 与原图一致。请求 ID ",
          "File created. Length and SHA-256 match the original image. Request ID ") + id;
      } catch (error) {
        const { code, request_id } = error as BridgeError;
        record.status = uncertainWrites.has(code) ? "unknown" : "rejected";
        const reason = record.status === "unknown" ? t("另存结果未知。请先核实原目标文件和摘要，同名文件不能证明成功。请在「另存结果待核实」中解锁。",
          "Save result unknown. Check the original destination and digest first. A matching name alone cannot confirm success. Unlock under “Verify save”.")
          : code === "write_not_submitted" ? t("请求未投递，请核对文件名和当前连接。", "Request not sent. Check the file name and connection.")
          : code === "export_conflict" ? t("目标已存在，请改用新文件名。", "File already exists. Use a new file name.")
          : t("另存被拒绝，请核对原件、目录及权限。", "Save rejected. Check the original file, folder and permissions.");
        record.message = [reason, code, request_id].filter(Boolean).join(" · ");
      }
      this.update();
      this.refreshRecords?.();
      if (!guard.current()) return;
      status.textContent = record.message;
      if (record.status === "rejected") {
        choose.disabled = input.readOnly = false;
        input.focus();
      } else body.focus();
    };
    if (choose.disabled) body.focus();
    else choose.focus();
  }
}
