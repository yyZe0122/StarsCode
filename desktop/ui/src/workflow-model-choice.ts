import { choiceButton, choiceMenu, modelActions, modelClose } from "./choice";
import { t } from "./i18n";
import { readCatalog, resolveCatalogItem, type ModelItem } from "./model-candidates";
import { createModelChoice } from "./model-choice";
import { verifyOfficialEffort } from "./official-effort";
import { element } from "./turn";
import type { CatalogView, Negotiated, WorkflowNodeKind } from "./types";
import { validWorkflowModel } from "./workflow-types";

// A graph or decision transmits only the reference. Keep the identity that
// the user picked in the draft so a changed driver cannot inherit approval.
export interface WorkflowPick {
  model: string;
  driver?: string;
  configured?: boolean;
}

interface Field {
  ack: Negotiated;
  kind: WorkflowNodeKind;
  view: CatalogView;
  label: string;
  amend?: boolean;
  current(): boolean;
  generation(): number;
  value(): WorkflowPick | undefined;
  change(pick: WorkflowPick): void;
}

function restriction(kind: WorkflowNodeKind, item: ModelItem, amend = false) {
  if (amend && kind === "star" && item.driver !== "native") return t("恒星改参仅限 Native", "Star amendments require Native");
  const capability = kind === "star" ? item.capabilities.host_tasks : item.capabilities.child;
  return capability.state === "blocked" ? t("目录受限 · ", "Catalog restriction · ") + capability.reason : "";
}

// Decision references are not shareable graph declarations. Keep the
// original validator here, including model keys that contain more slashes.
export function validAmendmentModel(model: string) {
  const slash = model.indexOf("/");
  return slash > 0 && !/[\uD800-\uDFFF]/u.test(model)
    && [model.slice(0, slash), model.slice(slash + 1)].every(part => part && !/^\p{White_Space}|\p{White_Space}$/u.test(part));
}

export function workflowModelChoice(options: Field) {
  const { ack, kind, view, label, amend, generation, change } = options;
  const valid = amend ? validAmendmentModel : validWorkflowModel;
  let version = generation();
  const current = () => version === generation() && options.current();
  const beforeOpen = (event: Event) => {
    if ((event as ToggleEvent).newState === "open") version = generation();
  };
  if (ack.capabilities.includes("profiles")) {
    const picker = createModelChoice({
      ack, view, current, label, effortMode: "inherit", manual: valid, canCreate: true,
      continuation: !!amend,
      value: () => options.value() ?? {},
      allowDriver: driver => driver !== "antigravity" && (!amend || kind !== "star" || driver === "native"),
      allow: item => valid(item.model) && !restriction(kind, item, amend),
      describe: item => restriction(kind, item, amend),
      onPick({ model, driver }, item) { change({ model, driver, configured: !!item.configured }); },
    });
    picker.menu.addEventListener("beforetoggle", beforeOpen, true);
    return picker;
  }
  // Workflow permissions are independent of catalog read permission.
  const picker = choiceMenu(label, current, (menu, live) => {
    const model = element("input");
    model.autocomplete = "off";
    model.spellcheck = false;
    model.value = options.value()?.model ?? "";
    model.placeholder = "provider/model";
    model.autofocus = true;
    model.setAttribute("aria-label", label);
    const apply = choiceButton(t("使用手填", "Use manual entry"), "primary");
    const update = () => { apply.disabled = !valid(model.value); };
    model.oninput = update;
    update();
    apply.onclick = () => {
      if (!live() || !valid(model.value)) return;
      picker.close();
      change({ model: model.value });
    };
    const header = element("div", "", "model-header");
    header.append(element("h3", label), modelClose(picker.close));
    menu.append(header, element("p", t("无目录权限，请填写完整引用，由 Core 核对。",
      "No catalog access. Enter a full reference for Core to verify.")), model, modelActions(picker.close, apply));
  });
  picker.menu.classList.add("model-menu");
  picker.menu.addEventListener("beforetoggle", beforeOpen, true);
  function refresh() {
    const model = options.value()?.model;
    picker.trigger.textContent = model ? model + t(" · 继承默认", " · Inherit default") : t("手填完整模型引用", "Enter full model reference");
    picker.trigger.setAttribute("aria-label", label + " · " + picker.trigger.textContent);
  }
  refresh();
  return { ...picker, refresh };
}

export async function verifyWorkflowModels(ack: Negotiated, view: CatalogView, current: () => boolean,
  models: { kind: WorkflowNodeKind; pick: WorkflowPick }[], amend = false) {
  if (!models.length) return true;
  if (!ack.capabilities.includes("profiles")) return models.every(({ pick }) => !pick.driver);
  const page = await readCatalog(view, current).catch(() => undefined);
  if (!page || !current()) return false;
  for (const { kind, pick } of models) {
    const item = resolveCatalogItem(page, pick.model);
    if (!item || pick.driver && item.driver !== pick.driver || pick.configured && !item.configured
      || restriction(kind, item, amend)) return false;
    // Only the selected supervisor is a launch target. Never probe graph
    // declarations, future children, or amendments of a running snapshot.
    if (!amend && view === "running" && kind === "star") {
      if (!await verifyOfficialEffort({ ack, current }, { driver: item.driver, model: item.model, basis: page.basis })) return false;
    }
  }
  return current();
}
