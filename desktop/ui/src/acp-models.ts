import { t } from "./i18n";
import { acp_inspect, canConfigureACP, config_get } from "./bridge";
import { commandPreview, commandUnavailable } from "./acp-command";
import { agentCapabilities, currentLevels, option } from "./agent-capabilities";
import { invalid, officialModelError } from "./first-setup";
import { modelLabel, officialRows } from "./official-list";
import { editorForm, input, label } from "./provider-editor";
import { inspectionProblem } from "./provider-inspection";
import { element } from "./turn";
import type { ACPInspectReport, ConfigOperation, ConfigView, Negotiated, OfficialProviderFields, ProviderView } from "./types";

export function commandModels(provider: ProviderView, view: ConfigView, connection: () => Negotiated | undefined,
  workspace: () => string, requested = "") {
  const form = editorForm(t("本机 ACP 程序", "Local ACP program"), provider.id);
  const info = agentCapabilities(provider, connection);
  const check = element("button", t("检查程序", "Check program"), "primary");
  check.type = "button";
  const cancel = element("button", t("取消检查", "Cancel check"), "quiet");
  cancel.type = "button";
  cancel.hidden = true;
  const project = element("bdi");
  const actions = element("div", "", "line acp-actions");
  actions.append(check, cancel, project);
  const status = element("p", "", "setup-hint");
  status.setAttribute("role", "status");
  const warning = element("p", t("检查会在当前项目启动已保存的程序，可能读取本机登录与项目配置、联网或创建空会话。StarsCode 不发任务、不登录。",
    "Checks start the saved program in this project. It may read local sign-in and project settings, go online or create an empty session. StarsCode sends no task and does not sign in."), "setup-hint");
  const preview = element("details");
  preview.append(element("summary", t("核对将启动的程序和参数", "Review saved program and arguments")),
    element("pre", commandPreview(provider.executable!, provider.acp_args ?? []), "acp-preview"));
  const mode = element("select");
  const modeHint = element("p", t("模式由程序定义，可能改变权限。仅保存原生 ID，留空沿用程序默认。",
    "Modes are defined by the program and may change permissions. Only the native ID is saved. Leave blank for the program default."), "setup-hint");
  const observations = element("details", "", "acp-observations");
  const custom = input("", t("可含斜线，如 vendor/model", "Slashes allowed, e.g. vendor/model"));
  const list = element("div", "", "official-models");
  const levels = element("input");
  levels.type = "checkbox";
  const levelText = element("span");
  const publish = element("label", "", "acp-trust");
  publish.append(levels, levelText);
  const effortHint = element("p", "", "setup-hint");
  form.fields.append(info.root, actions, warning, preview, status, observations,
    label(t("程序模式", "Program mode"), mode), modeHint,
    element("h3", t("模型与推理强度", "Models and reasoning effort")),
    element("p", t("勾选要保留的模型，最多 128 项。@default 使用程序默认模型。移出目录会清除对应强度，不改变绑定。",
      "Select up to 128 models to keep. @default uses the program default. Removing a model clears its effort and keeps bindings unchanged."), "setup-hint"),
    list, publish, effortHint, label(t("手填模型 ID（不含实例前缀）", "Enter model ID without the instance prefix"), custom));
  const saved = provider.model_ids ?? [];
  const prefix = provider.id + "/";
  const bound = [view.main, ...Object.values(view.models ?? {})].filter(ref => ref.startsWith(prefix)).map(ref => ref.slice(prefix.length));
  const checked = new Set(saved);
  const supported = new Map(Object.entries(provider.supported_efforts ?? {}));
  const original = new Map(Object.entries(provider.model_efforts ?? {}));
  const efforts = new Map(original);
  let selectedMode = provider.acp_mode ?? "";
  let publishFor: ReturnType<typeof currentLevels>;
  let pending: AbortController | undefined;
  let report: ACPInspectReport | undefined;
  let observedProject = "";
  let observedConnection: Negotiated | undefined;
  let renderedConnection: Negotiated | undefined;
  if (requested && !checked.has(requested)) {
    checked.add(requested);
    form.changed();
  }

  function evidence() {
    if (connection()?.capabilities.includes("turn_effort")) return currentLevels(report);
  }

  function render() {
    renderedConnection = connection();
    info.inspected(report);
    const model = option(report, "model");
    const modes = option(report, "mode");
    const effort = evidence();
    mode.replaceChildren(new Option(t("程序默认", "Program default"), ""));
    for (const item of modes?.values ?? []) {
      mode.add(new Option(item.name === item.value ? item.value : item.name + " · " + item.value, item.value));
    }
    for (const value of new Set([provider.acp_mode, selectedMode])) {
      if (value && !modes?.values.some(v => v.value === value)) {
        mode.add(new Option(value + t(" · 未核实", " · Unverified"), value));
      }
    }
    mode.setCustomValidity("");
    mode.value = selectedMode;
    mode.disabled = mode.length === 1;
    observations.hidden = !report?.options.length;
    observations.replaceChildren(element("summary", t("程序报告的当前选项", "Current options reported by the program")));
    for (const o of report?.options ?? []) {
      observations.append(element("p", o.name + " · " + o.id + " = " + o.current_value));
    }
    const available = new Map(model?.values.map(item => [item.value, item.name]));
    const ids = new Set([...saved, ...bound, ...checked, "@default", ...available.keys()]);
    const entries = new Map<string, HTMLInputElement>();
    const canEditEffort = connection()?.capabilities.includes("turn_effort");
    publish.hidden = !effort && !publishFor;
    levels.checked = !!publishFor;
    levelText.textContent = t("保存本次报告的档位 · ", "Save reported levels for ") + (publishFor?.model || effort?.model || "");
    effortHint.textContent = effort ? t("本次档位只对应程序当前模型。选择强度会一并保存档位。切换模式可能改变可用项，运行时将再次核对。",
      "Reported levels apply only to the current model. Choosing an effort also saves its levels. Mode changes may affect options. They are rechecked at run time.")
      : !canEditEffort ? t("此连接无法保存推理强度。", "This connection cannot save reasoning effort.")
      : t("检查后仅为明确报告当前模型和档位的项目提供新强度选项。", "New levels require a check reporting both the current model and its levels.");
    const select = (id: string) => {
      checked.add(id);
      entries.get(id)!.checked = true;
    };
    levels.oninput = () => {
      publishFor = levels.checked ? effort : undefined;
      if (publishFor) select(publishFor.model);
    };
    list.replaceChildren(...officialRows({
      driver: "acp", efforts,
      models: Array.from(ids, id => ({
        id, name: id === "@default" ? t("程序默认", "Program default") : available.get(id) ?? "",
        efforts: canEditEffort ? effort?.model === id ? effort.choices : supported.get(id) ?? [] : [],
      })),
      row(item) {
        const id = item.id;
        const toggle = element("input");
        toggle.type = "checkbox";
        toggle.checked = checked.has(id);
        toggle.oninput = () => {
          if (toggle.checked) checked.add(id);
          else {
            checked.delete(id);
            if (publishFor?.model === id) {
              levels.checked = false;
              publishFor = undefined;
            }
          }
        };
        entries.set(id, toggle);
        return modelLabel(item, toggle, [saved.includes(id) && t("已添加", "Saved"),
          view.main === prefix + id && t("主模型", "Main"),
          id !== "@default" && available.has(id) && (model?.current_value === id ? t("程序当前", "Current") : t("程序报告", "Reported"))]
          .filter(Boolean).join(" · "));
      },
      change(id, value) {
        if (value) {
          select(id);
          efforts.set(id, value);
          if (effort?.model === id) {
            publishFor = effort;
            levels.checked = true;
          }
        } else efforts.delete(id);
      },
    }));
  }
  mode.oninput = () => { selectedMode = mode.value; };

  function stop() {
    if (!observedConnection) return;
    pending?.abort();
    pending = undefined;
    report = undefined;
    observedConnection = undefined;
    observedProject = "";
    cancel.hidden = true;
    status.textContent = "";
    status.classList.remove("warning");
    render();
  }

  function update() {
    const ack = connection();
    const path = workspace();
    if (observedConnection && (observedConnection !== ack || observedProject !== path || document.hidden)) stop();
    if (renderedConnection !== ack) render();
    const capable = canConfigureACP(ack) && ack?.capabilities.includes("acp_inspect");
    check.disabled = !capable || !path || !!pending;
    cancel.hidden = !pending;
    project.textContent = !canConfigureACP(ack) ? commandUnavailable
      : !capable ? t("此 Core 不支持 ACP 检查", "ACP checks unavailable")
      : path || t("请先打开项目", "Open a project first");
  }

  check.onkeydown = event => {
    if ((event.isComposing || event.repeat) && (event.key === "Enter" || event.key === " ")) event.preventDefault();
  };
  check.onclick = async event => {
    const ack = connection();
    const path = workspace();
    if (!event.isTrusted || event.detail > 1 || !ack || pending || !path || document.hidden || check.disabled) return;
    if (path !== project.textContent) return update();
    stop();
    const controller = new AbortController();
    pending = controller;
    observedConnection = ack;
    observedProject = path;
    cancel.hidden = false;
    if (document.activeElement === check) cancel.focus();
    update();
    const current = () => pending === controller && connection() === ack && workspace() === path
      && form.fields.isConnected && !document.hidden && !controller.signal.aborted;
    status.textContent = t("正在检查已保存的程序…", "Checking the saved program…");
    const params = { workspace: path, provider_id: provider.id, expected_revision: view.saved_revision };
    try {
      const result = await acp_inspect({ ack, params, signal: controller.signal, current });
      if (!current()) return;
      const latest = await config_get({ params: { provider_id: provider.id } });
      if (!current()) return;
      if (latest.state !== "editable" || latest.saved_revision !== view.saved_revision
        || latest.provider?.id !== provider.id || latest.provider.acp_profile !== "local-command") throw { code: "config_conflict" };
      report = result;
      status.classList.toggle("warning", result.state !== "ok");
      status.textContent = result.state === "ok" ? "ACP 1 · " + (result.resume_method ?? t("未声明恢复能力", "Resume not advertised"))
        : t("检查失败。请核对程序、参数和登录状态。", "Check failed. Review program, arguments and sign-in.");
      render();
    } catch (error) {
      if (!current()) return;
      status.classList.add("warning");
      const code = (error as { code?: string })?.code;
      status.textContent = code === "unsupported" ? t("仅可检查已保存的通用 ACP 连接。", "Only saved local ACP commands can be checked.")
        : code === "response_invalid" ? t("程序报告无效或含敏感信息。", "The report is invalid or contains sensitive information.")
        : code === "response_too_large" ? t("程序报告超过大小限制。", "The report exceeds the size limit.")
        : inspectionProblem(error);
    } finally {
      if (pending === controller) {
        const refocus = document.activeElement === cancel;
        pending = undefined;
        update();
        if (refocus) check.focus();
      }
    }
  };
  cancel.onclick = () => {
    stop();
    update();
    status.textContent = t("已取消检查。", "Check canceled.");
    check.focus();
  };

  function operations(): ConfigOperation[] | undefined {
    update();
    if (!canConfigureACP(connection())) return form.inform(commandUnavailable);
    const next = [...checked];
    if (custom.value) {
      const error = officialModelError("acp", custom.value);
      if (error) return invalid(custom, error);
      if (checked.has(custom.value)) return invalid(custom, t("该模型已勾选。", "Model already selected."));
      next.push(custom.value);
    }
    if (next.length > 128 || next.some(id => officialModelError("acp", id))) {
      return form.inform(t("请选择最多 128 个有效模型 ID。", "Choose up to 128 valid model IDs."));
    }
    const patch: OfficialProviderFields = {};
    if (next.length !== saved.length || next.some((id, i) => id !== saved[i])) patch.model_ids = next;
    if (selectedMode !== (provider.acp_mode ?? "")) {
      if (selectedMode && !option(report, "mode")?.values.some(v => v.value === selectedMode)) {
        return invalid(mode, t("请重新检查，确认此程序模式仍可用。", "Check again to verify this mode."));
      }
      patch.acp_mode = selectedMode;
    }
    const available = new Map([...supported].filter(([id]) => next.includes(id)));
    if (publishFor) {
      const result = evidence();
      if (!result || publishFor.model !== result.model || !checked.has(result.model)
        || publishFor.choices.length !== result.choices.length || publishFor.choices.some((value, i) => result.choices[i] !== value)) {
        return form.inform(t("请重新检查当前模型和档位，或取消保存档位。", "Recheck the current model and levels or deselect saving levels."));
      }
      available.set(result.model, result.choices);
      patch.supported_efforts = Object.fromEntries(available);
    }
    const prefs = new Map([...efforts].filter(([id]) => next.includes(id)));
    if ([...prefs].some(([id, value]) => !available.get(id)?.includes(value))) {
      return form.inform(t("所选强度不在对应模型的档位中，请重选或沿用程序默认。", "Reselect an effort listed for that model or use the program default."));
    }
    if (prefs.size !== original.size || [...prefs].some(([id, value]) => original.get(id) !== value)) {
      if (!connection()?.capabilities.includes("turn_effort")) return form.inform(t("请重新连接后保存强度。", "Reconnect to save effort."));
      patch.model_efforts = Object.fromEntries(prefs);
    }
    if (!Object.keys(patch).length) return form.inform();
    patch.acp_profile = "local-command";
    patch.driver = "acp";
    return [{ op: "put_provider", provider_id: provider.id, fields: patch }];
  }
  render();
  return { ...form, operations, permissionBlocked: () => !canConfigureACP(connection()),
    modelIds: () => [...checked, ...(custom.value ? [custom.value] : [])],
    live: { stop, update, result: () => undefined } };
}
