import { t } from "./i18n";
import { element } from "./turn";
import type { OfficialModel } from "./types";
import "./official-list.css";

// Group only variants identified by both the CLI label and the raw slug.
// The entries inside the fold always retain their exact, selectable IDs.
function variant(model: OfficialModel) {
  const match = /^(.+) \((none|minimal|low|medium|high|xhigh|max|ultra|persistent)\)$/i.exec(model.name ?? "");
  if (!match || /orchestrator/i.test(match[1]) || !model.id.endsWith("-" + match[2].toLowerCase())) return;
  const base = model.id.slice(0, -match[2].length - 1);
  if (base && !/orchestrator/i.test(base)) return { key: base + "\n" + match[1], title: match[1] };
}

function fold(title: string) {
  const group = element("details", "", "official-fold");
  group.append(element("summary", title));
  return group;
}

interface OfficialList {
  driver: string;
  models: Iterable<OfficialModel>;
  row(model: OfficialModel): HTMLElement | undefined;
  efforts: ReadonlyMap<string, string>;
  change?(id: string, effort: string): void;
}

export function officialRows({ driver, models, row, efforts, change }: OfficialList) {
  const visible: HTMLElement[] = [];
  const hidden: HTMLElement[] = [];
  const groups = new Map<string, HTMLDetailsElement>();
  let hiddenCount = 0;
  for (const model of models) {
    const item = row(model);
    if (!item) continue;
    const rows = model.hidden ? hidden : visible;
    if (model.hidden) hiddenCount++;
    const group = driver === "antigravity" && variant(model);
    if (group) {
      const key = Number(!!model.hidden) + group.key;
      let details = groups.get(key);
      if (!details) {
        details = fold(group.title + t(" · 推理强度", " · Reasoning effort"));
        groups.set(key, details);
        rows.push(details);
      }
      details.append(item);
      continue;
    }
    const selected = efforts.get(model.id);
    if ((driver !== "codex" && driver !== "claude" && driver !== "acp") || (!model.efforts?.length && !selected)) {
      rows.push(item);
      continue;
    }
    const card = element("div", "", "official-card");
    const details = fold("");
    const title = details.querySelector("summary")!;
    const caption = (value: string) => {
      title.textContent = t("推理强度 · ", "Reasoning effort · ") + (value || t("沿用官方设置", "Use program default"));
    };
    const options = model.efforts ?? [];
    caption(selected ? selected + (options.includes(selected) ? "" : t(" · 本次未列出", " · Not listed this time")) : "");
    if (change) {
      const control = element("select");
      control.setAttribute("aria-label", model.id + t(" 推理强度", " reasoning effort"));
      control.add(new Option(t("沿用官方设置", "Use program default"), ""));
      for (const value of options) {
        control.add(new Option(value + (value === model.default_effort ? t(" · 程序默认", " · Program default") : ""), value));
      }
      if (selected && !options.includes(selected)) {
        const saved = new Option(selected + t(" · 本次未列出", " · Not listed this time"), selected);
        saved.disabled = true;
        control.add(saved);
      }
      control.value = selected ?? "";
      control.oninput = () => {
        caption(control.value);
        change(model.id, control.value);
      };
      details.append(control);
    } else {
      const values = options.map(value => value === model.default_effort ? value + t("（程序默认）", " (program default)") : value);
      details.append(element("p", [...values, t("在设置中复用连接可调整", "Adjust by reusing the connection in settings")].join(" · ")));
    }
    card.append(item, details);
    rows.push(card);
  }
  if (hidden.length) {
    const details = fold(t("隐藏模型 · ", "Hidden models · ") + hiddenCount);
    details.append(...hidden);
    visible.push(details);
  }
  return visible;
}

export function modelLabel(model: OfficialModel, toggle: HTMLInputElement, source: string) {
  const label = element("label", "", "official-choice");
  const name = element("bdi", model.id);
  if (model.name && model.name !== model.id) name.append(element("small", model.name));
  label.append(toggle, name, element("span", source));
  return label;
}
