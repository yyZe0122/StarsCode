import type { WriteGuard } from "./bridge";
import { choiceButton } from "./choice";
import { t } from "./i18n";
import { createModelChoice } from "./model-choice";
import { officialEffortDriver } from "./effort";
import { stillReported } from "./official-effort";
import { bindingProblem, candidateProblem, validReference, type ModelEvidence, type ProfileRequirements } from "./profile-bindings";
import { label, select } from "./provider-editor";
import { automaticStarHint, element } from "./turn";
import type { ProfileCandidate, ProfileV1 } from "./types";

interface Draft extends ModelEvidence {
  value: ProfileCandidate;
  verified: boolean;
}

export function automaticHint(kind: ProfileV1["kind"]) {
  return kind === "star" ? automaticStarHint : t("上级模型在首次分派时选定，续接沿用原模型，不另发选模请求。",
    "The parent chooses on first dispatch. Resumes keep that model. No separate selection request is made.");
}

export function profileModels(source: ProfileV1 | undefined, guard: WriteGuard, requirements: () => ProfileRequirements, change: () => void) {
  const { ack } = guard;
  const extended = ack.capabilities.includes("profiles");
  const catalog = ack.capabilities.includes("profiles");
  const mode = select({ default: t("自动分配", "Automatic"), explicit: t("指定模型", "Choose a model") });
  const root = element("div", "", "profile-binding");
  const preferred = element("div");
  const note = element("p");
  root.append(label(t("模型", "Model"), mode), preferred, note);
  const fallbacks = element("div", "", "profile-fallbacks");
  const add = choiceButton(t("添加备用模型", "Add fallback"));
  const list = element("div");
  fallbacks.append(list, add);
  const manual = () => ({ driver: "native", model: "" });
  const draft = (value: ProfileCandidate): Draft => ({
    value: { ...value }, verified: false, configured: false, listedEffort: false,
  });
  const drafts = source && !source.binding.slot ? [source.binding, ...(source.fallbacks ?? [])].map(draft) : [draft(manual())];
  mode.value = source && !source.binding.slot ? "explicit" : "default";
  let controls: { focus(): void; close(): void; update(): void; status: HTMLElement }[] = [];
  const explicit = () => mode.value === "explicit";
  const close = () => controls.forEach(control => {
    control.close();
    control.update();
  });
  function focus(index: number) {
    if (index) fallbacks.closest("details")!.open = true;
    controls[index].focus();
  }

  function move(index: number, to: number) {
    const [entry] = drafts.splice(index, 1);
    if (to >= 0) drafts.splice(to, 0, entry);
    change();
    render();
    focus(to >= 0 ? to : Math.min(index, drafts.length - 1));
  }

  function row(entry: Draft, index: number) {
    const container = element("div", "", "profile-candidate");
    const title = index ? t("备用 ", "Fallback ") + index : t("首选模型", "Preferred model");
    const live = () => guard.current() && explicit() && drafts[index] === entry && container.isConnected;
    const heading = element("div", "", "line profile-candidate-actions");
    heading.append(element("strong", title));
    if (drafts.length > 1) {
      const action = (name: string, to: number, disabled = false, style = "quiet") => {
        const button = choiceButton(name, style);
        button.disabled = disabled;
        button.setAttribute("aria-label", name + " · " + title);
        button.onclick = event => { if (event.detail <= 1 && !disabled && live()) move(index, to); };
        heading.append(button);
      };
      action(t("上移", "Move up"), index - 1, !index);
      action(t("下移", "Move down"), index + 1, index === drafts.length - 1);
      action(t("移除", "Remove"), -1, false, "danger-outline");
    }
    const status = element("p", "", "profile-binding-status");
    const inherit = choiceButton(t("改为继承强度", "Use inherited effort"));
    function update() {
      const { driver, model, effort } = entry.value;
      const unverified = !entry.verified || effort && (!entry.listedEffort
        || entry.effortSource && !stillReported(entry.effortSource, driver, model, effort));
      status.textContent = model ? [
        unverified && driver, !catalog && model, unverified && effort, unverified && t("待核实", "Unverified"),
        bindingProblem(requirements(), ack, driver),
      ].filter(Boolean).join(" · ") : "";
      status.hidden = !status.textContent;
      inherit.hidden = !extended || !effort || !unverified;
    }
    container.append(heading);
    if (catalog) {
      const picker = createModelChoice({
        ack, view: "saved", current: live, canCreate: true, discover: true, manual: validReference, label: title,
        effortMode: extended ? "profile" : "inherit",
        value: () => {
          const { driver, model, effort } = entry.value;
          return model ? { driver, model, provider: model.split("/", 1)[0], ...(effort && { effort }) } : {};
        },
        allow: item => !bindingProblem(requirements(), ack, item.driver, item),
        describe: item => bindingProblem(requirements(), ack, item.driver, item),
        onPick({ driver, model, effort }, item) {
          if (!live()) return;
          entry.value = { driver, model, ...(effort && { effort }) };
          entry.verified = true;
          entry.configured = item.configured ?? true;
          entry.listedEffort = !!effort && !!item.efforts?.includes(effort);
          if (effort && item.effortSource) entry.effortSource = item.effortSource;
          else delete entry.effortSource;
          change();
        },
      });
      if (!entry.verified) delete picker.trigger.dataset.agent;
      inherit.onclick = () => {
        delete entry.value.effort;
        delete entry.effortSource;
        change();
        picker.refresh();
        if (!entry.verified) delete picker.trigger.dataset.agent;
        picker.trigger.focus();
      };
      controls.push({ close: picker.close, focus: () => picker.trigger.focus(), status, update });
      container.append(picker.root, inherit);
    } else {
      // With no catalog capability, keep B1's manual path. Core checks the
      // instance and protocol. Opening a draft never rewrites a stored value.
      const more = element("details");
      const driver = select({ native: "Native", codex: "Codex", claude: "Claude Code", acp: "ACP", antigravity: "Antigravity CLI" });
      driver.value = entry.value.driver;
      if (driver.selectedIndex === -1) driver.add(new Option(entry.value.driver, entry.value.driver, true, true));
      const model = element("textarea");
      model.rows = 1;
      model.value = entry.value.model;
      const strength = element("label");
      function effortControl() {
        const official = officialEffortDriver(driver.value);
        const saved = entry.value.effort ?? "";
        const field = element("textarea");
        field.readOnly = official;
        field.rows = 1;
        field.value = saved;
        field.oninput = () => {
          if (field.value) entry.value.effort = field.value;
          else delete entry.value.effort;
          update();
        };
        strength.replaceChildren(official
          ? t("强度 · 模型支持情况待核实", "Effort · Model support unverified")
          : t("强度 · 留空继承", "Effort · Blank to inherit"), field);
        return field;
      }
      let effort = effortControl();
      const refresh = () => {
        strength.hidden = !extended || !effort.value && !["native", "codex", "claude"].includes(driver.value);
        update();
      };
      driver.oninput = model.oninput = event => {
        entry.value = { driver: driver.value, model: event.target === model ? model.value : entry.value.model };
        if (event.target === driver) effort = effortControl();
        else effort.value = "";
        refresh();
      };
      refresh();
      more.append(element("summary", t("高级 · 手填模型", "Advanced · Manual model")),
        label(t("后端", "Driver"), driver), label(t("完整引用 · 实例/模型键", "Full reference · instance/model key"), model), strength);
      controls.push({ close() {}, focus() { more.open = true; model.focus(); }, status, update });
      container.append(more);
    }
    update();
    container.append(status);
    return container;
  }

  function render() {
    close();
    controls = [];
    preferred.replaceChildren();
    list.replaceChildren();
    preferred.hidden = !explicit();
    fallbacks.hidden = !explicit() || !extended;
    note.textContent = !explicit() ? automaticHint(requirements().kind)
      : !catalog ? t("没有目录权限，手填值由 Core 核对实例与协议。", "No catalog access. Core checks the instance and protocol for manual entries.")
      : !extended ? t("本次连接仅支持一个模型，强度继承默认值。", "This connection supports one model with inherited effort.")
      : t("按当前权限筛选，备用模型可在高级设置中调整。", "Filtered by permissions. Edit fallbacks under Advanced.");
    if (!explicit()) {
      if (drafts.some(row => row.value.model)) note.textContent += t(" 生效后移除指定模型、备用项和强度。",
        " This removes explicit models, fallbacks and efforts when applied.");
      return;
    }
    drafts.forEach((entry, index) => (index ? list : preferred).append(row(entry, index)));
  }
  mode.oninput = render;
  add.onclick = event => {
    if (event.detail > 1 || !guard.current() || !extended || !explicit()) return;
    drafts.push(draft(manual()));
    change();
    render();
    focus(drafts.length - 1);
  };
  render();

  function read(reject: (message: string) => void, locate = true) {
    if (!explicit()) return [];
    const seen = new Set<string>();
    for (const [index, { value }] of drafts.entries()) {
      const key = JSON.stringify([value.driver, value.model, value.effort ?? ""]);
      const problem = candidateProblem(value) || bindingProblem(requirements(), ack, value.driver)
        || (seen.has(key) ? t("后端、模型和强度不能完全重复。", "Duplicate driver, model and effort.") : "");
      if (problem) {
        reject(problem);
        controls[index].status.textContent = problem;
        controls[index].status.hidden = false;
        if (locate) focus(index);
        return;
      }
      seen.add(key);
    }
    return drafts.map(entry => ({ ...entry.value }));
  }

  const snapshot = () => JSON.stringify([mode.value, ...drafts.map(entry => entry.value)]);
  const initial = snapshot();
  return { root, fallbacks, read, close,
    raw: () => explicit() ? drafts.map(({ value: { driver, model, effort } }) =>
      ({ driver, model, ...(effort !== undefined && { effort }) })) : [],
    dirty: () => snapshot() !== initial,
    evidence: () => drafts.map(({ configured, listedEffort, effortSource }) => ({
      configured, listedEffort, ...(effortSource && { effortSource }),
    })),
    refresh: render };
}
