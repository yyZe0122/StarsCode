import type { WriteGuard } from "./bridge";
import { createModelDirectory } from "./model-candidates";
import { candidateLabel } from "./profile-types";
import { input, label, select } from "./provider-editor";
import { element } from "./turn";
import type {
  CatalogCapabilities, ProfileCandidate, ProfileModality, ProfilePermission, ProfileScope, ProfileV1,
} from "./types";
import "./profile-editor.css";

const layers = { global: "全局", workspace: "工作区", project: "项目" };
const roles = { general: "通用 · general", explore: "只读探索 · explore", web: "网页子任务 · web" };
const permissions = { file_write: "写文件", shell: "Shell", mcp: "MCP", task: "子任务" };
const modalities = { text: "文本", image: "图片", video: "视频" };
const identifier = /^[a-z][a-z0-9_-]{0,63}$/;
const catalogReasons = new Map([
  ["strict_plan_unsupported", "不支持严格只读"], ["permission_unsupported", "不支持所需权限"],
  ["child_unsupported", "不能作为子任务"], ["task_disabled", "未启用子任务"], ["web_disabled", "未启用网页任务"],
  ["depth_limit", "受任务深度限制"], ["node_limit", "受任务节点上限限制"],
  ["empty_rules_required", "要求合并后的规则为空"], ["acp_profile_required", "缺少 ACP 配置"],
  ["native_required", "仅支持 Native"], ["persistent_required", "需要持久 Core"],
  ["git_workspace_required", "需要 Git 工作区"], ["no_nested_worktree", "不允许嵌套检出"],
  ["file_write_required", "需要写文件权限"], ["shell_disabled", "禁用 Shell"], ["mcp_disabled", "禁用 MCP"],
]);

function row(...items: HTMLElement[]) {
  const node = element("div", "", "profile-editor-row");
  node.append(...items);
  return node;
}

function text(value = "", rows = 1, placeholder = "") {
  const field = element("textarea");
  field.rows = rows;
  field.placeholder = placeholder;
  field.spellcheck = false;
  field.autocomplete = "off";
  field.value = value;
  // A textarea exposes LF even for a lone CR. Keep unedited source text intact.
  let shown = field.value;
  return {
    field, read: () => field.value === shown ? value : field.value,
    set(next: string) { field.value = value = next; shown = field.value; },
    clear() { field.value = shown = value = ""; },
  };
}

function checks<T extends string>(title: string, names: Record<T, string>, selected: T[]) {
  const group = element("fieldset", "", "profile-editor-checks");
  group.append(element("legend", title));
  const items = (Object.keys(names) as T[]).map(key => {
    const box = element("input");
    box.type = "checkbox";
    box.checked = selected.includes(key);
    const choice = element("label");
    choice.append(box, names[key]);
    group.append(choice);
    return { key, box };
  });
  return { group, first: items[0].box, read: () => items.filter(item => item.box.checked).map(item => item.key).sort() };
}

function validPart(value: string) {
  return value !== "" && !/^\p{White_Space}|\p{White_Space}$/u.test(value);
}

const commonEfforts = ["low", "medium", "high", "xhigh", "max"];
const codexEfforts = ["none", "minimal", ...commonEfforts, "ultra", "persistent"];
function efforts(driver: string) {
  return driver === "codex" ? codexEfforts : driver === "claude" ? commonEfforts : [];
}

type ModelDraft = {
  driver: string;
  model: string;
  effort: string;
  picked?: ProfileCandidate;
};

function button(name: string) {
  const node = element("button", name, "quiet");
  node.type = "button";
  return node;
}

function savedModels(guard: WriteGuard, purposes: () => (keyof CatalogCapabilities)[],
  choose: (driver: string, model: string) => void) {
  const { ack } = guard;
  const allowed = () => ack.major === 1 && ack.minor === 7 && ack.capabilities.includes("config_catalog");
  const root = element("div", "", "profile-editor-catalog");
  const toggle = button("从已保存目录选择");
  const status = element("p");
  status.setAttribute("role", "status");
  root.append(toggle, status);
  let directory: ReturnType<typeof createModelDirectory> | undefined;
  function close() {
    directory?.close();
    directory = undefined;
    toggle.ariaExpanded = "false";
    toggle.textContent = "从已保存目录选择";
    toggle.hidden = !allowed();
    status.textContent = toggle.hidden ? "本次连接没有目录权限，请手填后端和完整引用。" : "";
  }
  close();
  toggle.onclick = () => {
    if (directory) return close();
    const current = (): boolean => directory === opened && guard.ack === ack && allowed() && guard.current()
      && toggle.isConnected && !toggle.matches(":disabled");
    const opened = createModelDirectory({
      ack, view: "saved", current,
      row({ driver, model, capabilities, source, name }) {
        const pick = button("");
        const checks = purposes().map(key => capabilities[key]);
        const unavailable = driver === "antigravity" && !ack.capabilities.includes("official_local_auth");
        const blocked = unavailable || checks.some(check => check.state === "blocked");
        const state = blocked ? "受限" : checks.some(check => check.state === "conditional") ? "有条件" : "允许";
        const reasons = new Set(checks.flatMap(check => [check.reason, ...(check.conditions ?? [])]));
        reasons.delete("supported");
        const details = [...reasons].map(code => catalogReasons.get(code) ?? code);
        if (unavailable) details.push("缺少 official_local_auth");
        pick.disabled = blocked;
        const tags = [driver, source, state, ...details];
        if (driver !== "native" && name) tags.push(name);
        pick.append(element("bdi", model), element("bdi", tags.join(" · ")));
        pick.onclick = () => { if (current() && !pick.disabled) choose(driver, model); };
        return pick;
      },
    });
    directory = opened;
    toggle.ariaExpanded = "true";
    toggle.textContent = "收起目录";
    root.append(opened.root);
    opened.search.focus();
    void opened.load();
  };
  return { root, close };
}

// The caller binds current() to this editor, workspace and ACK. Only the
// caller submits writes, checking generation again after ticket preparation.
export function createProfileEditor(scope: ProfileScope, saved: ProfileV1 | undefined, guard: WriteGuard) {
  const fields = element("fieldset", "", "profile-editor");
  const fixedId = saved?.profile_id;
  const state = saved?.state ?? "active";
  const id = input(fixedId, "如 code-review");
  id.readOnly = !!saved;
  const name = text(saved?.display_name);
  const kind = select({ star: "恒星 · 根任务", planet: "行星 · 子任务" });
  kind.value = saved?.kind ?? "star";
  const role = select({ ...roles, "": "自定义职责…" });
  const initialRole = saved?.role ?? "general";
  role.value = Object.hasOwn(roles, initialRole) ? initialRole : "";
  const custom = input(role.value ? "" : initialRole, "填写已配置的职责名");
  const customRole = label("自定义职责", custom);
  const roleName = () => role.value || custom.value;
  const prompt = text(saved?.initial_prompt, 4, "可留空");
  const mode = select({ plan: "只读 · plan", agent: "执行 · agent" });
  mode.value = saved?.mode ?? "plan";
  const worktree = select({ inherit: "继承工作目录", isolated: "独立检出" });
  worktree.value = saved?.worktree ?? "inherit";
  const ceiling = checks<ProfilePermission>("权限上限", permissions, saved?.permission_ceiling ?? []);
  const inputs = checks<ProfileModality>("输入", modalities, saved?.input_modalities ?? ["text"]);
  const outputs = checks<ProfileModality>("输出", modalities, saved?.output_modalities ?? ["text"]);
  const binding = select({ default: "使用默认槽", explicit: "指定后端和模型" });
  binding.value = saved && !saved.binding.slot ? "explicit" : "default";
  const extended = guard.ack.capabilities.includes("profile_model_candidates");
  const initial: ProfileCandidate[] = saved && !saved.binding.slot ? [saved.binding, ...(saved.fallbacks ?? [])]
    : [{ driver: "native", model: "" }];
  const drafts: ModelDraft[] = initial.map(b => ({
    driver: b.driver, model: b.model, effort: b.effort ?? "",
  }));
  let active = 0;
  const driver = text();
  const model = text("", 1, "如 router/vendor/model");
  const effort = text("", 1, "留空继承");
  const strength = label("推理强度", effort.field);
  const effortHint = element("p");
  const choices = element("ol", "", "profile-candidates");
  choices.setAttribute("aria-label", "模型顺序，选择一项编辑");
  const add = button("添加备用");
  const up = button("上移");
  const down = button("下移");
  const remove = button("删除此项");
  const title = element("legend");
  const explicit = element("fieldset");
  const fallback = element("p");

  function purposes() {
    const keys: (keyof CatalogCapabilities)[] = [kind.value === "star" ? "root" : "child"];
    if (roleName() === "web") keys.push("web");
    if (roleName() === "explore") keys.push("explore");
    if (mode.value === "plan" || !ceiling.read().some(key => key !== "task")) keys.push("plan");
    if (worktree.value === "isolated") keys.push("worktree");
    return keys;
  }
  const directory = savedModels(guard, purposes, (backend, ref) => {
    drafts[active].picked = { driver: backend, model: ref };
    driver.set(backend);
    model.set(ref);
    model.field.dispatchEvent(new Event("input", { bubbles: true }));
    model.field.focus();
  });
  if (extended) {
    const actions = element("div", "", "line profile-candidate-actions");
    actions.append(add, up, down, remove);
    explicit.append(title, choices, actions,
      element("p", "第一项是首选，其余按顺序备用。每项可单独指定强度，留空沿用模型偏好或后端默认值。"));
  }
  explicit.append(row(label("后端 (driver)", driver.field), label("完整引用 · 实例 ID/模型键", model.field)),
    element("p", "后端可填 native、codex、claude、acp 或 antigravity。Antigravity CLI 仅支持 agent 文本根轮，须允许写文件、Shell 和 MCP，初始提示词和最终规则须为空。"), directory.root);
  if (extended) explicit.append(strength, effortHint);
  const status = !saved ? "新建" : state === "active" ? "已启用" : "已归档";
  fields.append(element("legend", `${layers[scope]}模板 · ${status}`));
  if (scope === "project") fields.append(element("p",
    "项目模板可随 Git 分享，勿填凭据、环境或文件引用、本机路径、启动参数及提供方配置。若下层有同 ID 的活动模板，须沿用其种类、职责、模型绑定和目录策略，模式与权限只能收窄。工作区层优先于全局层。"
      + (extended ? "模型、顺序和强度均须保持一致。" : ""),
    "profile-editor-warning"));
  fields.append(row(label(saved ? "模板 ID · 只读" : "模板 ID", id), label("显示名", name.field)),
    row(label("种类", kind), label("职责", role)), customRole, label("初始提示词", prompt.field),
    row(label("请求模式", mode), label("工作目录", worktree)), ceiling.group,
    element("p", "不勾选即四项全禁。独立检出仅适用于可写的 Native 行星，并禁用 Shell 和 MCP。"),
    label("模型绑定", binding), fallback, explicit, row(inputs.group, outputs.group),
    element("p", "输入和输出各至少选一项。保存不会自动选用模板，实际准入由 Core 核定。"));

  let generation = 0;
  let closed = false;
  let invalidField: HTMLInputElement | HTMLTextAreaElement | undefined;
  function invalid(field: HTMLInputElement | HTMLTextAreaElement, message: string) {
    invalidField?.setCustomValidity("");
    invalidField = field;
    field.setCustomValidity(message);
    field.reportValidity();
    return undefined;
  }

  function update() {
    customRole.hidden = custom.disabled = !!role.value;
    fallback.hidden = binding.value === "explicit";
    explicit.hidden = explicit.disabled = !fallback.hidden;
    fallback.textContent = kind.value === "star" ? "使用主模型。" : "按职责选择子任务模型，未配置时回退到父模型。";
    if (extended) fallback.textContent += "默认槽只继承，保存时不包含指定模型、备用项和强度。";
  }

  function updateEffort() {
    const { driver, effort } = drafts[active];
    // Protocol values alone cannot tell us which levels this model offers.
    const levels = efforts(driver);
    strength.hidden = driver !== "native" && !levels.length && !effort;
    effortHint.textContent = driver === "native" ? "仅 OpenAI 兼容协议可指定。请填写该服务支持的值。"
      : levels.length ? `可填写的档位有 ${levels.join("、")}。具体模型支持哪些档位，请以官方程序返回的目录为准。`
      : "此后端不能单独指定强度。切换后端时请清除原有强度。";
  }

  function show(index: number) {
    directory.close();
    invalidField?.setCustomValidity("");
    invalidField = undefined;
    active = index;
    const draft = drafts[index];
    driver.set(draft.driver);
    model.set(draft.model);
    effort.set(draft.effort);
    if (!extended) return;
    updateEffort();
    title.textContent = index ? "编辑备用 " + index : "编辑首选";
    up.disabled = index === 0;
    down.disabled = index === drafts.length - 1;
    remove.disabled = drafts.length === 1;
    choices.replaceChildren(...drafts.map((value, i) => {
      const entry = button(candidateLabel(value, i));
      if (index === i) entry.setAttribute("aria-current", "true");
      entry.onclick = () => {
        show(i);
        model.field.focus();
      };
      const item = element("li");
      item.append(entry);
      return item;
    }));
    const item = choices.children[index] as HTMLElement;
    choices.scrollTop = item.offsetTop;
  }

  function changedDraft() {
    generation++;
    invalidField?.setCustomValidity("");
    invalidField = undefined;
    directory.close();
    update();
  }
  add.onclick = () => {
    drafts.push({ driver: "native", model: "", effort: "" });
    changedDraft();
    show(drafts.length - 1);
    model.field.focus();
  };
  function move(to: number) {
    const [draft] = drafts.splice(active, 1);
    drafts.splice(to, 0, draft);
    changedDraft();
    show(to);
    if (up.disabled || down.disabled) choices.querySelector<HTMLButtonElement>("[aria-current]")!.focus();
  }
  up.onclick = () => move(active - 1);
  down.onclick = () => move(active + 1);
  remove.onclick = event => {
    if (event.detail > 1) return;
    drafts.splice(active, 1);
    changedDraft();
    show(Math.min(active, drafts.length - 1));
    model.field.focus();
  };
  update();
  show(0);
  fields.oninput = event => {
    changedDraft();
    if (!explicit.contains(event.target as Node)) return;
    const draft = drafts[active];
    const changedDriver = draft.driver !== driver.read();
    draft.driver = driver.read();
    draft.model = model.read();
    draft.effort = effort.read();
    if (extended) {
      if (changedDriver) updateEffort();
      choices.children[active].firstElementChild!.textContent = candidateLabel(draft, active);
    }
  };

  // Reverting a change clears the dirty state, but still invalidates a pending submission.
  const changed = Array.from(fields.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>(
    "input, textarea, select")).filter(field => !explicit.contains(field)).map(field => {
    const value = () => field instanceof HTMLInputElement && field.type === "checkbox" ? field.checked : field.value;
    const original = value();
    return () => value() !== original;
  });
  changed.push(() => drafts.length !== initial.length || drafts.some(({ driver, model, effort }, index) => {
    const before = initial[index];
    return driver !== before.driver || model !== before.model || effort !== (before.effort ?? "");
  }));

  function read(): ProfileV1 | undefined {
    if (closed) return;
    const profile_id = fixedId ?? id.value;
    const role = roleName();
    const format = "须以小写字母开头，只含小写字母、数字、下划线和连字符，最多 64 位。";
    if (!identifier.test(profile_id)) return invalid(id, "模板 ID " + format);
    if (!/\P{White_Space}/u.test(name.read())) return invalid(name.field, "请填写显示名。");
    if (!identifier.test(role)) return invalid(custom, "自定义职责" + format);
    const input_modalities = inputs.read();
    const output_modalities = outputs.read();
    if (!input_modalities.length) return invalid(inputs.first, "请至少选择一种输入。");
    if (!output_modalities.length) return invalid(outputs.first, "请至少选择一种输出。");
    const candidates: ProfileCandidate[] = [];
    if (binding.value === "explicit") {
      const seen = new Set<string>();
      for (const [index, draft] of drafts.entries()) {
        const { driver: backend, model: ref, effort: value } = draft;
        const reject = (field: HTMLTextAreaElement, message: string) => {
          show(index);
          return invalid(field, message);
        };
        const slash = ref.indexOf("/");
        if (!validPart(backend)) return reject(driver.field, "请填写后端，首尾不要留空白。");
        if (backend === "antigravity" && !guard.ack.capabilities.includes("official_local_auth")) {
          return reject(driver.field, "本次连接不支持 Antigravity CLI，请重新连接。");
        }
        if (backend === "antigravity" && (kind.value !== "star" || role === "explore" || mode.value !== "agent")) {
          return reject(driver.field, "Antigravity CLI 只支持 agent 模式的普通恒星对话。");
        }
        if (slash < 1 || !validPart(ref.slice(0, slash)) || !validPart(ref.slice(slash + 1))) {
          return reject(model.field, "请填写实例 ID/模型键，两段首尾不要留空白。模型键可含斜线。");
        }
        if (value && (backend === "native" ? !validPart(value) : !efforts(backend).includes(value))) {
          return reject(effort.field, "请清除不支持的强度或填写有效值，首尾不要留空白。");
        }
        const key = JSON.stringify([backend, ref, value]);
        if (seen.has(key)) return reject(model.field, "后端、模型和强度不能与前面的项完全相同。");
        seen.add(key);
        candidates.push({ driver: backend, model: ref, ...(value && { effort: value }) });
      }
    }
    const profile: ProfileV1 = {
      schema_version: 1, profile_id, display_name: name.read(), state, kind: kind.value as ProfileV1["kind"],
      role, initial_prompt: prompt.read(), binding: candidates[0] ?? { slot: "default" },
      ...(candidates.length > 1 && { fallbacks: candidates.slice(1) }), mode: mode.value as ProfileV1["mode"],
      permission_ceiling: ceiling.read(), worktree: worktree.value as ProfileV1["worktree"], input_modalities, output_modalities,
    };
    // Core escapes these five characters as six ASCII bytes in canonical JSON.
    const raw = JSON.stringify(profile);
    const normalized = JSON.stringify({ ...profile, initial_prompt: profile.initial_prompt.replace(/\r+\n/g, "\n") });
    const encoder = new TextEncoder();
    const limit = 128 * 1024;
    if (encoder.encode(raw).length > limit || encoder.encode(normalized.replace(/[<>&\u2028\u2029]/g, "\\u0000")).length > limit) {
      return invalid(prompt.field, "恒星与行星模板总大小不能超过 128 KiB，请缩短内容。");
    }
    return profile;
  }

  function close() {
    closed = true;
    generation++;
    fields.oninput = null;
    directory.close();
    changed.length = 0;
    drafts.length = 0;
    for (const control of [name, prompt, driver, model, effort]) control.clear();
    fields.replaceChildren();
  }

  return {
    fields, focus: () => (id.readOnly ? name.field : id).focus(), read, closeDirectory: directory.close,
    fromDirectory(value: ProfileCandidate, index: number) {
      const { picked } = drafts[index];
      return picked?.model === value.model && picked?.driver === value.driver;
    },
    dirty: () => changed.some(isChanged => isChanged()), generation: () => generation, close,
  };
}
