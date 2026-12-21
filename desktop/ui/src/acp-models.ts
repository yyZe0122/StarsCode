import { supportsMethod } from "./protocol-helpers";
import { t } from "./i18n";
import { draftSection } from "./settings-draft";
import { providerMetadata } from "./provider-metadata";
import { inspectionFailure, failureSlot } from "./failure";
import { inspectionSlot } from "./discovery-cache";
import { acp_inspect, canConfigureACP, config_get, observeACPImages } from "./bridge";
import { commandFields, commandPreview, commandUnavailable } from "./acp-command";
import { agentCapabilities, currentLevels, option } from "./agent-capabilities";
import { invalid, officialModelError } from "./first-setup";
import { checking, failed, offline, unchecked, unsupported, type ProviderConsole } from "./provider-console";
import { modelBindings, slotNames } from "./settings-choices";
import { catalogRow, catalogTable, modelCatalog, officialRows } from "./official-list";
import { editorForm, input, label } from "./provider-editor";
import { inspectionProblem, inspectionSummary } from "./provider-inspection";
import { element } from "./turn";
import type { ACPCapabilities, ACPInspectReport, ConfigOperation, ConfigView, Negotiated, OfficialProviderFields, ProviderView } from "./types";

const capabilityNames: Record<keyof ACPCapabilities, string> = {
  load: t("加载会话", "Load"), resume: t("恢复会话", "Resume"), list: t("列出会话", "List sessions"),
  close: t("关闭会话", "Close"), delete: t("删除会话", "Delete"), options: t("查询选项", "Session options"),
  title: t("修改标题", "Set title"), system_prompt: t("系统提示词", "System prompt"),
  override: t("覆盖系统提示词", "Override system prompt"), additional_directories: t("附加目录", "Additional directories"),
  image: t("图片输入", "Image input"), audio: t("音频输入", "Audio input"),
  embedded_context: t("嵌入上下文", "Embedded context"), http: "MCP HTTP", sse: "MCP SSE", logout: t("退出登录", "Logout"),
};

function showReport(details: HTMLDetailsElement, report?: ACPInspectReport) {
  details.hidden = !report?.capabilities;
  details.replaceChildren();
  if (!report?.capabilities) return;
  const caps = report.capabilities;
  const names = Object.keys(capabilityNames) as (keyof ACPCapabilities)[];
  const group = (value: boolean) => names.filter(k => caps[k] === value).map(k => capabilityNames[k]).join(" · ") || "—";
  details.append(element("summary", t("ACP 1 · 能力、认证方式与当前选项", "ACP 1 · Capabilities, sign-in methods and current options")),
    element("p", t("程序声明仅代表本次握手，实际可用功能还取决于宿主权限和会话协商。",
      "These declarations describe this handshake. Host permissions and the live session determine availability."), "setup-hint"),
    element("strong", t("已声明", "Advertised")), element("p", group(true)),
    element("strong", t("未声明", "Not advertised")), element("p", group(false)),
    element("strong", t("认证方式", "Sign-in methods")));
  if (!report.auth_methods?.length) details.append(element("p", t("未声明认证方式", "No sign-in methods advertised")));
  for (const method of report.auth_methods ?? []) {
    const line = element("p", [method.name, method.id, method.type].join(" · "));
    if (method.type === "terminal") line.append(t(" · 请在终端登录，此方式不会传给 authenticate。",
      " · Sign in from a terminal. This method is never sent to authenticate."));
    details.append(line);
  }
  if (!report.options.length) return;
  details.append(element("strong", t("当前选项", "Current options")));
  for (const o of report.options) {
    const label = o.type === "boolean" ? t("布尔值", "Boolean") : o.type === "legacy" ? t("传统接口", "Legacy") : t("选择", "Select");
    const display = (v: typeof o.values[number]) => v.name === v.value ? v.value : v.name + " · " + v.value;
    const current = display(o.values.find(v => v.value === o.current_value)!);
    const choices = element("details");
    choices.append(element("summary", [o.name, o.id, label, o.category !== o.id && o.category].filter(Boolean).join(" · ") + " = " + current),
      element("p", o.values.map(display).join(" / ")));
    details.append(choices);
  }
}

export function commandModels(provider: ProviderView, view: ConfigView, connection: () => Negotiated | undefined,
  workspace: () => string, requested = "", ui?: ProviderConsole) {
  const form = editorForm(t("本机 ACP 程序", "Local ACP program"), provider.id, commit);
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
  const problem = failureSlot("diagnostics");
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
  custom.className = "catalog-entry";
  const list = catalogTable(ui?.filters);
  const levels = element("input");
  levels.type = "checkbox";
  const levelText = element("span");
  const publish = element("label", "", "acp-trust");
  publish.append(levels, levelText);
  const effortHint = element("p", "", "setup-hint");
  const metadata = providerMetadata(provider);
  const command = ui && commandFields(connection, provider);
  if (ui && command) {
    ui.connection.append(metadata.root, command.root, element("p",
      t("更换程序或参数会清除旧强度，保留模型和模式。请重新检查后开始新对话。",
        "Changing the program or arguments clears effort settings and keeps models and mode. Recheck before starting a new chat."), "setup-hint"));
    ui.advanced.append(info.root, label(t("程序模式", "Program mode"), mode), modeHint, observations);
    ui.actions.append(check, cancel);
    check.title = warning.textContent!;
    ui.notice.append(actions, warning, preview, status);
    command.root.addEventListener("input", () => stop());
  } else {
    form.fields.append(metadata.root, element("h3", t("运行环境与认证", "Runtime and authentication")),
      info.root, actions, warning, preview, status, problem.host, observations,
      label(t("程序模式", "Program mode"), mode), modeHint,
      element("h3", t("模型与推理强度", "Models and reasoning effort")));
  }
  (ui?.catalog ?? form.fields).append(
    element("p", t("选择要保留在目录中的模型，最多 128 项。@default 使用程序默认模型。移出目录会清除对应强度，不改变绑定。",
      "Select up to 128 models to keep in the catalog. @default uses the program default. Removing a model clears its effort and keeps bindings unchanged."), "setup-hint"),
    label(t("手填模型 ID（不含实例前缀）", "Enter model ID without the instance prefix"), custom), list.root, publish, effortHint);
  const models = modelCatalog(provider, custom, render);
  const { saved, checked, original, efforts, supported } = models;
  const prefix = provider.id + "/";
  const bound = modelBindings(view, provider.id);
  let selectedMode = provider.acp_mode ?? "";
  let previousMode = selectedMode;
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
    if (connection()?.capabilities.includes("core")) return currentLevels(report);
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
    showReport(observations, report);
    const available = new Map(model?.values.map(item => [item.value, item.name]));
    const ids = new Set([...saved, ...bound.keys(), ...checked, "@default", ...available.keys()]);
    const entries = new Map<string, HTMLInputElement>();
    const canEditEffort = connection()?.capabilities.includes("core");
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
    list.replace(officialRows({
      driver: "acp", efforts,
      models: Array.from(ids, id => ({
        id, name: id === "@default" ? t("程序默认", "Program default") : available.get(id) ?? "",
        efforts: canEditEffort ? effort?.model === id ? effort.choices : supported.get(id) ?? [] : [],
      })),
      row(item) {
        const id = item.id;
        const toggle = element("input");
        toggle.type = "checkbox";
        toggle.value = id;
        toggle.checked = checked.has(id);
        toggle.defaultChecked = saved.includes(id);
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
        const assigned = bound.get(id);
        const added = saved.includes(id);
        const kind = available.has(id) ? "reported" : added || assigned ? "saved" : id === "@default" ? "offline" : "draft";
        const source = kind === "reported" ? model?.current_value === id ? t("程序当前", "Current") : t("程序报告", "Reported")
          : kind === "saved" ? t("已保存", "Saved") : kind === "offline" ? t("默认", "Default") : t("草稿", "Draft");
        const makeMain = view.main !== prefix + id && (added || assigned) && provider.enabled !== false ? ui?.makeMain(id) : undefined;
        return catalogRow(item, toggle, source, assigned?.map(slot => slotNames[slot]).join(" · ") ?? "", kind, prefix + id, makeMain);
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
  draftSection(mode, "mode", () => selectedMode, value => { selectedMode = value; render(); }, false);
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
    problem.show();
    ui?.issue("acp");
    ui?.status("program", unchecked);
    ui?.status("models", offline);
    status.classList.remove("warning");
    render();
  }

  function update() {
    const ack = connection();
    const path = workspace();
    if (observedConnection && (observedConnection !== ack || observedProject !== path || document.hidden)) stop();
    if (renderedConnection !== ack) render();
    command?.sync();
    const capable = canConfigureACP(ack) && supportsMethod(ack, "acp_inspect");
    if (!capable) ui?.status("program", unsupported);
    ui?.status("account", t("程序管理", "Managed by ACP"));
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
    if (form.fields.disabled || ui && (form.hasDraft() || provider.enabled === false)) return;
    if (path !== project.textContent) return update();
    stop();
    const controller = new AbortController();
    pending = controller;
    ui?.status("program", checking, "running");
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
      const result = await inspectionSlot(provider.id, () => acp_inspect({ ack, params, signal: controller.signal, current }));
      if (!current()) return;
      const latest = await config_get({ params: { provider_id: provider.id } });
      if (!current()) return;
      if (latest.state !== "editable" || latest.saved_revision !== view.saved_revision
        || latest.provider?.id !== provider.id || latest.provider.acp_profile !== "local-command") throw { code: "config_conflict" };
      report = result;
      observeACPImages(ack, path, result);
      if (ui) {
        ui.status("program", result.state === "ok" ? t("通过", "Passed") : failed, result.state === "ok" ? "ok" : "error");
        const declared = option(result, "model");
        if (declared && result.state === "ok") ui.status("models", t("程序报告", "Reported"), "ok");
        ui.issue("acp", inspectionFailure(result));
      } else problem.show(inspectionFailure(result));
      status.classList.toggle("warning", result.state !== "ok");
      const outcome = result.state === "ok" ? "" : result.reason === "deadline_exceeded" ? t("检查超时", "Check timed out")
        : result.reason === "rpc_authentication" ? t("需要登录，请按程序要求完成认证后重新检查。", "Sign in with the program and check again.")
        : t("检查失败", "Check failed");
      status.textContent = [outcome, result.reason, result.capabilities && "ACP 1",
        result.capabilities && (result.resume_method ?? t("未声明恢复能力", "Resume not advertised"))].filter(Boolean).join(" · ");
      observations.open = !!result.capabilities;
      render();
    } catch (error) {
      if (!current()) return;
      status.classList.add("warning");
      const code = (error as { code?: string })?.code;
      const specific = code === "unsupported" ? t("仅可检查已保存的通用 ACP 连接。", "Only saved local ACP commands can be checked.")
        : code === "response_invalid" ? t("程序报告无效或含敏感信息。", "The report is invalid or contains sensitive information.")
        : code === "response_too_large" ? t("程序报告超过大小限制。", "The report exceeds the size limit.")
        : undefined;
      status.textContent = inspectionProblem(error, specific);
      if (ui) {
        ui.status("program", failed, "error");
        ui.inspection("acp", error, inspectionSummary(error, specific));
      } else problem.inspect(error);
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
    const next = [...new Set([...saved, ...checked])].filter(id => checked.has(id));
    if (custom.value) {
      const error = officialModelError("acp", custom.value);
      if (error) return invalid(custom, error);
      if (checked.has(custom.value)) return invalid(custom, t("该模型已选中。", "Model already selected."));
      next.push(custom.value);
    }
    if (next.length > 128 || next.some(id => officialModelError("acp", id))) {
      return form.inform(t("请选择最多 128 个有效模型 ID。", "Choose up to 128 valid model IDs."));
    }
    const patch: OfficialProviderFields | undefined = command ? command.read() : {};
    if (!patch) return;
    Object.assign(patch, metadata.read());
    if (next.length !== saved.length || next.some((id, i) => id !== saved[i])) patch.model_ids = next;
    if (selectedMode !== previousMode) {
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
      if (!connection()?.capabilities.includes("core")) return form.inform(t("请重新连接后保存强度。", "Reconnect to save effort."));
      patch.model_efforts = Object.fromEntries(prefs);
    }
    if (patch.acp_args && (patch.supported_efforts || patch.model_efforts)) {
      return form.inform(t("请将程序更改与推理强度分开保存。新程序需要重新检查档位。",
        "Save program changes and effort changes separately. Check the new program for its available levels."));
    }
    if (!Object.keys(patch).length) return form.inform();
    if (patch.model_ids || patch.acp_mode !== undefined || patch.model_efforts || patch.supported_efforts) {
      patch.acp_profile = "local-command";
      patch.driver = "acp";
    }
    return [{ op: "put_provider", provider_id: provider.id, fields: patch }];
  }
  render();
  function commit(ops: ConfigOperation[]) {
    const op = ops[0];
    if (op.op !== "put_provider" || op.provider_id !== provider.id) return;
    metadata.stage(op.fields);
    previousMode = op.fields.acp_mode ?? previousMode;
    models.stage(ops);
    command?.confirmed(op.fields);
    if (op.fields.acp_args) {
      supported.clear();
      efforts.clear();
      original.clear();
      stop();
      render();
    }
    if (op.fields.supported_efforts && publishFor) {
      publishFor = undefined;
      levels.defaultChecked = levels.checked = false;
    }
  }
  function removal(ops: ConfigOperation[]) {
    const op = ops[0];
    const catalog = models.removal(ops);
    if (op.op !== "put_provider" || !op.fields.acp_args || !original.size) return catalog;
    return {
      title: t("确认清除自定义推理强度", "Confirm clearing custom reasoning effort"),
      detail: [catalog?.detail, t("更换程序或参数会清除以下模型的推理强度。",
        "Changing the program or arguments clears effort for these models."), ...original.keys()].filter(Boolean).join("\n"),
      cancel() { command!.reset(provider.acp_args ?? []); catalog?.cancel(); },
    };
  }
  return { ...form, operations, removal, authorizeCommand: command?.authorized, permissionBlocked: () => !canConfigureACP(connection()),
    modelIds: () => [...checked, ...(custom.value ? [custom.value] : [])],
    live: { stop, update, result: () => undefined } };
}
