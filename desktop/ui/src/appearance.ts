import { element } from "./turn";
import { languageKey, languagePreference, t } from "./i18n";
import "./appearance.css";

const key = "starscode.appearance";
export const palettes = {
  obsidian: ["dark", "曜石黑", "Obsidian"], midnight: ["dark", "深蓝夜", "Midnight"], "warm-dark": ["dark", "暖炭棕", "Warm Dark"],
  paper: ["light", "素纸白", "Paper"], "warm-light": ["light", "暖象牙", "Warm Light"], mist: ["light", "青岚灰", "Mist"],
} as const;
export type Theme = keyof typeof palettes | "system";
const uiFonts = {
  system: t("系统默认", "System default"), segoe: "Segoe UI", yahei: "Microsoft YaHei UI", deng: "DengXian",
  noto: "Noto Sans SC", source: "Source Han Sans SC", inter: "Inter",
};
const codeFonts = {
  system: t("系统默认", "System default"), cascadia: "Cascadia Code", mono: "Cascadia Mono", consolas: "Consolas",
  jetbrains: "JetBrains Mono", fira: "Fira Code", courier: "Courier New",
};
const sizes = [14, 15, 16, 17, 18, 19, 20];
const spacing = [1.4, 1.5, 1.6, 1.7, 1.8, 1.9, 2];
const densities = { comfortable: t("标准", "Comfortable"), compact: t("紧凑", "Compact") };
const defaults = { theme: "obsidian", density: "comfortable", ui: "system", code: "system", size: 16, line: 1.7 } as const;

function choice<T extends Record<string, string>>(options: T, value: unknown): keyof T & string {
  return typeof value === "string" && Object.hasOwn(options, value) ? value : "system";
}

function preferences(data: unknown) {
  const source = data && typeof data === "object" ? data as Record<string, unknown> : {};
  return {
    theme: (source.theme === "system" || typeof source.theme === "string" && Object.hasOwn(palettes, source.theme)
      ? source.theme : source.theme === "light" ? "paper" : defaults.theme) as Theme,
    density: source.density === "compact" ? "compact" : defaults.density,
    ui: choice(uiFonts, source.ui),
    code: choice(codeFonts, source.code),
    size: sizes.find(n => n === source.size) ?? defaults.size,
    line: spacing.find(n => n === source.line) ?? defaults.line,
  };
}

export function createAppearance(page: HTMLElement, saved: (error?: string) => void, notifications?: HTMLFieldSetElement) {
  const root = document.documentElement;
  const system = matchMedia("(prefers-color-scheme: dark)");
  const status = element("p");
  status.setAttribute("role", "status");
  let value = preferences(defaults);
  try {
    value = preferences(JSON.parse(localStorage.getItem(key) ?? "null"));
  } catch {
    status.textContent = t("无法读取本机偏好，已使用默认外观。", "Couldn’t read local preferences. Using the default appearance.");
  }

  function applyTheme() {
    const palette = value.theme === "system" ? (system.matches ? "obsidian" : "paper") : value.theme;
    root.dataset.palette = palette;
    root.dataset.theme = palettes[palette][0];
  }
  function apply() {
    applyTheme();
    root.dataset.density = value.density;
    root.style.fontSize = value.size + "px";
    root.style.setProperty("--leading", String(value.line));
    if (value.ui === "system") root.style.removeProperty("--ui");
    else root.style.setProperty("--ui", '"' + uiFonts[value.ui] + '", var(--ui-default)');
    if (value.code === "system") root.style.removeProperty("--mono");
    else root.style.setProperty("--mono", '"' + codeFonts[value.code] + '", var(--mono-default)');
  }
  apply();
  system.addEventListener("change", applyTheme);

  const group = element("div", "", "palette-groups");
  const radios = new Map<Theme, HTMLInputElement>();
  function radio(id: Theme) {
    const input = element("input");
    input.type = "radio";
    input.name = "theme";
    input.value = id;
    input.checked = value.theme === id;
    radios.set(id, input);
    return input;
  }
  const auto = element("label", "", "system-theme");
  auto.append(radio("system"), t("跟随系统", "Follow system"), element("small", "Obsidian / Paper"));
  group.append(auto);
  for (const mode of ["dark", "light"]) {
    const options = element("fieldset");
    options.append(element("legend", mode === "dark" ? t("深色", "Dark") : t("浅色", "Light")));
    for (const id of Object.keys(palettes) as (keyof typeof palettes)[]) {
      const [theme, zh, en] = palettes[id];
      if (theme !== mode) continue;
      const label = element("label");
      const preview = element("span", "", "theme-preview");
      preview.dataset.palette = id;
      preview.append(element("i"), element("i"), element("i"));
      const name = element("span", t(zh, en));
      name.append(element("small", t(en, zh)));
      label.append(radio(id), preview, name);
      options.append(label);
    }
    group.append(options);
  }
  page.append(group);
  function select(label: string, entries: Record<string, string>, selected: string | number, parent: HTMLElement = fonts) {
    const field = element("label", label, "appearance-field");
    const menu = element("select");
    for (const [id, name] of Object.entries(entries)) menu.add(new Option(name, id));
    menu.value = String(selected);
    field.append(menu);
    parent.append(field);
    return menu;
  }
  const fonts = element("div", "", "appearance-fonts");
  const languages = { system: "跟随系统 / System", zh: "简体中文 / Simplified Chinese", en: "English / 英文" };
  let savedLanguage = languagePreference();
  const language = select(t("界面语言 / Language", "Language / 界面语言"), languages, savedLanguage, page);
  language.id = "interface-language";
  const languageStatus = element("p");
  languageStatus.id = "language-status";
  languageStatus.setAttribute("role", "status");
  language.setAttribute("aria-describedby", languageStatus.id);
  const reminder = t("下次打开桌面窗口时生效。关闭前请先保留草稿和其他未保存内容。",
    "Changes take effect the next time you open the desktop window. Save drafts and other unsaved work before closing.");
  languageStatus.textContent = reminder;
  page.append(languageStatus);
  const density = select(t("界面密度", "Interface density"), densities, value.density, page);
  density.id = "interface-density";
  if (notifications) page.append(notifications);
  const ui = select(t("界面字体", "Interface font"), uiFonts, value.ui);
  const code = select(t("代码字体", "Code font"), codeFonts, value.code);
  const size = select(t("基础字号", "Text size"), Object.fromEntries(sizes.map(n => [n, n + " px"])), value.size);
  const line = select(t("行距", "Line spacing"), Object.fromEntries(spacing.map(n => [n, n.toFixed(1) + t(" 倍", "×")])), value.line);
  const sample = element("section", "", "appearance-sample");
  sample.append(element("strong", "StarsCode"), element("p", t("在这里预览对话文字和代码。", "Preview chat text and code here.")),
    element("code", 'const project = "StarsCode"'));
  const reset = element("button", t("恢复默认外观", "Reset appearance"), "quiet");
  page.append(element("h3", t("字体与排版", "Typography")), fonts,
    element("p", t("仅使用本机已安装的字体，缺少时使用系统默认字体。",
      "Only installed fonts are used. Missing fonts fall back to the system default.")), sample, reset, status);

  function save() {
    apply();
    try {
      localStorage.setItem(key, JSON.stringify(value));
      if (localStorage.getItem(key) !== JSON.stringify(value)) throw new Error();
      status.textContent = "";
      saved();
    } catch {
      status.textContent = t("本机存储不可用，外观仅在本次打开时生效。", "Storage unavailable. Appearance changes apply only to this window.");
      saved(status.textContent);
    }
  }
  page.onchange = event => {
    if (event.target === language) {
      const selected = language.value;
      if (selected !== "system" && selected !== "zh" && selected !== "en") return;
      try {
        localStorage.setItem(languageKey, selected);
        if (localStorage.getItem(languageKey) !== selected) throw new Error();
        savedLanguage = selected;
        saved();
        languageStatus.textContent = t("语言偏好已保存。", "Language saved. ") + reminder;
      } catch {
        language.value = savedLanguage;
        languageStatus.textContent = t("本机存储不可用，语言偏好未保存。", "Storage unavailable. Language preference was not saved.");
        saved(languageStatus.textContent);
      }
      return;
    }
    const theme = group.querySelector<HTMLInputElement>("input:checked")!.value;
    value = preferences({ theme, density: density.value, ui: ui.value, code: code.value, size: Number(size.value), line: Number(line.value) });
    save();
  };
  reset.onclick = () => {
    value = preferences(defaults);
    radios.get(defaults.theme)!.checked = true;
    density.value = value.density;
    ui.value = code.value = "system";
    size.value = String(value.size);
    line.value = String(value.line);
    save();
  };
  return (option: Theme | keyof typeof densities) => {
    if (option === "compact" || option === "comfortable") {
      density.value = value.density = option;
    } else {
      radios.get(option)!.checked = true;
      value.theme = option;
    }
    save();
  };
}
