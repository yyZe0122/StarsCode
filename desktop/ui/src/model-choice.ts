import { choiceButton, choiceMenu, modelClose } from "./choice";
import { agentNames, driverAgent, markModel } from "./agent-mark";
import { t } from "./i18n";
import { createModelDirectory, readCatalog, rememberModel, type Candidate, type ModelItem } from "./model-candidates";
import { element } from "./turn";
import type { CatalogView, Negotiated } from "./types";

export interface ModelSelection {
  driver: string;
  provider: string;
  model: string;
  effort?: string;
}

export interface ModelChoiceOptions {
  ack: Negotiated;
  view: CatalogView;
  value: Partial<ModelSelection> | (() => Partial<ModelSelection>);
  current(): boolean;
  onPick(selection: ModelSelection, item: ModelItem): void;
  allowDriver?(driver: string): boolean;
  allow?(item: ModelItem): boolean;
  effortMode: "inherit" | "turn" | "profile" | "preference";
  continuation?: boolean;
  discover?: boolean;
  canCreate?: boolean;
  manual?(model: string): boolean;
  label?: string;
  readOnly?: boolean;
  describe?(item: ModelItem): string;
}

export interface ModelCreationRequest {
  ack: Negotiated;
  current(): boolean;
  provider?: string;
  onSaved(model: string): void;
  onCancel(): void;
}

let creator: ((request: ModelCreationRequest) => void) | undefined;

export function registerModelCreator(open: (request: ModelCreationRequest) => void) {
  creator = open;
}

function canCreate({ ack, canCreate, readOnly }: ModelChoiceOptions) {
  return !!creator && canCreate && !readOnly && ack.major === 1 && ack.minor === 7
    && ack.capabilities.includes("config_manage") && ack.capabilities.includes("config_catalog");
}

function valueOf(options: ModelChoiceOptions) {
  return typeof options.value === "function" ? options.value() : options.value;
}

function matches(value: Partial<ModelSelection>, item: ModelItem) {
  return value.model === item.model && (!value.driver || value.driver === item.driver)
    && (!value.provider || value.provider === item.provider_id);
}

function allowed(options: ModelChoiceOptions, item: ModelItem) {
  return !options.readOnly && options.ack.capabilities.includes("config_catalog")
    && (options.allowDriver?.(item.driver) ?? true)
    && item.model.startsWith(item.provider_id + "/") && (options.allow?.(item) ?? true);
}

function selection(item: ModelItem, effort?: string): ModelSelection {
  return { driver: item.driver, provider: item.provider_id, model: item.model, ...(effort && { effort }) };
}

// The source owns this generation independently of the dismissed menu. Only
// an explicit save receipt from Settings may start the local catalog recheck.
export function requestModelCreation(options: ModelChoiceOptions, provider: string | undefined, focus: () => void,
  problem: (message: string) => void) {
  if (!creator || !canCreate(options) || !options.current()) return;
  let finished = false;
  let checking = false;
  const current = () => !finished && !!canCreate(options) && options.current();
  creator({
    ack: options.ack, current, ...(provider && { provider }),
    onCancel() {
      if (current()) focus();
      finished = true;
    },
    async onSaved(model) {
      if (checking || !current()) return;
      checking = true;
      const page = await readCatalog(options.view, current).catch(() => undefined);
      if (!current()) return;
      finished = true;
      focus();
      const item = page?.items.find(row => row.model === model && (!provider || row.provider_id === provider));
      if (!item || !allowed(options, { ...item, model })) {
        problem(t("模型已保存，但当前目录或准入条件无法核实。请重新选择。", "Model saved, but the catalog or eligibility could not be verified. Choose again."));
        return;
      }
      const saved = { ...item, model, configured: true };
      rememberModel({ ...saved, configured: true, source: "" });
      options.onPick(selection(saved), saved);
    },
  });
}

const inherit = t("继承默认", "Inherit default");
const unverified = t("待核实", "Unverified");

function effortChoices({ ack, effortMode }: ModelChoiceOptions, item: Candidate) {
  const has = (name: typeof ack.capabilities[number]) => ack.capabilities.includes(name);
  const turn = effortMode === "turn" && has("turn_selection") && has("turn_effort") && has("config_catalog");
  const profile = effortMode === "profile" && has("profile_model_candidates")
    && ["native", "codex", "claude"].includes(item.driver);
  const preference = effortMode === "preference" && has("config_manage") && (item.driver === "native"
    || (item.driver === "codex" || item.driver === "claude") && has("official_local_auth") && has("official_models_discover")
    || item.driver === "acp" && has("turn_effort") && has("acp_local_command") && has("official_local_auth"));
  const levels = preference && item.reported ? item.reported : turn || profile || preference ? item.efforts ?? [] : [];
  const custom = !levels.length && (profile || preference) && (item.driver === "native"
    ? item.protocol === "openai-chat" || item.protocol === "openai-responses"
    : profile && (item.driver === "codex" || item.driver === "claude"));
  return { levels, custom };
}

// These are the spellings accepted by the profile format. Only the catalog
// can say which ones are available for a particular model and account.
const commonEfforts = ["low", "medium", "high", "xhigh", "max"];
const codexEfforts = ["none", "minimal", ...commonEfforts, "ultra", "persistent"];
export function profileEffortValues(driver: string): readonly string[] {
  return driver === "codex" ? codexEfforts : driver === "claude" ? commonEfforts : [];
}

function validCustom(driver: string, value: string) {
  if (driver === "native") return !!value && value.trim() === value && !/[\p{Cc}\p{Cs}]/u.test(value);
  return profileEffortValues(driver).includes(value);
}

export function modelChoiceDirectory(options: ModelChoiceOptions, close: () => void, create: (provider?: string) => void) {
  const { ack, view, current, manual, effortMode } = options;
  const value = valueOf(options);
  const selected = (item: ModelItem) => matches(value, item);
  const staged = (item: ModelItem) => selected(item) ? value.effort : undefined;
  const verified = (item: ModelItem, effort: string, levels: string[]) =>
    value.driver === item.driver && levels.includes(effort);
  function pick(item: Candidate, effort?: string) {
    if (!current() || !allowed(options, item)) return;
    const { levels, custom } = effortChoices(options, item);
    if (effort && !levels.includes(effort) && !(custom && validCustom(item.driver, effort))) return;
    rememberModel(item);
    close();
    options.onPick(selection(item, effort), item);
  }
  return createModelDirectory({
    ack, view, current, close, continuation: !!options.continuation, readOnly: !!options.readOnly, discover: !!options.discover,
    ...(options.allowDriver && { allowDriver: options.allowDriver }),
    inspect: effortMode === "profile" || effortMode === "preference",
    allowManual(item) {
      const effort = staged(item);
      return allowed(options, item) && (!effort || verified(item, effort, item.efforts ?? []));
    },
    ...(canCreate(options) && { create }),
    ...(manual && ack.capabilities.includes("config_catalog") && { manual: {
      valid: manual,
      select(_model: string, item?: ModelItem) {
        if (!item) return;
        pick({ ...item, configured: !!item.configured, source: "" }, staged(item));
      },
    } }),
    row(item, main) {
      const button = choiceButton("", "choice-model");
      button.disabled = !allowed(options, item);
      if (selected(item)) button.setAttribute("aria-current", "true");
      const effort = staged(item);
      const { levels } = effortChoices(options, item);
      const preference = item.preference;
      const tags = [agentNames[driverAgent(item.driver, item.agent)], item.source, item.name, item.model === main && t("主模型", "Main model"),
        options.describe?.(item), effortMode === "inherit" && inherit,
        effort && (verified(item, effort, levels) ? effort : effort + " · " + unverified),
        preference && t("偏好 ", "Preference ") + preference + (item.efforts?.includes(preference) ? "" : " · " + unverified)];
      button.append(element("bdi", item.model, "model-ref"), element("span", tags.filter(Boolean).join(" · "), "model-info"));
      // Clicking the row commits a new target with inheritance. Re-selecting
      // the current one never silently drops a stored, unverified override.
      button.onclick = () => {
        if (effort && !verified(item, effort, levels)) {
          button.parentElement?.querySelector<HTMLButtonElement>(".model-more")?.click();
          return;
        }
        pick(item, effort);
      };
      return button;
    },
    details(item) {
      const { levels, custom } = effortChoices(options, item);
      const effort = staged(item);
      if (!levels.length && !custom && !effort) return;
      return setCustomAction => {
        const panel = element("div");
        const title = effortMode === "turn" ? t("本轮强度", "Turn effort")
          : effortMode === "profile" ? t("候选强度", "Candidate effort") : t("模型偏好", "Model preference");
        panel.append(element("h3", title), element("bdi", item.model));
        if (effort && !verified(item, effort, levels)) panel.append(element("p", effort + " · " + unverified));
        for (const step of ["", ...levels]) {
          const button = choiceButton(step || inherit);
          if (step === (effort ?? "") && (!effort || verified(item, effort, levels))) button.setAttribute("aria-current", "true");
          button.onclick = () => pick(item, step);
          panel.append(button);
        }
        if (custom && item.driver !== "native") {
          const more = element("details");
          more.append(element("summary", t("高级 · 指定协议值", "Advanced · Protocol value")),
            element("p", t("该模型未报告档位。选用前请确认账号支持。", "No reported levels. Check that your account supports this value.")));
          for (const step of profileEffortValues(item.driver)) {
            const button = choiceButton(step);
            button.onclick = () => pick(item, step);
            more.append(button);
          }
          panel.append(more);
        } else if (custom) {
          const more = element("details");
          const input = element("input");
          input.value = effort ?? "";
          input.placeholder = t("服务支持的强度", "Supported effort");
          input.setAttribute("aria-label", input.placeholder);
          const use = choiceButton(t("使用自定义强度", "Use custom effort"), "primary");
          const update = () => { use.disabled = !validCustom(item.driver, input.value); };
          input.oninput = update;
          update();
          use.onclick = () => pick(item, input.value);
          more.ontoggle = () => {
            if (more.isConnected) setCustomAction(more.open ? use : undefined);
          };
          more.append(element("summary", t("高级 · 自定义", "Advanced · Custom")), input);
          panel.append(more);
        }
        return panel;
      };
    },
  });
}

export function createModelChoice(options: ModelChoiceOptions) {
  const title = options.label ?? t("选择模型", "Choose model");
  let generation = 0;
  let value = options.value;
  const read = () => typeof value === "function" ? value() : value;
  const status = element("small", "", "choice-receipt");
  status.setAttribute("role", "status");
  const field = choiceMenu(title, options.current, (menu, live) => {
    const id = ++generation;
    const initial = { ...read() };
    const current = () => {
      if (generation !== id || !field.root.isConnected || field.trigger.matches(":disabled") || !options.current()) return false;
      const next = read();
      return initial.model === next.model && initial.driver === next.driver && initial.provider === next.provider && initial.effort === next.effort;
    };
    const source: ModelChoiceOptions = {
      ...options, current, value: initial,
      onPick(selection, item) {
        status.textContent = "";
        if (typeof value !== "function") value = selection;
        options.onPick(selection, item);
        refresh();
      },
    };
    const directory = modelChoiceDirectory({ ...source, current: () => live() && current() }, field.close, provider => {
      if (!live() || !current()) return;
      field.close();
      requestModelCreation(source, provider, field.focus, message => { status.textContent = message; });
    });
    const header = element("div", "", "model-header");
    header.append(element("h3", title), modelClose(field.close));
    menu.append(header, directory.root, directory.actions);
    void directory.load();
    return directory.close;
  });
  field.menu.classList.add("model-picker", "model-menu");
  field.root.append(status);
  function refresh() {
    const { driver, model, effort } = read();
    field.trigger.textContent = model ? [model, effort ?? inherit].join(" · ") : title;
    const agent = driver ? driverAgent(driver) : undefined;
    field.trigger.title = [title, agent && agentNames[agent], model, effort].filter(Boolean).join(" · ");
    field.trigger.setAttribute("aria-label", field.trigger.title);
    markModel(field.trigger, agent);
  }
  refresh();
  return { ...field, refresh, close() { generation++; field.close(); } };
}
