import { t, locale } from "./i18n";
import type { WriteGuard } from "./bridge";
import { createModelDirectory } from "./model-candidates";
import { candidateLabel } from "./profile-types";
import { input, label, select } from "./provider-editor";
import { element } from "./turn";
import type {
  CatalogCapabilities, ProfileCandidate, ProfileModality, ProfilePermission, ProfileScope, ProfileV1,
} from "./types";
import "./profile-editor.css";

const layers = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };
const roles = { general: t("通用 · general", "General · general"), explore: t("只读探索 · explore", "Read-only exploration · explore"), web: t("网页子任务 · web", "Web subtask · web") };
const permissions = { file_write: t("写文件", "Write files"), shell: "Shell", mcp: "MCP", task: t("子任务", "Subtasks") };
const modalities = { text: t("文本", "Text"), image: t("图片", "Image"), video: t("视频", "Video") };
const identifier = /^[a-z][a-z0-9_-]{0,63}$/;
const catalogReasons = new Map([
  ["strict_plan_unsupported", t("不支持严格只读", "Strict read-only mode is unavailable")], ["permission_unsupported", t("不支持所需权限", "Required permissions are unsupported")],
  ["child_unsupported", t("不能作为子任务", "Cannot run as a subtask")], ["task_disabled", t("未启用子任务", "Subtasks are disabled")], ["web_disabled", t("未启用网页任务", "Web tasks are disabled")],
  ["depth_limit", t("受任务深度限制", "Task depth limit reached")], ["node_limit", t("受任务节点上限限制", "Task node limit reached")],
  ["empty_rules_required", t("要求合并后的规则为空", "Combined rules must be empty")], ["acp_profile_required", t("缺少 ACP 配置", "Missing ACP configuration")],
  ["native_required", t("仅支持 Native", "Native only")], ["persistent_required", t("需要持久 Core", "Requires a persistent Core")],
  ["git_workspace_required", t("需要 Git 工作区", "Requires a Git workspace")], ["no_nested_worktree", t("不允许嵌套检出", "Nested worktrees are not allowed")],
  ["file_write_required", t("需要写文件权限", "Requires file write access")], ["shell_disabled", t("禁用 Shell", "Shell disabled")], ["mcp_disabled", t("禁用 MCP", "MCP disabled")],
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
  const toggle = button(t("从已保存目录选择", "Choose a saved model"));
  const status = element("p");
  status.setAttribute("role", "status");
  root.append(toggle, status);
  let directory: ReturnType<typeof createModelDirectory> | undefined;
  function close() {
    directory?.close();
    directory = undefined;
    toggle.ariaExpanded = "false";
    toggle.textContent = t("从已保存目录选择", "Choose a saved model");
    toggle.hidden = !allowed();
    status.textContent = toggle.hidden ? t("本次连接没有目录权限，请手填后端和完整引用。",
      "This connection cannot read the catalog. Enter the driver and full model reference manually.") : "";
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
        const state = blocked ? t("受限", "Restricted") : checks.some(check => check.state === "conditional") ? t("有条件", "Conditional") : t("允许", "Allowed");
        const reasons = new Set(checks.flatMap(check => [check.reason, ...(check.conditions ?? [])]));
        reasons.delete("supported");
        const details = [...reasons].map(code => catalogReasons.get(code) ?? code);
        if (unavailable) details.push(t("缺少 official_local_auth", "Missing official_local_auth"));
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
    toggle.textContent = t("收起目录", "Hide catalog");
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
  const id = input(fixedId, t("如 code-review", "e.g. code-review"));
  id.readOnly = !!saved;
  const name = text(saved?.display_name);
  const kind = select({ star: t("恒星 · 根任务", "Star · root task"), planet: t("行星 · 子任务", "Planet · subtask") });
  kind.value = saved?.kind ?? "star";
  const role = select({ ...roles, "": t("自定义职责…", "Custom role…") });
  const initialRole = saved?.role ?? "general";
  role.value = Object.hasOwn(roles, initialRole) ? initialRole : "";
  const custom = input(role.value ? "" : initialRole, t("填写已配置的职责名", "Enter a configured role name"));
  const customRole = label(t("自定义职责", "Custom role"), custom);
  const roleName = () => role.value || custom.value;
  const prompt = text(saved?.initial_prompt, 4, t("可留空", "Optional"));
  const mode = select({ plan: t("只读 · plan", "Read-only · plan"), agent: t("执行 · agent", "Execute · agent") });
  mode.value = saved?.mode ?? "plan";
  const worktree = select({ inherit: t("继承工作目录", "Inherit working directory"), isolated: t("独立检出", "Isolated worktree") });
  worktree.value = saved?.worktree ?? "inherit";
  const ceiling = checks<ProfilePermission>(t("权限上限", "Permission limits"), permissions, saved?.permission_ceiling ?? []);
  const inputs = checks<ProfileModality>(t("输入", "Input"), modalities, saved?.input_modalities ?? ["text"]);
  const outputs = checks<ProfileModality>(t("输出", "Output"), modalities, saved?.output_modalities ?? ["text"]);
  const binding = select({ default: t("使用默认槽", "Use default slot"), explicit: t("指定后端和模型", "Specify driver and model") });
  binding.value = saved && !saved.binding.slot ? "explicit" : "default";
  const extended = guard.ack.capabilities.includes("profile_model_candidates");
  const initial: ProfileCandidate[] = saved && !saved.binding.slot ? [saved.binding, ...(saved.fallbacks ?? [])]
    : [{ driver: "native", model: "" }];
  const drafts: ModelDraft[] = initial.map(b => ({
    driver: b.driver, model: b.model, effort: b.effort ?? "",
  }));
  let active = 0;
  const driver = text();
  const model = text("", 1, t("如 router/vendor/model", "e.g. router/vendor/model"));
  const effort = text("", 1, t("留空继承", "Leave blank to inherit"));
  const strength = label(t("推理强度", "Reasoning effort"), effort.field);
  const effortHint = element("p");
  const choices = element("ol", "", "profile-candidates");
  choices.setAttribute("aria-label", t("模型顺序，选择一项编辑", "Model order. Select a model to edit it."));
  const add = button(t("添加备用", "Add fallback"));
  const up = button(t("上移", "Move up"));
  const down = button(t("下移", "Move down"));
  const remove = button(t("删除此项", "Remove"));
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
      element("p", t("第一项是首选，其余按顺序备用。每项可单独指定强度，留空沿用模型偏好或后端默认值。",
        "The first model is preferred. Fallbacks are tried in order. Set the effort for each model or leave it blank to use the model preference or driver default.")));
  }
  explicit.append(row(label(t("后端 (driver)", "Driver"), driver.field), label(t("完整引用 · 实例 ID/模型键", "Full reference · instance ID/model key"), model.field)),
    element("p", t("后端可填 native、codex、claude、acp 或 antigravity。Antigravity CLI 仅支持 agent 文本根轮，须允许写文件、Shell 和 MCP，初始提示词和最终规则须为空。",
      "Enter native, codex, claude, acp or antigravity. Antigravity CLI supports only text-based root turns in agent mode. Allow file writes, Shell and MCP. Leave the initial prompt and final rules empty.")), directory.root);
  if (extended) explicit.append(strength, effortHint);
  const status = !saved ? t("新建", "Create") : state === "active" ? t("已启用", "Active") : t("已归档", "Archived");
  fields.append(element("legend", (locale === "zh-CN" ? `${layers[scope]}模板 · ${status}` : `${layers[scope]} template · ${status}`)));
  if (scope === "project") fields.append(element("p",
    t("项目模板可随 Git 分享，勿填凭据、环境或文件引用、本机路径、启动参数及提供方配置。若下层有同 ID 的活动模板，须沿用其种类、职责、模型绑定和目录策略，模式与权限只能收窄。工作区层优先于全局层。",
      "Project templates can be shared via Git. Omit credentials, environment or file references, local paths, launch arguments and provider settings. If an active template with the same ID exists in a lower scope, keep its kind, role, model binding and worktree policy. You can only restrict its mode and permissions. Workspace takes precedence over Global.")
      + (extended ? t("模型、顺序和强度均须保持一致。", " Keep the models, their order and their effort levels unchanged.") : ""),
    "profile-editor-warning"));
  fields.append(row(label(saved ? t("模板 ID · 只读", "Template ID · read-only") : t("模板 ID", "Template ID"), id), label(t("显示名", "Display name"), name.field)),
    row(label(t("种类", "Kind"), kind), label(t("职责", "Role"), role)), customRole, label(t("初始提示词", "Initial prompt"), prompt.field),
    row(label(t("请求模式", "Requested mode"), mode), label(t("工作目录", "Working directory"), worktree)), ceiling.group,
    element("p", t("不勾选即四项全禁。独立检出仅适用于可写的 Native 行星，并禁用 Shell 和 MCP。",
      "Leave all four unchecked to deny all four permissions. Only writable Native planets can use isolated worktrees, which disable Shell and MCP.")),
    label(t("模型绑定", "Model binding"), binding), fallback, explicit, row(inputs.group, outputs.group),
    element("p", t("输入和输出各至少选一项。保存不会自动选用模板，实际准入由 Core 核定。",
      "Select at least one input and one output. Saving does not select this template. Core checks eligibility at runtime.")));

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
    fallback.textContent = kind.value === "star" ? t("使用主模型。", "Uses the primary model.") : t("按职责选择子任务模型，未配置时回退到父模型。",
      "Uses the subtask model for this role, falling back to the parent model if none is configured.");
    if (extended) fallback.textContent += t("默认槽只继承，保存时不包含指定模型、备用项和强度。",
      " The default slot inherits the model. No explicit model, fallbacks or effort settings will be saved.");
  }

  function updateEffort() {
    const { driver, effort } = drafts[active];
    // Protocol values alone cannot tell us which levels this model offers.
    const levels = efforts(driver);
    strength.hidden = driver !== "native" && !levels.length && !effort;
    effortHint.textContent = driver === "native" ? t("仅 OpenAI 兼容协议可指定。请填写该服务支持的值。",
      "Only OpenAI-compatible protocols support this setting. Enter a value the service supports.")
      : levels.length ? (locale === "zh-CN"
        ? `可填写的档位有 ${levels.join("、")}。具体模型支持哪些档位，请以官方程序返回的目录为准。`
        : `Available levels include ${levels.join(", ")}. Check the official CLI catalog for the levels each model supports.`)
      : t("此后端不能单独指定强度。切换后端时请清除原有强度。",
        "This driver has no separate effort setting. Clear the previous effort when switching drivers.");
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
    title.textContent = index ? t("编辑备用 ", "Edit fallback ") + index : t("编辑首选", "Edit preferred model");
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
    const format = t("须以小写字母开头，只含小写字母、数字、下划线和连字符，最多 64 位。",
      "must start with a lowercase letter and contain only lowercase letters, digits, underscores and hyphens (up to 64 characters).");
    if (!identifier.test(profile_id)) return invalid(id, t("模板 ID ", "Template ID ") + format);
    if (!/\P{White_Space}/u.test(name.read())) return invalid(name.field, t("请填写显示名。", "Enter a display name."));
    if (!identifier.test(role)) return invalid(custom, t("自定义职责", "Custom role ") + format);
    const input_modalities = inputs.read();
    const output_modalities = outputs.read();
    if (!input_modalities.length) return invalid(inputs.first, t("请至少选择一种输入。", "Select at least one input."));
    if (!output_modalities.length) return invalid(outputs.first, t("请至少选择一种输出。", "Select at least one output."));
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
        if (!validPart(backend)) return reject(driver.field, t("请填写后端，首尾不要留空白。", "Enter a driver without leading or trailing spaces."));
        if (backend === "antigravity" && !guard.ack.capabilities.includes("official_local_auth")) {
          return reject(driver.field, t("本次连接不支持 Antigravity CLI，请重新连接。",
            "This connection does not support Antigravity CLI. Reconnect and try again."));
        }
        if (backend === "antigravity" && (kind.value !== "star" || role === "explore" || mode.value !== "agent")) {
          return reject(driver.field, t("Antigravity CLI 只支持 agent 模式的普通恒星对话。",
            "Antigravity CLI supports only regular star conversations in agent mode."));
        }
        if (slash < 1 || !validPart(ref.slice(0, slash)) || !validPart(ref.slice(slash + 1))) {
          return reject(model.field, t("请填写实例 ID/模型键，两段首尾不要留空白。模型键可含斜线。",
            "Enter instance ID/model key with no spaces around either part. The model key may contain slashes."));
        }
        if (value && (backend === "native" ? !validPart(value) : !efforts(backend).includes(value))) {
          return reject(effort.field, t("请清除不支持的强度或填写有效值，首尾不要留空白。",
            "Clear the unsupported effort or enter a valid value without leading or trailing spaces."));
        }
        const key = JSON.stringify([backend, ref, value]);
        if (seen.has(key)) return reject(model.field, t("后端、模型和强度不能与前面的项完全相同。", "A model with the same driver and effort is already in the list."));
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
      return invalid(prompt.field, t("恒星与行星模板总大小不能超过 128 KiB，请缩短内容。", "Shorten the template to fit within 128 KiB."));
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
