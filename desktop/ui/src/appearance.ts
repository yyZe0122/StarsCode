import { element } from "./turn";
import { languageKey, languagePreference, t } from "./i18n";
import "./appearance.css";

const key = "starscode.appearance";
export const palettes = {
  obsidian: ["dark", "石墨紫", "Graphite Violet"],
  midnight: ["dark", "松烟青", "Pine Teal"],
  "warm-dark": ["dark", "暖炭", "Warm Charcoal"],
  paper: ["light", "瓷白紫", "Porcelain Violet"],
  mist: ["light", "雾青", "Mist Teal"],
  "warm-light": ["light", "暖象牙", "Warm Ivory"],
} as const;
type Palette = keyof typeof palettes;
export type Theme = Palette | "system";
const paletteIds = Object.keys(palettes) as Palette[];
function nameOf(id: Palette) {
  const [, zh, en] = palettes[id];
  return t(zh, en);
}
const uiFonts = {
  system: t("系统默认", "System default"), segoe: "Segoe UI", yahei: "Microsoft YaHei UI", deng: "DengXian",
  noto: "Noto Sans SC", source: "Source Han Sans SC", inter: "Inter",
};
const codeFonts = {
  system: t("系统默认", "System default"), cascadia: "Cascadia Code", mono: "Cascadia Mono", consolas: "Consolas",
  jetbrains: "JetBrains Mono", fira: "Fira Code", courier: "Courier New",
};
const sizes = [14, 15, 16, 17, 18, 19, 20];
const codeSizes = [12, 13, ...sizes];
const spacing = [1.4, 1.5, 1.6, 1.7, 1.8, 1.9, 2];
const densities = { comfortable: t("标准", "Comfortable"), compact: t("紧凑", "Compact") };
const hex = /^#[0-9a-f]{6}$/i;
const importLimit = 4096;
const defaults = {
  theme: "obsidian", dark: "obsidian", light: "paper", accent: null,
  density: "comfortable", ui: "system", code: "system", size: 16, codeSize: 14, line: 1.7,
} as const;

function choice<T extends Record<string, string>>(options: T, value: unknown): keyof T & string {
  return typeof value === "string" && Object.hasOwn(options, value) ? value : "system";
}

// Only this projection is applied, stored or shared. A damaged local field
// falls back independently, preserving the user's other choices.
function preferences(data: unknown) {
  const source = data && typeof data === "object" ? data as Record<string, unknown> : {};
  return {
    theme: (source.theme === "system" ? "system" : paletteIds.find(id => id === source.theme)
      ?? (source.theme === "light" ? "paper" : defaults.theme)) as Theme,
    dark: paletteIds.find(id => id === source.dark && palettes[id][0] === "dark") ?? defaults.dark,
    light: paletteIds.find(id => id === source.light && palettes[id][0] === "light") ?? defaults.light,
    accent: typeof source.accent === "string" && hex.test(source.accent) ? source.accent : null,
    density: source.density === "compact" ? "compact" : defaults.density,
    ui: choice(uiFonts, source.ui),
    code: choice(codeFonts, source.code),
    size: sizes.find(n => n === source.size) ?? defaults.size,
    codeSize: codeSizes.find(n => n === source.codeSize) ?? defaults.codeSize,
    line: spacing.find(n => n === source.line) ?? defaults.line,
  };
}

type Appearance = ReturnType<typeof preferences>;

function imported(text: string) {
  if (text.length > importLimit) return;
  let source: Record<string, unknown>;
  try {
    source = JSON.parse(text);
  } catch {
    return;
  }
  if (!source || typeof source !== "object" || Array.isArray(source)) return;
  const result = preferences(source);
  const fields = Object.entries(result);
  // Flat keys and enum values never contain colons. Count the original
  // separators as JSON.parse would silently discard repeated fields.
  if (Object.keys(source).length !== fields.length || text.split(":").length !== fields.length + 1
    || fields.some(([k, v]) => !Object.hasOwn(source, k) || source[k] !== v)) return;
  return result;
}

// Keep the original choice for sharing. Mix only the displayed color toward
// white or black until it clears 4.5:1 even on the selected/hovered surfaces
// (relative luminance <= 0.05 in dark palettes and >= 0.70 in light ones).
function readableAccent(color: string, dark: boolean) {
  const rgb = [1, 3, 5].map(i => parseInt(color.slice(i, i + 2), 16));
  for (let step = 0; step < 100; step++) {
    const mixed = rgb.map(n => Math.round(n + ((dark ? 255 : 0) - n) * step / 100));
    const [r, g, b] = mixed.map(n => {
      const c = n / 255;
      return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
    });
    const luma = 0.2126 * r + 0.7152 * g + 0.0722 * b;
    if ((dark ? (luma + 0.05) / 0.10 : 0.75 / (luma + 0.05)) >= 4.5) {
      return "#" + mixed.map(n => n.toString(16).padStart(2, "0")).join("").toUpperCase();
    }
  }
  return dark ? "#FFFFFF" : "#000000";
}

function exchange(page: HTMLElement, value: Appearance, accept?: (next: Appearance) => void) {
  const dialog = element("dialog", "", "appearance-json");
  const title = element("h3", accept ? t("导入外观 JSON", "Import appearance JSON") : t("导出外观 JSON", "Export appearance JSON"));
  title.id = "appearance-json-title";
  dialog.setAttribute("aria-labelledby", title.id);
  const text = element("textarea");
  text.setAttribute("aria-labelledby", title.id);
  text.autocomplete = "off";
  text.spellcheck = false;
  text.readOnly = !accept;
  if (accept) text.placeholder = t("在此粘贴完整的外观 JSON", "Paste the complete appearance JSON here");
  else text.value = JSON.stringify(value, null, 2);
  const status = element("p");
  status.setAttribute("role", "status");
  text.oninput = () => {
    text.removeAttribute("aria-invalid");
    status.textContent = "";
  };
  const footer = element("div", "", "line");
  const close = element("button", t("关闭", "Close"), "quiet");
  const action = element("button", accept ? t("应用外观", "Apply appearance") : t("复制 JSON", "Copy JSON"), "primary");
  close.onclick = () => dialog.close();
  action.onclick = async () => {
    if (accept) {
      const next = imported(text.value);
      if (!next) {
        text.setAttribute("aria-invalid", "true");
        status.textContent = text.value.length > importLimit
          ? t(`外观 JSON 最多 ${importLimit} 个字符。原外观已保留。`, `Limit of ${importLimit} characters exceeded. Your appearance has not changed.`)
          : t("无法导入。请检查 JSON 格式、字段和取值，原外观已保留。",
            "Check the JSON format, fields and values. Your appearance has not changed.");
        text.focus();
        return;
      }
      dialog.close();
      accept(next);
    } else {
      try {
        await navigator.clipboard.writeText(text.value);
        status.textContent = t("外观 JSON 已复制。", "Appearance JSON copied.");
      } catch {
        if (!dialog.open) return;
        text.focus();
        text.select();
        status.textContent = t("无法自动复制。请按 Ctrl+C 复制选中的 JSON。", "Press Ctrl+C to copy the selected JSON.");
      }
    }
  };
  footer.append(close, action);
  dialog.append(title, element("p", t("仅包含配色、密度和排版。语言、通知和其他设置保持不变。",
    "Only colors, density and typography are included. Language, notifications and other settings stay unchanged.")), text, status, footer);
  dialog.onclose = () => dialog.remove();
  page.append(dialog);
  dialog.showModal();
  text.focus();
  if (!accept) text.select();
}

export function createAppearance(page: HTMLElement, saved: (error?: string) => void, notifications?: HTMLFieldSetElement,
  temporary = () => false) {
  const root = document.documentElement;
  const system = matchMedia("(prefers-color-scheme: dark)");
  const status = element("p", "", "appearance-status");
  status.setAttribute("role", "status");
  let value = preferences(defaults);
  try {
    value = preferences(JSON.parse(localStorage.getItem(key) ?? "null"));
  } catch {
    status.textContent = t("无法读取本机偏好，已使用默认外观。", "Couldn’t read local preferences. Using the default appearance.");
  }

  const heading = element("div", "", "appearance-heading");
  const incoming = element("button", t("导入 JSON", "Import JSON"), "quiet");
  const outgoing = element("button", t("导出 JSON", "Export JSON"), "quiet");
  const reset = element("button", t("恢复默认外观", "Reset appearance"));
  heading.append(element("h3", t("配色", "Color theme")), incoming, outgoing, reset);
  page.append(heading, status);

  function select(parent: HTMLElement, label: string, entries: Record<string, string> | string[][]) {
    const field = element("label", label, "appearance-field");
    const menu = element("select");
    for (const [id, name] of Array.isArray(entries) ? entries : Object.entries(entries)) menu.add(new Option(name, id));
    field.append(menu);
    parent.append(field);
    return menu;
  }

  const group = element("div", "", "palette-groups");
  const radios = new Map<Theme, HTMLInputElement>();
  function radio(id: Theme) {
    const input = element("input");
    input.type = "radio";
    input.name = "theme";
    input.value = id;
    input.onchange = () => save({ theme: id });
    radios.set(id, input);
    return input;
  }
  const auto = element("div", "", "system-theme");
  const autoLabel = element("label");
  const current = element("small");
  autoLabel.append(radio("system"), t("跟随系统", "Follow system"), current);
  auto.append(autoLabel);
  group.append(auto);
  const pair = element("div", "", "system-palettes");
  auto.append(pair);
  const modes = { dark: t("深色", "Dark"), light: t("浅色", "Light") };
  const menus = new Map<keyof typeof modes, HTMLSelectElement>();
  for (const mode of ["dark", "light"] as const) {
    const ids = paletteIds.filter(id => palettes[id][0] === mode);
    const menu = select(pair, modes[mode], ids.map(id => [id, nameOf(id)]));
    menu.onchange = () => save({ [mode]: menu.value });
    menus.set(mode, menu);
    const options = element("fieldset");
    options.append(element("legend", modes[mode]));
    for (const id of ids) {
      const label = element("label");
      const preview = element("span", "", "theme-preview");
      preview.dataset.palette = id;
      preview.dataset.theme = mode;
      preview.setAttribute("aria-hidden", "true");
      preview.append(element("span", "", "preview-nav"), element("span", "", "preview-reply"), element("span", "", "preview-editor"));
      label.append(radio(id), preview, element("span", nameOf(id)));
      options.append(label);
    }
    group.append(options);
  }
  page.append(group);

  const accents = element("div", "", "appearance-accent");
  const accentLabel = t("强调色", "Accent color");
  const picker = element("input");
  picker.type = "color";
  picker.setAttribute("aria-label", accentLabel);
  const color = element("input");
  color.setAttribute("aria-label", t("强调色十六进制值", "Accent hex value"));
  color.autocomplete = "off";
  color.spellcheck = false;
  const accentHint = element("p");
  accentHint.id = "accent-hint";
  accentHint.setAttribute("role", "status");
  color.setAttribute("aria-describedby", accentHint.id);
  const clear = element("button", t("使用配色默认值", "Use theme color"), "quiet");
  accents.append(element("strong", accentLabel), picker, color, clear, accentHint);
  page.append(accents);
  picker.onchange = () => save({ accent: picker.value.toUpperCase() });
  color.onchange = () => {
    if (hex.test(color.value)) save({ accent: color.value.toUpperCase() });
    else {
      color.setAttribute("aria-invalid", "true");
      clear.disabled = false;
      accentHint.textContent = t("请输入六位色值，例如 #A890F0。原强调色已保留。", "Use six hex digits, e.g. #A890F0. The accent is unchanged.");
    }
  };
  clear.onclick = () => save({ accent: null });

  const fonts = element("div", "", "appearance-fonts");
  const pixels = (options: number[]) => options.map(n => [String(n), n + " px"]);
  const fields = {
    ui: select(fonts, t("界面字体", "Interface font"), uiFonts),
    size: select(fonts, t("基础字号", "Text size"), pixels(sizes)),
    code: select(fonts, t("代码字体", "Code font"), codeFonts),
    codeSize: select(fonts, t("代码字号", "Code size"), pixels(codeSizes)),
    density: select(fonts, t("界面密度", "Interface density"), densities),
    line: select(fonts, t("行距", "Line spacing"), spacing.map(n => [String(n), n.toFixed(1) + t(" 倍", "×")])),
  };
  fields.density.id = "interface-density";
  for (const [name, menu] of Object.entries(fields)) {
    menu.onchange = () => save({ [name]: name === "size" || name === "codeSize" || name === "line" ? Number(menu.value) : menu.value });
  }
  const sample = element("section", "", "appearance-sample");
  sample.append(element("p", t("新对话会沿用当前项目的设置。", "New conversations use the current project settings.")),
    element("code", 'const project = "StarsCode"'));
  page.append(element("h3", t("字体与排版", "Typography")), fonts, sample,
    element("p", t("仅使用本机字体，缺少时使用系统默认字体。", "Missing fonts fall back to the system default.")));

  const languages = { system: "跟随系统 / System", zh: "简体中文 / Simplified Chinese", en: "English / 英文" };
  let savedLanguage = languagePreference();
  const language = select(page, t("界面语言 / Language", "Language / 界面语言"), languages);
  language.id = "interface-language";
  language.value = savedLanguage;
  const languageStatus = element("p");
  languageStatus.id = "language-status";
  languageStatus.setAttribute("role", "status");
  language.setAttribute("aria-describedby", languageStatus.id);
  const reminder = t("下次打开桌面窗口时生效。关闭前请先保留草稿和其他未保存内容。",
    "Changes take effect the next time you open the desktop window. Save drafts and other unsaved work before closing.");
  languageStatus.textContent = reminder;
  page.append(languageStatus);
  if (notifications) page.append(notifications);

  function applyTheme() {
    const follow = value.theme === "system";
    const palette = value.theme === "system" ? (system.matches ? value.dark : value.light) : value.theme;
    const mode = palettes[palette][0];
    root.dataset.palette = palette;
    root.dataset.theme = mode;
    current.textContent = follow ? nameOf(palette) : "";
    for (const [scheme, menu] of menus) {
      menu.disabled = !follow;
      menu.value = value[scheme];
    }
    for (const scheme of ["dark", "light"] as const) {
      const key = "--custom-" + scheme;
      if (value.accent) root.style.setProperty(key, readableAccent(value.accent, scheme === "dark"));
      else root.style.removeProperty(key);
    }
    const actual = getComputedStyle(root).getPropertyValue("--accent").trim().toUpperCase();
    picker.value = color.value = value.accent?.toUpperCase() ?? actual;
    color.removeAttribute("aria-invalid");
    clear.disabled = !value.accent;
    accentHint.textContent = actual !== color.value
      ? t("为保持文字对比度，当前显示为 ", "Adjusted for contrast in this theme to ") + actual
      : t("自选色用于所有配色，亮度会随背景自动调整。", "Custom colors apply to all themes and adjust for contrast.");
  }

  function apply() {
    radios.get(value.theme)!.checked = true;
    for (const name of Object.keys(fields) as (keyof typeof fields)[]) fields[name].value = String(value[name]);
    root.dataset.density = value.density;
    root.style.fontSize = value.size + "px";
    root.style.setProperty("--text-code", value.codeSize + "px");
    root.style.setProperty("--leading", String(value.line));
    if (value.ui === "system") root.style.removeProperty("--ui");
    else root.style.setProperty("--ui", '"' + uiFonts[value.ui] + '", var(--ui-default)');
    if (value.code === "system") root.style.removeProperty("--mono");
    else root.style.setProperty("--mono", '"' + codeFonts[value.code] + '", var(--mono-default)');
    applyTheme();
  }
  apply();
  system.addEventListener("change", () => { if (value.theme === "system") applyTheme(); });

  function feedback(message: string) {
    status.textContent = message;
    // A command can change the palette while the settings page is hidden.
    if (!page.hidden) return;
    const host = document.querySelector("dialog:modal:not(:has(dialog:modal))") ?? document.body;
    host.querySelector(".appearance-flash")?.remove();
    const notice = element("div", message, "context-copy-status appearance-flash");
    notice.setAttribute("role", "status");
    host.append(notice);
    window.setTimeout(() => notice.remove(), 3500);
  }

  function save(change: Partial<Appearance>) {
    value = preferences({ ...value, ...change });
    apply();
    if (temporary()) {
      feedback(t("临时模式下外观更改仅本窗口有效。", "Appearance changes in temporary mode apply only to this window."));
      return;
    }
    const encoded = JSON.stringify(value);
    try {
      localStorage.setItem(key, encoded);
      if (localStorage.getItem(key) !== encoded) throw new Error();
      status.textContent = "";
      saved();
    } catch {
      const error = t("本机存储不可用，外观仅在本次打开时生效。", "Storage unavailable. Appearance changes apply only to this window.");
      feedback(error);
      saved(error);
    }
  }

  language.onchange = () => {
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
  };
  reset.onclick = () => save(defaults);
  incoming.onclick = () => exchange(page, value, save);
  outgoing.onclick = () => exchange(page, value);
  return (option: Theme | keyof typeof densities) => {
    if (option === "compact" || option === "comfortable") save({ density: option });
    else save({ theme: option });
  };
}
